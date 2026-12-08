"""합성 하네스(scripts/eval/runner-chain/synth): 러너가 제품 볼륨을 지우기 직전에 진단 자료 사본을 저장소 밖에 남긴다.

사용: python3 -I -B keep_wrapper.py <러너 트리> <보관 디렉터리> -- <runner.py 인자...>

러너 코드는 고치지 않는다. DockerSplitPorts.down만 감싸, 원래 down(볼륨까지 지움) 전에 다음을 <보관>/<회차 디렉터리 이름>/에 둔다.
  - product-state/data/diagnostic-logs, product-state/api/data/diagnostic-logs : 진단 로그(run_summary 행 포함)
  - e2-host-state/journals : E② Host 저널(회차별 events.jsonl·head·근거 점검)
  - container-logs/<서비스>.log : 그 회차 compose 컨테이너 stdout·stderr 끝 20000줄
down은 구간 감시·이벤트 스트림을 멈춘 뒤 finally에서 불리므로(runner_split_run) 도우미 컨테이너가 구간 판정에 들어가지 않는다.
도우미는 러너 복사 도우미와 같은 제약(망 없음·읽기 전용 루트·볼륨 읽기 전용·cap 전부 제거·no-new-privileges)으로 돈다.
복사가 실패해도 러너 결과는 바꾸지 않고 keep-errors.txt에만 남기며, 원래 down은 늘 부른다.
통과 회차 사본은 부르는 쪽(synth/verify_ref.sh)이 지운다. 실패 회차 사본만 남는다.
"""

from __future__ import annotations

import io
import os
import subprocess
import sys
import tarfile

HELPER_TIMEOUT_SECONDS = 180
MAX_TAR_BYTES = 512 * 1024 * 1024
LOG_TAIL_LINES = "20000"
# (볼륨 키, 읽는 uid, 볼륨 안 디렉터리, 그 안 이름) — uid는 러너 상수와 같다(runner_split_ports PRODUCT_UID·E2_HOST_UID).
SOURCES = (
    ("product-state", 1000, "data", "diagnostic-logs"),
    ("product-state", 1000, "api/data", "diagnostic-logs"),
    ("e2-host-state", 1002, ".", "journals"),
)


def _note(dest: str, line: str) -> None:
    with open(os.path.join(dest, "keep-errors.txt"), "a", encoding="utf-8") as stream:
        stream.write(line + "\n")


def _copy_volume(image: str, project: str, dest: str) -> None:
    for key, uid, directory, name in SOURCES:
        target = os.path.join(dest, key, directory)
        args = ["docker", "run", "--rm", "--pull", "never", "--log-driver", "none", "--network", "none", "--read-only",
                "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--user", f"{uid}:{uid}",
                "--label", "abc2lab.keep-wrapper=1", "--mount", f"type=volume,source={project}_{key},target=/e,readonly",
                "--entrypoint", "tar", "--", image, "-C", f"/e/{directory}", "-cf", "-", "--", name]
        try:
            result = subprocess.run(args, capture_output=True, timeout=HELPER_TIMEOUT_SECONDS)
        except subprocess.TimeoutExpired:
            _note(dest, f"{key}/{directory}/{name}: timeout")
            continue
        if result.returncode != 0 or not result.stdout:
            # 경로 없음(그 판 제품이 안 만듦)도 여기로 온다. 진단 줄 수만 적는다(원문 없음).
            _note(dest, f"{key}/{directory}/{name}: rc={result.returncode} stderr_lines={len(result.stderr.splitlines())}")
            continue
        if len(result.stdout) > MAX_TAR_BYTES:
            _note(dest, f"{key}/{directory}/{name}: too_large bytes={len(result.stdout)}")
            continue
        os.makedirs(target, mode=0o700, exist_ok=True)
        try:
            with tarfile.open(fileobj=io.BytesIO(result.stdout), mode="r:") as archive:
                archive.extractall(target, filter="data")
        except (tarfile.TarError, OSError) as exc:
            _note(dest, f"{key}/{directory}/{name}: extract_failed {type(exc).__name__}")


def _copy_logs(project: str, dest: str) -> None:
    listed = subprocess.run(["docker", "ps", "-a", "--filter", f"label=com.docker.compose.project={project}",
                             "--format", '{{.Names}}\t{{.Label "com.docker.compose.service"}}'],
                            capture_output=True, text=True, timeout=60)
    if listed.returncode != 0:
        _note(dest, f"container_list: rc={listed.returncode}")
        return
    out = os.path.join(dest, "container-logs")
    os.makedirs(out, mode=0o700, exist_ok=True)
    for row in listed.stdout.splitlines():
        container, _, service = row.partition("\t")
        if not container or not service or "/" in service:
            continue
        path = os.path.join(out, f"{service}.log")
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "wb") as stream:
            try:
                subprocess.run(["docker", "logs", "--timestamps", "--tail", LOG_TAIL_LINES, container], stdout=stream,
                               stderr=subprocess.STDOUT, timeout=60)
            except subprocess.TimeoutExpired:
                _note(dest, f"logs {service}: timeout")


def _copy_seal_limits(project: str, dest: str) -> None:
    # 12/5 사용자(#1124): DB e3_seal_checks의 check_limit과 확인 수만 남긴다(값·머리 MAC 없음). 회차 끝난 뒤 down 직전이라 구간 밖.
    listed = subprocess.run(["docker", "ps", "--filter", f"label=com.docker.compose.project={project}",
                             "--filter", "label=com.docker.compose.service=postgres", "--format", "{{.Names}}"],
                            capture_output=True, text=True, timeout=60)
    name = (listed.stdout.split() or [""])[0]
    if not name:
        _note(dest, "db_seal_checks: no running postgres")
        return
    query = ("select coalesce(json_agg(json_build_object('task_id',task_id,'check_limit',check_limit,"
             "'checks',json_array_length(checks::json))),'[]') from e3_seal_checks")
    result = subprocess.run(["docker", "exec", name, "psql", "-U", "postgres", "-d", "abc2lab", "-Atc", query],
                            capture_output=True, text=True, timeout=60)
    if result.returncode != 0:
        _note(dest, f"db_seal_checks: rc={result.returncode} stderr_lines={len(result.stderr.splitlines())}")
        return
    fd = os.open(os.path.join(dest, "db-seal-checks.json"), os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "w") as stream:
        stream.write(result.stdout)


def keep(project: str, image: str, run_name: str, keep_root: str) -> str:
    dest = os.path.join(keep_root, run_name)
    os.makedirs(dest, mode=0o700, exist_ok=True)
    for step, work in (("volumes", lambda: _copy_volume(image, project, dest)), ("logs", lambda: _copy_logs(project, dest)),
                       ("db_seal", lambda: _copy_seal_limits(project, dest))):
        try:
            work()
        except Exception as exc:  # 보관 실패가 러너 결과를 바꾸면 안 된다
            _note(dest, f"{step}: {type(exc).__name__}")
    return dest


def install(keep_root: str) -> None:
    import runner_split_ports

    original = runner_split_ports.DockerSplitPorts.down

    def down(self) -> None:
        try:
            keep(self.plan.project, self.plan.images["product"].id, os.path.basename(str(self.directory.run)), keep_root)
        except Exception as exc:
            print(f"keep_wrapper: {type(exc).__name__}", file=sys.stderr)
        original(self)

    runner_split_ports.DockerSplitPorts.down = down


def main() -> int:
    if len(sys.argv) < 4 or sys.argv[3] != "--":
        print("usage: keep_wrapper.py <runner tree> <keep dir> -- <runner args...>", file=sys.stderr)
        return 2
    os.umask(0o077)  # 사본(대상 응답·계정 값이 든 진단 로그)은 나만 읽게
    tree, keep_root = os.path.abspath(sys.argv[1]), os.path.abspath(sys.argv[2])
    os.makedirs(keep_root, mode=0o700, exist_ok=True)
    eval_dir = os.path.join(tree, "scripts", "eval")
    sys.path.insert(0, eval_dir)
    install(keep_root)
    import runner

    return runner.main(sys.argv[4:])


if __name__ == "__main__":
    sys.exit(main())

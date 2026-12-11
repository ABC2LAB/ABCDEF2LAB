"""후보가 작업 생성 뒤 몇 초에 생겼는지 낸다(2026-12-11, 최종 비교표 '1시간 시점' 채점용).

최종 비교 회차는 7200초 동안 돌린다. 비교표는 두 줄로 낸다. 하나는 '끝까지'이고, 하나는 작업 생성 뒤 3600초까지 생긴 후보와
확정만 센 '1시간 시점'이다. 이 스크립트가 만든 시각표를 `gt_compare.py --candidate-times`로 넘긴다. 기준 시각은 우리 제품(O)과
원본(B) 모두 작업 생성 시각이다.

O(우리 제품)는 둘 중 하나를 쓴다.
- db_dump(먼저 쓴다): 비교 회차 DB 덤프(`pg_dump -Fc`)에서 시각을 읽는다.
  - 기준 시각은 `tasks.created_at`이다.
  - 후보 시각은 그 작업 탐색 그래프의 진단 후보 노드(`exploration_nodes`, origin `e2_diagnostic_candidate_v1`, kind
    `fact`)의 `created_at`이다. 보고서의 `candidate-<n>`이 이 노드 id다.
  - `pg_restore`로 덤프 파일에서 표 내용만 글로 뽑는다. DB에는 붙지 않는다.
- diag_log(덤프가 없을 때 대신 쓴다): 진단 로그의 `candidate_saved` 사건을 시각 순으로 늘어놓고, 보고서 후보를 id 오름차순으로
  하나씩 짝짓는다. `candidate_saved`는 후보 하나를 저장할 때 하나 남는다.
  - 기준 시각은 그 작업의 첫 진단 로그 사건이다. 작업을 만들 때 바로 남는 사건이다(eee3769e: `tasks.created_at` 뒤 0.02초).
  - `candidate_validated` succeeded는 쓰지 않는다. eee3769e VAmPI에서 저장된 후보는 16개인데 succeeded는 15개였고, 하나가
    빠지자 뒤 후보들이 한 칸씩 밀렸다. `candidate_saved`는 VAmPI 16·crAPI 34개 모두 수가 맞았다. 시각도 DB `created_at`
    뒤 4~11ms였다.
  - 사건 수와 후보 수가 다르면 짝짓지 않고 멈춘다.
- 회차 끝에 뽑는 `db-candidates.jsonl`의 `observed_at`은 쓰지 않는다. 근거 관찰 시각이라 후보 생성보다 앞선다(eee3769e에서
  14~188초).

B(원본 엔진): `b-export.json`의 `findings.items[].ts`와 `task.json`의 `created_at`을 쓴다. ref는 `b_candidates.py`와 같은
`b-finding-<finding_id|id>`이다. ts는 초 단위라 1초 안쪽은 가르지 못한다.

출력에는 후보 ref와 초만 쓴다. 후보 글·요청·응답은 쓰지 않는다.

사용:
  python3 -I candidate_times.py o --run-dir <runN-대상> --dump <db-dump/postgres.pg-abc2lab.dump> --out times.json
  python3 -I candidate_times.py o --run-dir <runN-대상> --report <보고서.html> --out times.json   # 덤프가 없을 때
  python3 -I candidate_times.py b --run-dir <원본 회차 폴더> --out times.json
"""

from __future__ import annotations

import argparse
import datetime
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Callable, Iterator

sys.path.insert(0, str(Path(__file__).resolve().parent))

import gt_compare as cmp  # noqa: E402

FORMAT = "abc2lab.eval-candidate-times/v1"
CANDIDATE_ORIGIN = "e2_diagnostic_candidate_v1"
B_EXPORT_FORMAT = "abc2lab-eval-confirm-export-v1"
BASIS_TASK_CREATED = "task_created_at"
BASIS_FIRST_DIAG_EVENT = "task_first_diag_event"
SOURCE_DB = "db_dump"
SOURCE_DIAG = "diag_log_saved_order"
SOURCE_B = "b_export_ts"


class TimesError(ValueError):
    """고정 코드만 담는다(후보 글·경로를 넣지 않는다)."""


_TS = re.compile(r"(\d{4}-\d\d-\d\d)[T ](\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d(?::?\d\d)?)")


def parse_ts(value: object) -> datetime.datetime:
    """RFC 3339·PostgreSQL 글꼴 시각(`2026-12-11 00:53:13.062015+00`)을 시간대 있는 시각으로. 시간대가 없으면 거절한다."""
    m = _TS.fullmatch(str(value).strip()) if value is not None else None
    if not m:
        raise TimesError("timestamp_invalid")
    frac = (m.group(3) or ".0")[1:7].ljust(6, "0")  # 나노초는 마이크로초로 자른다
    tz = m.group(4)
    if tz == "Z":
        offset = datetime.timedelta(0)
    else:
        digits = tz[1:].replace(":", "")
        offset = datetime.timedelta(hours=int(digits[:2]), minutes=int(digits[2:4] or 0))
        offset = -offset if tz[0] == "-" else offset
    base = datetime.datetime.fromisoformat(f"{m.group(1)}T{m.group(2)}")
    return base.replace(microsecond=int(frac), tzinfo=datetime.timezone(offset))


def seconds(at: datetime.datetime, base: datetime.datetime) -> float:
    return round((at - base).total_seconds(), 3)


# ---- O: DB 덤프 -----------------------------------------------------------------------------------------

_COPY_ESCAPES = {"b": "\b", "f": "\f", "n": "\n", "r": "\r", "t": "\t", "v": "\v", "\\": "\\"}


def _copy_field(raw: str) -> str | None:
    if raw == "\\N":
        return None
    return re.sub(r"\\(.)", lambda m: _COPY_ESCAPES.get(m.group(1), m.group(1)), raw)


def parse_copy(text: str, table: str) -> Iterator[dict]:
    """`pg_restore -a -t <표> -f -` 출력의 COPY 블록을 행 사전으로. 칸 이름은 COPY 머리에서 읽는다."""
    lines = iter(text.splitlines())
    head = re.compile(rf"COPY public\.{re.escape(table)} \((.*)\) FROM stdin;")
    for line in lines:
        m = head.fullmatch(line)
        if m:
            cols = [c.strip().strip('"') for c in m.group(1).split(",")]
            break
    else:
        raise TimesError("dump_table_missing")
    for line in lines:
        if line == "\\.":
            return
        fields = line.split("\t")
        if len(fields) != len(cols):
            raise TimesError("dump_row_invalid")
        yield dict(zip(cols, (_copy_field(f) for f in fields)))
    raise TimesError("dump_table_truncated")


def pg_restore_table(dump: Path, table: str) -> str:
    exe = shutil.which("pg_restore")
    if not exe:
        raise TimesError("pg_restore_missing")
    proc = subprocess.run([exe, "-a", "-t", table, "-f", "-", str(dump)], capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        raise TimesError("pg_restore_failed")
    return proc.stdout


def o_from_dump(task: int, dump: Path, read: Callable[[Path, str], str] = pg_restore_table) -> dict:
    tasks = [r for r in parse_copy(read(dump, "tasks"), "tasks") if r.get("id") == str(task)]
    if len(tasks) != 1:
        raise TimesError("dump_task_missing")
    base = parse_ts(tasks[0].get("created_at"))
    exploration = tasks[0].get("exploration_id")
    if not exploration:
        raise TimesError("dump_task_exploration_missing")
    items = []
    for r in parse_copy(read(dump, "exploration_nodes"), "exploration_nodes"):
        if r.get("exploration_id") != exploration or r.get("origin") != CANDIDATE_ORIGIN or r.get("kind") != "fact":
            continue
        items.append({"ref": f"candidate-{int(r['id'])}", "seconds": seconds(parse_ts(r.get("created_at")), base)})
    return _out("O", task, BASIS_TASK_CREATED, SOURCE_DB, base, items)


# ---- O: 진단 로그 대체 ------------------------------------------------------------------------------------

def _task_events(run_dir: Path, task: int) -> list[dict]:
    events = []
    for path in sorted(run_dir.glob("diaglog-*.jsonl")):
        for line in path.read_text(encoding="utf-8").splitlines():
            try:
                ev = json.loads(line)
            except ValueError:
                continue  # 잘린 마지막 줄 등 — 사건이 아니다
            if isinstance(ev, dict) and ev.get("task_id") == task:
                events.append(ev)
    return events


def o_from_diag_log(task: int, run_dir: Path, refs: list[str]) -> dict:
    events = _task_events(run_dir, task)
    if not events:
        raise TimesError("diag_log_task_missing")
    stamped = sorted(((parse_ts(ev.get("timestamp")), ev) for ev in events),
                     key=lambda pair: (pair[0], pair[1].get("sequence") if isinstance(pair[1].get("sequence"), int) else 0))
    base = stamped[0][0]
    saved = [at for at, ev in stamped if ev.get("event") == "candidate_saved"]
    ordered = sorted(refs, key=_ref_id)
    if len(saved) != len(ordered):
        raise TimesError("diag_log_saved_count_mismatch")
    items = [{"ref": ref, "seconds": seconds(at, base)} for ref, at in zip(ordered, saved)]
    return _out("O", task, BASIS_FIRST_DIAG_EVENT, SOURCE_DIAG, base, items)


def _ref_id(ref: str) -> int:
    m = re.fullmatch(r"candidate-(\d+)", ref)
    if not m:
        raise TimesError("candidate_ref_invalid")
    return int(m.group(1))


def task_of(run_dir: Path) -> int:
    """체인 회차 폴더의 작업 번호: api-diagnosis-run.json 본문 → task.txt."""
    run = run_dir / "api-diagnosis-run.json"
    if run.is_file():
        body = json.loads(run.read_text(encoding="utf-8"))
        task = (body.get("body") or {}).get("task_id") if isinstance(body, dict) else None
        if isinstance(task, int) and not isinstance(task, bool):
            return task
    txt = run_dir / "task.txt"
    if txt.is_file() and re.fullmatch(r"\d+", txt.read_text(encoding="utf-8").strip()):
        return int(txt.read_text(encoding="utf-8").strip())
    raise TimesError("task_unknown")


# ---- B: 원본 엔진 ---------------------------------------------------------------------------------------

def b_times(run_dir: Path) -> dict:
    task = json.loads((run_dir / "task.json").read_text(encoding="utf-8"))
    export = json.loads((run_dir / "b-export.json").read_text(encoding="utf-8"))
    if not isinstance(export, dict) or export.get("format") != B_EXPORT_FORMAT:
        raise TimesError("export_format")
    findings = (export.get("findings") or {}).get("items")
    if not isinstance(findings, list):
        raise TimesError("export_findings_unavailable")
    base = parse_ts(task.get("created_at") if isinstance(task, dict) else None)
    items = []
    for finding in findings:
        ref = f"b-finding-{finding.get('finding_id') or finding.get('id')}"  # b_candidates.py와 같은 ref
        items.append({"ref": ref, "seconds": seconds(parse_ts(finding.get("ts")), base)})
    task_id = task.get("task_id")
    return _out("B", task_id if isinstance(task_id, int) and not isinstance(task_id, bool) else None,
                BASIS_TASK_CREATED, SOURCE_B, base, items)


def _out(side: str, task: int | None, basis: str, source: str, base: datetime.datetime, items: list[dict]) -> dict:
    refs = [i["ref"] for i in items]
    if len(set(refs)) != len(refs):
        raise TimesError("candidate_ref_duplicate")
    for i in items:
        i["basis"] = basis
    return {"format": FORMAT, "side": side, "task": task, "basis": basis, "source": source,
            "base_at": base.astimezone(datetime.timezone.utc).isoformat(),
            "items": sorted(items, key=lambda i: (i["seconds"], i["ref"]))}


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("side", choices=("o", "b"))
    ap.add_argument("--run-dir", type=Path, required=True, help="O: 체인 runN-대상 폴더, B: 원본 회차 폴더(runs/<이름>)")
    ap.add_argument("--dump", type=Path, help="O: 제품 DB 덤프(postgres.pg-abc2lab.dump)")
    ap.add_argument("--report", type=Path, help="O, 덤프가 없을 때: 그 작업 보고서 HTML(후보 ref 목록)")
    ap.add_argument("--task", type=int, help="O: 작업 번호(없으면 회차 폴더에서 읽음)")
    ap.add_argument("--out", type=Path, required=True)
    args = ap.parse_args(argv)
    try:
        if args.side == "b":
            result = b_times(args.run_dir)
        else:
            task = args.task if args.task is not None else task_of(args.run_dir)
            if args.dump:
                result = o_from_dump(task, args.dump)
            elif args.report:
                refs = [c.ref for c in cmp.candidates_from_report(args.report.read_text(encoding="utf-8"))]
                result = o_from_diag_log(task, args.run_dir, refs)
            else:
                ap.error("o needs --dump or --report")
    except (TimesError, OSError, ValueError) as exc:
        code = str(exc) if isinstance(exc, TimesError) else type(exc).__name__
        sys.stderr.write(f"candidate_times: {code}\n")
        return 2
    try:
        with args.out.open("x", encoding="utf-8") as fh:  # 같은 이름이 있으면 덮어쓰지 않는다
            fh.write(json.dumps(result, ensure_ascii=False, indent=1) + "\n")
    except FileExistsError:
        sys.stderr.write("candidate_times: out_exists\n")
        return 2
    sys.stdout.write(json.dumps({"side": result["side"], "source": result["source"], "candidates": len(result["items"]),
                                 "max_seconds": max((i["seconds"] for i in result["items"]), default=None)}) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

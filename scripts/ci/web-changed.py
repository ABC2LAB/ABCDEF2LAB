"""Select web validation without skipping the enclosing GitHub check."""

import argparse
import posixpath
import re
import subprocess
import sys

ROOT_INPUTS = {
    b"package.json",
    b"package-lock.json",
    b"npm-shrinkwrap.json",
    b"yarn.lock",
    b"pnpm-lock.yaml",
    b"pnpm-workspace.yaml",
    b"bun.lock",
    b"bun.lockb",
    b".npmrc",
    b".yarnrc.yml",
    b".nvmrc",
    b".node-version",
    b"vercel.json",
    b"vercel.toml",
    b"vercel.ts",
    b"turbo.json",
    b".github/workflows/ci.yml",
    b"scripts/ci/web-changed.py",
    b"scripts/ci/test_web_changed.py",
    # 제품 이미지의 UI 빌드·컨텍스트 변경도 기존 Web 검증에 연결한다.
    b"deploy/product/Dockerfile",
    b"deploy/product/Dockerfile.dockerignore",
}


# 웹 시험은 웹 밖 파일(서버 Go 원본의 사유 코드, 계약 예시·문서 등)을 직접 읽어 화면 문구와 대조한다(#1238 뒤 회귀:
# 서버에 새 409 사유가 들어갔는데 웹 변경이 없어 Web 검증을 건너뛰었다). 웹 시험의 결과는 웹 입력과 그 시험이 읽는
# 파일로만 정해지므로, 읽는 파일이 바뀐 변경만 더 돌리면 된다. 목록을 손으로 두지 않고 대상 커밋의 웹 소스에서 뽑는다:
# 파일을 읽을 수 있는 웹 소스(fs·process.cwd()·__dirname·import.meta.url·import.meta.glob을 쓰는 파일)의 문자열 조각
# 전부와, 웹 밖을 가리키는 상대 import(Vite ?raw·?url 같은 꼬리는 뗌). 조각은 앞의 ./·../를 떼고, glob 문자(* { [)가
# 있으면 그 앞까지만 저장소 경로 접두로 본다. 디렉터리 조각(readdirSync, join(root, "server", 파일), glob)은 그 아래
# _test.go가 아닌 파일 전부를 덮는다. 경로가 아닌 낱말이 우연히 저장소 디렉터리 이름과 같으면 그만큼 더 돌 뿐이다
# (놓치는 것보다 낫다).
WEB_SOURCE = re.compile(rb"\.(?:[cm]?[jt]sx?)$")
WEB_FILE_ACCESS = re.compile(
    rb"""["'](?:node:)?fs(?:/promises)?["']|\b(?:readFileSync|readdirSync|existsSync|statSync|opendirSync|"""
    rb"""createReadStream)\b|process\.cwd\(\)|__dirname|import\.meta\.(?:url|glob)\b"""
)
STRING_LITERAL = re.compile(rb""""((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'|`((?:[^`\\]|\\.)*)`""", re.S)
TEMPLATE_HOLE = re.compile(rb"\$\{[^}]*\}")
RELATIVE_IMPORT = re.compile(
    rb"""(?:\bfrom|\bimport|\bimport\s*\(|\brequire\s*\()\s*["'](\.{1,2}/[^"']+)["']"""
)
REPO_PATH = re.compile(rb"[A-Za-z0-9_.@-]+(?:/[A-Za-z0-9_.@-]+)*")
GLOB_START = re.compile(rb"[*{\[]")
IMPORT_SUFFIX = re.compile(rb"[?#].*", re.S)


def path_fragments(text):
    """문자열·템플릿 조각에서 저장소 경로 후보(앞의 /·./·../, 끝의 /를 뗀 것)를 낸다."""
    for match in STRING_LITERAL.finditer(text):
        literal, template = match.group(1) or match.group(2), match.group(3)
        for part in TEMPLATE_HOLE.split(template) if template is not None else [literal or b""]:
            # 구멍 뒤 조각의 앞 /는 경로 이음이다(`${root}/../server/x.go` → "/../server/x.go"). 맨 앞 /도 떼어야
            # ./·../ 떼기에 걸린다. 구멍 없는 "/api/…" 같은 URL도 떼어지지만 저장소 경로와 겹칠 때 더 돌 뿐이다.
            while part.startswith((b"/", b"./", b"../")):
                part = part[part.index(b"/") + 1:]
            # glob 패턴("server/*.go", "docs/{a,b}.md")은 glob 문자 앞 디렉터리까지가 읽는 범위다.
            part = GLOB_START.split(part, 1)[0].rstrip(b"/")
            if part not in (b"", b".", b"..") and REPO_PATH.fullmatch(part):
                yield part


def web_sources(head):
    """대상 커밋의 웹 소스 파일 내용({경로: 바이트}). 읽지 못하면 None."""
    listing = subprocess.run(
        ["git", "ls-tree", "-r", "-z", "--name-only", head, "--", "web/"],
        capture_output=True,
        check=False,
    )
    if listing.returncode:
        return None
    names = [name for name in listing.stdout.split(b"\0")
             if name and WEB_SOURCE.search(name) and b"/node_modules/" not in name]
    batch = subprocess.run(
        ["git", "cat-file", "--batch"],
        input=b"".join(head.encode() + b":" + name + b"\n" for name in names),
        capture_output=True,
        check=False,
    )
    if batch.returncode:
        return None
    sources, out, at = {}, batch.stdout, 0
    for name in names:
        end = out.find(b"\n", at)
        header = out[at:end].split()
        if end < 0 or len(header) != 3 or header[1] != b"blob":
            return None
        size = int(header[2])
        sources[name] = out[end + 1:end + 1 + size]
        at = end + 1 + size + 1
    return sources


def web_read_prefixes(sources):
    """웹 소스가 읽을 수 있는 웹 밖 저장소 경로 접두."""
    prefixes = set()
    for name, text in sources.items():
        for target in RELATIVE_IMPORT.findall(text):
            target = IMPORT_SUFFIX.sub(b"", target)  # "../x.go?raw"·"../x.svg?url"·"#hash"는 그 파일을 읽는다.
            resolved = posixpath.normpath(posixpath.join(posixpath.dirname(name.decode()), target.decode()))
            if not resolved.startswith(("web/", "../")):
                prefixes.add(resolved.encode())
        if WEB_FILE_ACCESS.search(text):
            prefixes.update(path_fragments(text))
    return {prefix for prefix in prefixes if prefix != b"web" and not prefix.startswith(b"web/")}


def read_by_web(path, prefixes):
    return path in prefixes or not path.endswith(b"_test.go") and any(
        path.startswith(prefix + b"/") for prefix in prefixes)


def web_changed(base, head):
    # Missing history must cost a build, never hide an unvalidated frontend.
    if any(not re.fullmatch(r"[0-9a-fA-F]{40}", sha or "") or
           sha == "0" * 40 for sha in (base, head)):
        return True
    result = subprocess.run(
        ["git", "diff", "--name-only", "--no-renames", "-z", base, head, "--"],
        capture_output=True,
        check=False,
    )
    if result.returncode:
        print("Web change history unavailable; running validation.", file=sys.stderr)
        return True
    paths = [path for path in result.stdout.split(b"\0") if path]
    if any(
        path.startswith(b"web/") or path in ROOT_INPUTS or
        # 서버와 웹이 함께 읽는 응답 예시만 바뀌어도 웹 계약 시험을 실행한다.
        path.startswith(b"docs/contracts/") and path.endswith(b".json")
        for path in paths
    ):
        return True
    if not paths:
        return False
    sources = web_sources(head)
    if sources is None:
        print("Web sources unavailable; running validation.", file=sys.stderr)
        return True
    prefixes = web_read_prefixes(sources)
    return any(read_by_web(path, prefixes) for path in paths)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", default="")
    parser.add_argument("--head", required=True)
    args = parser.parse_args()
    print("true" if web_changed(args.base, args.head) else "false")


if __name__ == "__main__":
    main()

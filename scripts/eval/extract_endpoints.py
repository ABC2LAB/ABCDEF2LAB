"""연습 대상의 엔드포인트 목록을 대상 자체(공식 OpenAPI 명세 또는 Express 라우트 소스)에서 뽑는다(2026-12-07 사용자).

정답 비교에 '전체 엔드포인트 중 발견·시험·도달' 분모를 주려고 만든다. 사람이 손으로 만들지 않고 이 스크립트로만 만든다.
결과(evaluation-gt/<대상>/endpoints.json)는 채점에만 쓰고 탐색·판정·시나리오 입력에는 넣지 않는다(CLAUDE.md 규칙 7 뒤 정답지 규칙).

- openapi: OpenAPI 3 JSON, 또는 YAML(표준 라이브러리만 쓰려고 `paths:` 아래 경로·메서드 키만 읽는 좁은 읽기). 경로는 명세 그대로
  (`{이름}` 자리표 유지), servers의 경로 앞부분이 있으면 붙인다.
- express: `app.METHOD("경로", …)`·`router.METHOD(…)`와 `app.use("앞부분", 이름)`으로 붙인 라우터 파일(같은 폴더의
  require("./파일"))을 읽는다. 주석 안 줄은 빼고, `:이름`은 `{이름}`, 템플릿 문자열의 `${이름}`도 `{이름}`으로 바꾼다.

사용: python3 -I extract_endpoints.py openapi <명세> --target 이름 --origin "출처·핀" --out endpoints.json
      python3 -I extract_endpoints.py express <라우트 index.js> --target 이름 --origin "출처·핀" --out endpoints.json
출력 파일이 있으면 덮어쓰지 않는다(--force로만).
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
from pathlib import Path
from urllib.parse import urlsplit

FORMAT = "abc2lab.eval-endpoints/v1"
METHODS = ("get", "head", "post", "put", "patch", "delete", "options")
SCRIPT = "scripts/eval/extract_endpoints.py"


class ExtractError(ValueError):
    """고정 코드만 담는다."""


def _sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


# ---- OpenAPI --------------------------------------------------------------------------------------------------

def _yaml_key(line: str) -> str | None:
    m = re.fullmatch(r"\s*(?:'([^']*)'|\"([^\"]*)\"|([^\s'\"#][^:#]*?))\s*:\s*(?:#.*)?", line)
    if not m:
        return None
    return next(g for g in m.groups() if g is not None)


def _indent(line: str) -> int:
    return len(line) - len(line.lstrip(" "))


def openapi_yaml_paths(text: str) -> tuple[dict[str, list[str]], list[str]]:
    """YAML 명세에서 paths 아래 (경로 → 메서드 목록)과 servers url 목록만 읽는다. 흐름 문법·앵커는 지원하지 않는다."""
    lines = [l.rstrip("\n") for l in text.splitlines()]
    paths: dict[str, list[str]] = {}
    servers: list[str] = []
    i = 0
    while i < len(lines):
        line = lines[i]
        if line.startswith("servers:"):
            i += 1
            while i < len(lines) and (not lines[i].strip() or lines[i].startswith(" ") or lines[i].startswith("-")):
                m = re.match(r"\s*-?\s*url:\s*['\"]?([^'\"\s#]+)", lines[i])
                if m:
                    servers.append(m.group(1))
                i += 1
            continue
        if line.startswith("paths:"):
            i += 1
            path_indent = method_indent = None
            current = None
            while i < len(lines) and (not lines[i].strip() or lines[i].startswith(" ") or lines[i].lstrip().startswith("#")):
                raw = lines[i]
                i += 1
                if not raw.strip() or raw.lstrip().startswith("#"):
                    continue
                ind = _indent(raw)
                if path_indent is None:
                    path_indent = ind
                if ind == path_indent:
                    key = _yaml_key(raw)
                    if key is None or not key.startswith("/"):
                        raise ExtractError("openapi_yaml_path_key")
                    current = key
                    paths.setdefault(current, [])
                    method_indent = None
                elif current is not None and ind > path_indent:
                    if method_indent is None:
                        method_indent = ind
                    if ind == method_indent:
                        key = _yaml_key(raw)
                        if key and key.lower() in METHODS:
                            paths[current].append(key.upper())
            continue
        i += 1
    return paths, servers


def openapi_endpoints(spec: Path) -> tuple[list[dict], dict]:
    text = spec.read_text(encoding="utf-8")
    if spec.suffix.lower() == ".json":
        try:
            doc = json.loads(text)
        except ValueError as exc:
            raise ExtractError("openapi_json_invalid") from exc
        raw = doc.get("paths")
        if not isinstance(raw, dict):
            raise ExtractError("openapi_paths_missing")
        paths = {p: [m.upper() for m in ops if m.lower() in METHODS] for p, ops in raw.items() if isinstance(ops, dict)}
        servers = [s.get("url", "") for s in doc.get("servers") or [] if isinstance(s, dict)]
        version = str(doc.get("openapi") or doc.get("swagger") or "")
    else:
        paths, servers = openapi_yaml_paths(text)
        m = re.search(r"^openapi:\s*['\"]?([0-9.]+)", text, re.M)
        version = m.group(1) if m else ""
    if not paths:
        raise ExtractError("openapi_paths_missing")
    prefixes = {urlsplit(s).path.rstrip("/") for s in servers if s}
    if len(prefixes) > 1:
        raise ExtractError("openapi_servers_disagree")
    prefix = prefixes.pop() if prefixes else ""
    out = [{"method": m, "path": prefix + p} for p, methods in paths.items() for m in methods]
    return out, {"kind": "openapi", "openapi_version": version, "servers": servers}


# ---- Express --------------------------------------------------------------------------------------------------

_ROUTE = re.compile(r"\b(app|router)\s*\.\s*(get|head|post|put|patch|delete|options|all)\s*\(\s*(['\"`])((?:(?!\3).)*)\3", re.S)
_USE = re.compile(r"\b(?:app|router)\s*\.\s*use\s*\(\s*(['\"`])((?:(?!\1).)*)\1\s*,\s*([A-Za-z_$][\w$]*)\s*\)")
_REQUIRE = re.compile(r"\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*require\(\s*['\"](\.{1,2}/[^'\"]+)['\"]\s*\)")


def strip_js_comments(text: str) -> str:
    """문자열 밖의 /* */·// 주석을 지운다(줄 수는 유지)."""
    out, i, n = [], 0, len(text)
    quote = None
    while i < n:
        c = text[i]
        if quote:
            out.append(c)
            if c == "\\" and i + 1 < n:
                out.append(text[i + 1])
                i += 2
                continue
            if c == quote:
                quote = None
            i += 1
            continue
        if c in "'\"`":
            quote = c
            out.append(c)
            i += 1
        elif text.startswith("/*", i):
            end = text.find("*/", i + 2)
            end = n if end < 0 else end + 2
            out.append("\n" * text.count("\n", i, end))
            i = end
        elif text.startswith("//", i):
            end = text.find("\n", i)
            i = n if end < 0 else end
        else:
            out.append(c)
            i += 1
    return "".join(out)


def _express_path(raw: str) -> str:
    path = re.sub(r"\$\{\s*([A-Za-z_$][\w$]*)\s*\}", r"{\1}", raw)
    return re.sub(r":([A-Za-z_]\w*)\??", r"{\1}", path)


def _join(prefix: str, path: str) -> str:
    joined = prefix.rstrip("/") + ("" if path == "/" and prefix not in ("", "/") else path)
    return joined or "/"


def express_endpoints(index: Path, prefix: str = "", seen: frozenset[Path] = frozenset()) -> tuple[list[dict], list[str]]:
    """(엔드포인트, 읽은 파일 목록). 같은 파일을 두 번 따라가지 않는다."""
    index = index.resolve()
    if index in seen:
        raise ExtractError("express_router_cycle")
    text = strip_js_comments(index.read_text(encoding="utf-8"))
    out: list[dict] = []
    files = [index.name]
    for m in _ROUTE.finditer(text):
        methods = [x.upper() for x in METHODS if x not in ("head", "options")] if m.group(2) == "all" else [m.group(2).upper()]
        for method in methods:
            out.append({"method": method, "path": _join(prefix, _express_path(m.group(4)))})
    requires = {name: rel for name, rel in _REQUIRE.findall(text)}
    for _, mount, name in _USE.findall(text):
        rel = requires.get(name)
        if rel is None:
            continue  # 미들웨어(오류 처리기 등)
        target = (index.parent / rel)
        target = target if target.suffix else target.with_suffix(".js")
        if not target.is_file():
            raise ExtractError("express_router_file_missing")
        sub, sub_files = express_endpoints(target, _join(prefix, mount), seen | {index})
        out += sub
        files += sub_files
    return out, files


# ---- 출력 -----------------------------------------------------------------------------------------------------

def build(kind: str, source: Path, target: str, origin: str) -> dict:
    if kind == "openapi":
        endpoints, meta = openapi_endpoints(source)
        files = [{"name": source.name, "sha256": _sha256(source)}]
    else:
        endpoints, names = express_endpoints(source)
        meta = {"kind": "express"}
        files = [{"name": n, "sha256": _sha256(source.parent / n)} for n in dict.fromkeys(names)]
    unique = sorted({(e["method"], e["path"]) for e in endpoints}, key=lambda x: (x[1], x[0]))
    return {"format": FORMAT, "target": target, "source": {**meta, "origin": origin, "files": files}, "script": SCRIPT,
            "note": "채점 전용(제품 입력 아님). 손으로 고치지 말고 스크립트로 다시 만든다.",
            "endpoints": [{"method": m, "path": p} for m, p in unique]}


def load(path: Path) -> list[tuple[str, str]]:
    doc = json.loads(path.read_text(encoding="utf-8"))
    if doc.get("format") != FORMAT or not isinstance(doc.get("endpoints"), list):
        raise ExtractError("endpoints_format")
    return [(e["method"], e["path"]) for e in doc["endpoints"]]


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("kind", choices=("openapi", "express"))
    ap.add_argument("source", type=Path)
    ap.add_argument("--target", required=True)
    ap.add_argument("--origin", required=True, help="출처와 핀(이미지 ID·저장소 커밋)")
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--force", action="store_true")
    args = ap.parse_args(argv)
    try:
        doc = build(args.kind, args.source, args.target, args.origin)
    except (ExtractError, OSError) as exc:
        print(str(exc) if isinstance(exc, ExtractError) else "source_unreadable", file=sys.stderr)
        return 2
    if args.out.exists() and not args.force:
        print("output_exists", file=sys.stderr)
        return 2
    args.out.write_text(json.dumps(doc, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    print(json.dumps({"target": args.target, "endpoints": len(doc["endpoints"])}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

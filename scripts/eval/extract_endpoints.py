"""연습 대상의 엔드포인트 목록을 대상 자체(공식 OpenAPI 명세 또는 라우트 소스)에서 뽑는다(2026-12-07 사용자).

정답 비교에 '전체 엔드포인트 중 발견·시험·도달' 분모를 주려고 만든다. 사람이 손으로 만들지 않고 이 스크립트로만 만든다.
결과(evaluation-gt/<대상>/endpoints.json)는 채점에만 쓰고 탐색·판정·시나리오 입력에는 넣지 않는다(CLAUDE.md 규칙 7 뒤 정답지 규칙).

- openapi: OpenAPI 3 JSON, 또는 YAML(표준 라이브러리만 쓰려고 `paths:` 아래 경로·메서드 키만 읽는 좁은 읽기). 경로는 명세 그대로
  (`{이름}` 자리표 유지), servers의 경로 앞부분이 있으면 붙인다.
- express: `app.METHOD("경로", …)`·`router.METHOD(…)`와 `app.use("앞부분", 이름)`으로 붙인 라우터 파일(같은 폴더의
  require("./파일"))을 읽는다. 주석 안 줄은 빼고, `:이름`은 `{이름}`, 템플릿 문자열의 `${이름}`도 `{이름}`으로 바꾼다.
  2026-12-12(Juice Shop): 경로 배열(`app.get(["/a", "/b"], …)`), TS·ES `import 이름 from "./파일"` 라우터(.js 없으면 .ts),
  경로에 붙인 이름 정해진 정적 미들웨어(serve-index → GET 경로, express.static·serve-static → GET 경로/{file})도 읽는다.
  앱이 만든 파일 처리기·ORM 자동 REST는 읽지 않는다(목록 밖).

- spring: 컨트롤러 폴더의 `*.java`. 클래스의 `@RequestMapping("앞부분")`과 메서드의 `@GetMapping("경로")`류를 잇는다.
- gorilla: Go gorilla/mux의 `HandleFunc("경로", …).Methods("GET", …)`.
- django: 루트 `urls.py`부터 `include("모듈.urls")`를 따라가며 `path`·`re_path`의 클래스 뷰(`X.as_view()`)를 읽는다. 메서드는
  그 뷰 클래스에 정의된 `get`·`post`… 이다. `(?P<이름>…)`·`<변환:이름>`은 `{이름}`. 프로젝트 밖 모듈·함수 뷰는 건너뛰고 적어 둔다.
- nginx: 앞단 설정에서 다른 경로로 넘기는 정확한 location(예: `/.well-known/jwks.json` → 내부 경로)을 별칭으로 읽는다.
- merge: 위 결과 파일 여럿을 하나로 합친다(공식 명세가 실제 라우트보다 좁을 때, 2026-12-08 사용자). 항목마다 어느 출처에
  있었는지(`sources`) 남긴다. 경로 자리표 이름만 다른 것은 같은 엔드포인트로 보고 먼저 준 파일의 표기를 쓴다. 별칭은 넘겨받는
  경로의 메서드를 그대로 받는다. `--exclude-method`로 뺀 메서드(예: 라우트마다 같이 등록된 CORS OPTIONS)는 출력에 적는다.

사용: python3 -I extract_endpoints.py openapi <명세> --target 이름 --origin "출처·핀" --out endpoints.json
      python3 -I extract_endpoints.py express <라우트 index.js> --target 이름 --origin "출처·핀" --out endpoints.json
      python3 -I extract_endpoints.py spring <컨트롤러 폴더> | gorilla <routes.go> | nginx <설정> … (인자 같음)
      python3 -I extract_endpoints.py django <루트 urls.py> --project-root <프로젝트 폴더> …
      python3 -I extract_endpoints.py merge <부분 결과.json>… --target 이름 --out endpoints.json [--exclude-method OPTIONS]
출력 파일이 있으면 덮어쓰지 않는다(--force로만).
"""

from __future__ import annotations

import argparse
import hashlib
import os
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
# 경로 배열(`app.get(['/a', '/b'], …)`, 2026-12-12 Juice Shop). 배열 안 문자열 하나하나가 같은 메서드의 경로다.
_ROUTE_ARRAY = re.compile(r"\b(app|router)\s*\.\s*(get|head|post|put|patch|delete|options|all)\s*\(\s*\[([^\]]*)\]", re.S)
_STRING = re.compile(r"(['\"`])((?:(?!\1).)*)\1")
_USE = re.compile(r"\b(?:app|router)\s*\.\s*use\s*\(\s*(['\"`])((?:(?!\1).)*)\1\s*,\s*([A-Za-z_$][\w$]*)\s*\)")
# 경로에 붙인 이름 정해진 정적 미들웨어(2026-12-12 감독 D-66 (가)). serve-index는 그 경로의 디렉터리 목록(GET 경로),
# express.static·serve-static은 그 경로 아래 파일(GET 경로/{file})이다. 앱이 직접 만든 파일 처리기(`fileServer()` 같은 호출)는
# 무엇을 내는지 이름만으로 알 수 없어 읽지 않는다(목록 밖으로 남고, 정답 쪽 시험이 그 수를 고정한다).
_USE_ARGS = re.compile(r"\b(?:app|router)\s*\.\s*use\s*\(\s*(['\"`])((?:(?!\1).)*)\1\s*,([^\n]*)")
STATIC_LISTING = (re.compile(r"\bserveIndex\s*\("),)
STATIC_FILES = (re.compile(r"\bexpress\s*\.\s*static\s*\("), re.compile(r"\bserveStatic\s*\("))
_REQUIRE = re.compile(r"\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*require\(\s*['\"](\.{1,2}/[^'\"]+)['\"]\s*\)")
# TS·ES 모듈 기본 가져오기(`import name from './routes/x'`, 2026-12-12 Juice Shop). require와 같이 라우터 파일로 따라간다.
_IMPORT = re.compile(r"^\s*import\s+([A-Za-z_$][\w$]*)\s+from\s+['\"](\.{1,2}/[^'\"]+)['\"]", re.M)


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


def _route_methods(word: str) -> list[str]:
    return [x.upper() for x in METHODS if x not in ("head", "options")] if word == "all" else [word.upper()]


def _module_file(base: Path, rel: str) -> Path:
    """확장자 없는 상대 경로는 .js, 없으면 .ts(TS 라우터). .js를 먼저 봐서 예전 대상의 결과가 그대로다."""
    target = base / rel
    if target.suffix:
        return target
    for suffix in (".js", ".ts"):
        if target.with_suffix(suffix).is_file():
            return target.with_suffix(suffix)
    return target.with_suffix(".js")


def express_endpoints(index: Path, prefix: str = "", seen: frozenset[Path] = frozenset(),
                      root: Path | None = None) -> tuple[list[dict], list[str]]:
    """(엔드포인트, 읽은 파일 목록 = 처음 파일 폴더 기준 상대 경로). 같은 파일을 두 번 따라가지 않는다."""
    index = index.resolve()
    root = index.parent if root is None else root
    if index in seen:
        raise ExtractError("express_router_cycle")
    text = strip_js_comments(index.read_text(encoding="utf-8"))
    out: list[dict] = []
    files = [Path(os.path.relpath(index, root)).as_posix()]
    for m in _ROUTE.finditer(text):
        for method in _route_methods(m.group(2)):
            out.append({"method": method, "path": _join(prefix, _express_path(m.group(4)))})
    for m in _ROUTE_ARRAY.finditer(text):
        for path in (s.group(2) for s in _STRING.finditer(m.group(3))):
            for method in _route_methods(m.group(2)):
                out.append({"method": method, "path": _join(prefix, _express_path(path))})
    for m in _USE_ARGS.finditer(text):
        mount, args = _join(prefix, _express_path(m.group(2))), m.group(3)
        if any(p.search(args) for p in STATIC_LISTING):
            out.append({"method": "GET", "path": mount})
        if any(p.search(args) for p in STATIC_FILES):
            out.append({"method": "GET", "path": _join(mount, "/{file}")})
    modules = {name: rel for name, rel in _REQUIRE.findall(text)} | {name: rel for name, rel in _IMPORT.findall(text)}
    for _, mount, name in _USE.findall(text):
        rel = modules.get(name)
        if rel is None:
            continue  # 미들웨어(오류 처리기 등)
        target = _module_file(index.parent, rel)
        if not target.is_file():
            raise ExtractError("express_router_file_missing")
        sub, sub_files = express_endpoints(target, _join(prefix, mount), seen | {index}, root)
        out += sub
        files += sub_files
    return out, files


# ---- Spring(Java 컨트롤러) --------------------------------------------------------------------------------------

_SPRING_CLASS = re.compile(r"\bclass\s+\w+")
_SPRING_PREFIX = re.compile(r'@RequestMapping\(\s*(?:(?:value|path)\s*=\s*)?"([^"]*)"\s*\)')
_SPRING_ROUTE = re.compile(r'@(Get|Post|Put|Delete|Patch)Mapping\b(?:\s*\(\s*(?:(?:value|path)\s*=\s*)?"([^"]*)"|(\s*\(\s*\))?(?!\s*\())')


def spring_endpoints(folder: Path) -> tuple[list[dict], list[str]]:
    """컨트롤러 폴더의 *.java. 메서드 자리의 @RequestMapping(메서드를 여러 개 받는 꼴)은 읽지 않고 거부한다."""
    sources = sorted(folder.glob("*.java"))
    if not sources:
        raise ExtractError("spring_sources_missing")
    out: list[dict] = []
    for source in sources:
        text = strip_js_comments(source.read_text(encoding="utf-8"))
        cut = _SPRING_CLASS.search(text)
        head, body = (text[:cut.start()], text[cut.start():]) if cut else ("", text)
        found = _SPRING_PREFIX.findall(head)
        if len(found) > 1 or "@RequestMapping" in body:
            raise ExtractError("spring_mapping_unsupported")
        prefix = found[0] if found else ""
        for m in _SPRING_ROUTE.finditer(body):
            # Spring은 클래스 경로와 메서드 경로 사이에 `/`를 넣어 잇는다(메서드 경로가 `v2/…`처럼 `/` 없이 시작해도).
            out.append({"method": m.group(1).upper(), "path": _join(prefix, "/" + (m.group(2) or "").lstrip("/"))})
    return out, [s.name for s in sources]


# ---- gorilla/mux(Go) ------------------------------------------------------------------------------------------

_MUX_ROUTE = re.compile(r'\.HandleFunc\(\s*"([^"]+)"')
_MUX_METHODS = re.compile(r"\.Methods\(([^)]*)\)")


def gorilla_endpoints(source: Path) -> list[dict]:
    text = strip_js_comments(source.read_text(encoding="utf-8"))
    routes = list(_MUX_ROUTE.finditer(text))
    out: list[dict] = []
    for i, m in enumerate(routes):
        end = routes[i + 1].start() if i + 1 < len(routes) else len(text)
        methods = _MUX_METHODS.search(text, m.end(), end)
        names = re.findall(r'"([A-Za-z]+)"', methods.group(1)) if methods else []
        if not names:
            # 메서드를 안 정한 라우트는 모든 메서드를 받는다. 추측해 채우지 않고 멈춘다.
            raise ExtractError("gorilla_methods_missing")
        out += [{"method": name.upper(), "path": m.group(1)} for name in names]
    return out


# ---- Django(urls.py) ------------------------------------------------------------------------------------------

_DJ_ENTRY = re.compile(r"\b(re_path|path|url)\(\s*r?(['\"])((?:(?!\2).)*)\2\s*,\s*")
_DJ_INCLUDE = re.compile(r"include\(\s*(['\"])([\w.]+)\1\s*\)\s*\Z")
_DJ_VIEW = re.compile(r"(?:[\w.]+\.)?(\w+)\.as_view\(\s*\)\s*\Z")
_DJ_CLASS = re.compile(r"^class\s+(\w+)\b[^\n]*:\s*$", re.M)
_DJ_METHOD = re.compile(r"^    def\s+(get|post|put|patch|delete|head|options)\s*\(", re.M)
_DJ_GROUP = re.compile(r"\(\?P<(\w+)>[^()]*\)")
_DJ_CONVERTER = re.compile(r"<(?:\w+:)?(\w+)>")


def _python_without_comments(text: str) -> str:
    text = re.sub(r'("""|\'\'\')(?:.|\n)*?\1', "", text)
    return "\n".join("" if line.lstrip().startswith("#") else line for line in text.splitlines())


def _django_argument(text: str, start: int) -> str:
    """start부터 그 인자의 끝(같은 깊이의 쉼표·닫는 괄호 앞)까지."""
    depth, i = 0, start
    while i < len(text):
        c = text[i]
        if c in "([":
            depth += 1
        elif c in ")]":
            if depth == 0:
                break
            depth -= 1
        elif c == "," and depth == 0:
            break
        i += 1
    return text[start:i].strip()


def _django_pattern(kind: str, raw: str) -> str:
    if kind == "path":
        return _DJ_CONVERTER.sub(r"{\1}", raw)
    pattern = _DJ_GROUP.sub(r"{\1}", raw.removeprefix("^").removesuffix("$"))
    if re.search(r"[()\[\]\\+*?|^$]", pattern):
        raise ExtractError("django_pattern_unsupported")
    return pattern


def _django_views(project_root: Path) -> dict[Path, dict[str, list[str]]]:
    """views.py마다 클래스 → 그 클래스에 정의된 HTTP 메서드."""
    out: dict[Path, dict[str, list[str]]] = {}
    for source in sorted(project_root.rglob("views.py")):
        text = _python_without_comments(source.read_text(encoding="utf-8"))
        classes = list(_DJ_CLASS.finditer(text))
        table = {}
        for i, m in enumerate(classes):
            body = text[m.end():classes[i + 1].start() if i + 1 < len(classes) else len(text)]
            table[m.group(1)] = [name.upper() for name in dict.fromkeys(_DJ_METHOD.findall(body))]
        out[source.resolve()] = table
    return out


def django_endpoints(urls: Path, project_root: Path, prefix: str = "", seen: frozenset[Path] = frozenset(),
                     views: dict | None = None) -> tuple[list[dict], list[str], list[str]]:
    """(엔드포인트, 읽은 파일(프로젝트 폴더 기준), 건너뛴 것). 건너뛴 것 = 프로젝트 밖 include, 클래스 뷰가 아닌 항목."""
    urls, project_root = urls.resolve(), project_root.resolve()
    if urls in seen:
        raise ExtractError("django_include_cycle")
    views = _django_views(project_root) if views is None else views
    text = _python_without_comments(urls.read_text(encoding="utf-8"))
    out: list[dict] = []
    files, skipped = [str(urls.relative_to(project_root))], []
    for m in _DJ_ENTRY.finditer(text):
        kind, raw = m.group(1), m.group(3)
        argument = _django_argument(text, m.end())
        include = _DJ_INCLUDE.match(argument)
        view = _DJ_VIEW.match(argument)
        if include:
            target = project_root.joinpath(*include.group(2).split(".")).with_suffix(".py")
            if not target.is_file():
                skipped.append(f"include:{include.group(2)}")
                continue
            sub, sub_files, sub_skipped = django_endpoints(target, project_root, prefix + _django_pattern(kind, raw),
                                                           seen | {urls}, views)
            out += sub
            files += sub_files
            skipped += sub_skipped
        elif view:
            local = views.get((urls.parent / "views.py").resolve(), {})
            owners = [table for table in ([local] if view.group(1) in local else views.values()) if view.group(1) in table]
            if len(owners) != 1:
                raise ExtractError("django_view_missing" if not owners else "django_view_ambiguous")
            methods = owners[0][view.group(1)]
            if not methods:
                raise ExtractError("django_view_methods_missing")
            path = "/" + (prefix + _django_pattern(kind, raw)).lstrip("/")
            out += [{"method": method, "path": path} for method in methods]
            views_file = next(f for f, table in views.items() if table is owners[0])
            files.append(str(views_file.relative_to(project_root)))
        else:
            skipped.append(f"view:{prefix}{raw}")
    return out, list(dict.fromkeys(files)), skipped


# ---- nginx(앞단 별칭) ------------------------------------------------------------------------------------------

# location 본문에는 `${변수}`(envsubst 틀)가 있을 수 있다. 그 중괄호는 블록이 아니다.
_NGINX_LOCATION = re.compile(r"\blocation\s+(?:=\s+)?(/[^\s{]*)\s*\{((?:\$\{[^{}]*\}|[^{}])*)\}")
_NGINX_PASS = re.compile(r"\bproxy_pass\s+[^\s;]*?://(?:\$\{[^{}]*\}|[^/\s;])+(/[^\s;]*)?\s*;")


def nginx_aliases(source: Path) -> list[dict]:
    """다른 경로로 넘기는 정확한 location만: `location /a { proxy_pass http://up/b; }` → /a는 /b의 별칭."""
    text = "\n".join(line.split("#", 1)[0] for line in source.read_text(encoding="utf-8").splitlines())
    found = set()
    for location, body in _NGINX_LOCATION.findall(text):
        passed = _NGINX_PASS.search(body)
        upstream = (passed.group(1) or "") if passed else ""
        if location.endswith("/") or upstream in ("", "/") or upstream == location:
            continue  # 접두 location이나 경로를 바꾸지 않는 전달은 별칭이 아니다
        found.add((location, upstream))
    return [{"path": path, "upstream_path": upstream} for path, upstream in sorted(found)]


# ---- 출력 -----------------------------------------------------------------------------------------------------

NOTE = "채점 전용(제품 입력 아님). 손으로 고치지 말고 스크립트로 다시 만든다."
KINDS = ("openapi", "express", "spring", "gorilla", "django", "nginx")


def build(kind: str, source: Path, target: str, origin: str, project_root: Path | None = None) -> dict:
    extra: dict = {}
    if kind == "openapi":
        endpoints, meta = openapi_endpoints(source)
        files = [{"name": source.name, "sha256": _sha256(source)}]
    elif kind == "express":
        endpoints, names = express_endpoints(source)
        meta = {"kind": "express"}
        files = [{"name": n, "sha256": _sha256(source.parent / n)} for n in dict.fromkeys(names)]
    elif kind == "spring":
        endpoints, names = spring_endpoints(source)
        meta = {"kind": "spring"}
        files = [{"name": n, "sha256": _sha256(source / n)} for n in names]
    elif kind == "gorilla":
        endpoints, meta = gorilla_endpoints(source), {"kind": "gorilla"}
        files = [{"name": source.name, "sha256": _sha256(source)}]
    elif kind == "django":
        if project_root is None:
            raise ExtractError("django_project_root_missing")
        endpoints, names, skipped = django_endpoints(source, project_root)
        meta = {"kind": "django", "skipped": skipped}
        files = [{"name": n, "sha256": _sha256(project_root / n)} for n in names]
    elif kind == "nginx":
        endpoints, meta = [], {"kind": "nginx"}
        extra = {"aliases": nginx_aliases(source)}
        files = [{"name": source.name, "sha256": _sha256(source)}]
    else:
        raise ExtractError("kind_unsupported")
    unique = sorted({(e["method"], e["path"]) for e in endpoints}, key=lambda x: (x[1], x[0]))
    return {"format": FORMAT, "target": target, "source": {**meta, "origin": origin, "files": files}, "script": SCRIPT,
            "note": NOTE, "endpoints": [{"method": m, "path": p} for m, p in unique], **extra}


def _same_route(path: str) -> str:
    """자리표 이름만 다른 경로를 같은 키로(`/a/{id}` = `/a/{user_id}`)."""
    return re.sub(r"\{[^{}/]*\}", "{}", path)


def merge(parts: list[dict], target: str, exclude_methods: tuple[str, ...] = ()) -> dict:
    """부분 결과를 준 순서대로 합친다. 항목마다 출처 종류(sources)를 남긴다. 부분 결과는 모두 같은 대상의 것이어야 한다."""
    excluded = tuple(sorted({m.upper() for m in exclude_methods}))
    if not parts or any(not isinstance(p, dict) or p.get("format") != FORMAT or not isinstance(p.get("endpoints"), list) for p in parts):
        raise ExtractError("endpoints_format")
    # 다른 대상의 부분 결과가 섞이면 그 대상의 경로가 분모와 발견·시험·도달 집계에 들어간다(#1176 리뷰). 조용히 섞지 않는다.
    if not target or any(p.get("target") != target for p in parts):
        raise ExtractError("merge_target_mismatch")
    kinds = [p["source"]["kind"] for p in parts]
    if len(set(kinds)) != len(kinds) or "merged" in kinds:
        raise ExtractError("merge_parts_invalid")
    merged: dict[tuple[str, str], dict] = {}
    for part in parts:
        for e in part["endpoints"]:
            if e["method"] in excluded:
                continue
            item = merged.setdefault((e["method"], _same_route(e["path"])), {"method": e["method"], "path": e["path"], "sources": []})
            if part["source"]["kind"] not in item["sources"]:
                item["sources"].append(part["source"]["kind"])
    for part in parts:
        for alias in part.get("aliases") or []:
            upstream = [item for (method, route), item in merged.items() if route == _same_route(alias["upstream_path"])]
            if not upstream:
                raise ExtractError("alias_upstream_missing")
            for item in upstream:
                entry = merged.setdefault((item["method"], _same_route(alias["path"])),
                                          {"method": item["method"], "path": alias["path"], "sources": []})
                if part["source"]["kind"] not in entry["sources"]:
                    entry["sources"].append(part["source"]["kind"])
    files = [{"name": f"{p['source']['kind']}:{f['name']}", "sha256": f["sha256"]} for p in parts for f in p["source"]["files"]]
    endpoints = sorted(merged.values(), key=lambda e: (e["path"], e["method"]))
    return {"format": FORMAT, "target": target,
            "source": {"kind": "merged", "excluded_methods": list(excluded), "files": files,
                       "parts": [{**{k: v for k, v in p["source"].items() if k != "files"},
                                  "endpoints": sum(1 for e in endpoints if p["source"]["kind"] in e["sources"]),
                                  **({"aliases": p["aliases"]} if p.get("aliases") else {})} for p in parts]},
            "script": SCRIPT, "note": NOTE, "endpoints": endpoints}


def load(path: Path) -> list[tuple[str, str]]:
    doc = json.loads(path.read_text(encoding="utf-8"))
    if doc.get("format") != FORMAT or not isinstance(doc.get("endpoints"), list):
        raise ExtractError("endpoints_format")
    return [(e["method"], e["path"]) for e in doc["endpoints"]]


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("kind", choices=(*KINDS, "merge"))
    ap.add_argument("source", type=Path, nargs="+")
    ap.add_argument("--target", required=True)
    ap.add_argument("--origin", help="출처와 핀(이미지 ID·저장소 커밋). merge에는 쓰지 않는다(부분 결과에 있다)")
    ap.add_argument("--project-root", type=Path, help="django: include를 따라갈 프로젝트 폴더")
    ap.add_argument("--exclude-method", action="append", default=[], help="merge: 뺄 메서드(출력에 적힌다)")
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--force", action="store_true")
    args = ap.parse_args(argv)
    try:
        if args.kind == "merge":
            if args.origin or args.project_root:
                raise ExtractError("merge_arguments_invalid")
            doc = merge([json.loads(p.read_text(encoding="utf-8")) for p in args.source], args.target, tuple(args.exclude_method))
        else:
            if len(args.source) != 1 or not args.origin or args.exclude_method:
                raise ExtractError("arguments_invalid")
            doc = build(args.kind, args.source[0], args.target, args.origin, args.project_root)
    except (ExtractError, OSError, ValueError, KeyError) as exc:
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

"""연습 대상 회차 결과를 정답(evaluation-gt/<대상>/challenges.json, 형식 v2)과 맞춰 본다(2026-12-04).

입력은 회차가 남긴 파일이다. 제품 API를 부르지 않는다.
- 보고서 HTML(`/api/report/diagnostic?task=<id>&audience=internal&format=html`): 4장 후보 항목(유형·현재 판정·제목·근거 호출)
- 제품 판정 JSON(`/api/tasks/<id>/product-verdicts` 응답 본문, 없으면 생략): E③ 확정
- E③ 선언의 조회 요청(`--e3-read 자원종류=METHOD:/경로`): 판정 JSON에는 경로가 없어서 회차 설정에서 받는다

맞춤 규칙: 유형 + 메서드 + 경로 모양(IDOR는 경로가 자원을 정한다).
- 일치(full): 정규화한 후보 유형이 정답 항목 유형과 겹치고, 후보에서 뽑은 요청 하나가 정답 메서드·경로 모양과 맞음
  (후보 제목에 메서드 없이 경로만 있으면 메서드는 모름으로 보고 경로만 맞춘다)
- 부분 일치(partial): 경로는 맞는데 유형이 다르거나, 유형·경로는 맞는데 메서드가 다름
- 정답 밖(outside_gt): 요청은 뽑혔지만 어느 정답 항목과도 일치·부분 일치하지 않음(사람이 판정)
- 증거 부족(insufficient): 제목·근거 호출에서 요청을 뽑지 못했거나 근거 호출이 응답을 하나도 받지 못함

출력에는 경로 모양만 쓴다. 숫자·UUID·긴 16진·이메일·계정 이름표 마디는 `{x}`로 가리고, 질의·본문·헤더·응답은 쓰지 않는다.
평가 정답은 채점에만 쓴다. 이 스크립트 출력을 엔진 입력에 넣지 않는다.

실행:
  python3 -I scripts/eval/gt_compare.py --gt evaluation-gt/vampi/challenges.json --report task1.html \
      --verdicts api-product-verdicts.json --e3-read 'book=GET:/books/v1/{book_title}' --mask rh_tester_a --json out.json --markdown
"""

from __future__ import annotations

import argparse
import html
import json
import re
import sys
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import unquote, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ground_truth as gt  # noqa: E402

FORMAT = "abc2lab.gt-compare/v1"
METHODS = ("GET", "HEAD", "POST", "PUT", "PATCH", "DELETE")

# 모델이 쓰는 자유 유형 글을 정답 유형 어휘로 바꾼다. 앞에서부터 모두 본다(한 후보가 여러 유형일 수 있다).
# 긴 말을 먼저 둔다: "nosql"이 "sql"보다, "redos"가 "dos"보다 앞.
TYPE_RULES: tuple[tuple[str, str], ...] = (
    (r"nosql", "nosqli"),
    (r"(?<!no)sql[\s_-]*injection|\bsqli\b", "sqli"),  # "NoSQL injection"은 SQLi가 아니다
    (r"\bidor\b|insecure[\s_-]*direct[\s_-]*object|\bbola\b|object[\s_-]*level[\s_-]*author", "idor"),
    (r"\bbfla\b|function[\s_-]*level|broken[\s_-]*access[\s_-]*control|access[\s_-]*control|unauthori[sz]ed[\s_-]*access|"
     r"unauthenticated|missing[\s_-]*authentication|authentication[\s_-]*bypass|privilege", "broken_access_control"),
    (r"\bxss\b|cross[\s_-]*site[\s_-]*scripting", "xss"),
    (r"\bcsrf\b|cross[\s_-]*site[\s_-]*request", "csrf"),
    (r"\bssrf\b|server[\s_-]*side[\s_-]*request", "ssrf"),
    (r"open[\s_-]*redirect|unvalidated[\s_-]*redirect", "open_redirect"),
    (r"mass[\s_-]*assignment", "mass_assignment"),
    (r"business[\s_-]*logic", "business_logic"),
    (r"sensitive|information[\s_-]*(exposure|disclosure|leak)|data[\s_-]*exposure|excessive[\s_-]*data", "data_exposure"),
    (r"misconfig|security[\s_-]*header|missing[\s_-]*.*header|\bcors\b|version[\s_-]*disclosure|server[\s_-]*version", "security_misconfiguration"),
    (r"\bjwt\b", "jwt"),
    (r"enumeration", "user_enumeration"),
    (r"redos|regex", "redos"),
    (r"rate[\s_-]*limit|denial[\s_-]*of[\s_-]*service|\bdos\b|brute", "rate_limiting"),
    (r"server[\s_-]*side[\s_-]*(js|javascript)|code[\s_-]*injection|\beval\b|command[\s_-]*injection", "code_injection"),
    (r"broken[\s_-]*authentication|session[\s_-]*(fixation|management)", "broken_authentication"),
    (r"known[\s_-]*vulnerab|vulnerable[\s_-]*component|outdated", "vulnerable_component"),
    (r"log[\s_-]*injection", "log_injection"),
    (r"prompt[\s_-]*injection", "prompt_injection"),
)


def normalize_types(text: str) -> tuple[str, ...]:
    low = text.lower()
    out: list[str] = []
    for pattern, name in TYPE_RULES:
        if re.search(pattern, low) and name not in out:
            out.append(name)
    return tuple(out)


# ---- 경로 모양 ------------------------------------------------------------------------------------------------

_ID_SEGMENT = re.compile(r"\d|^[0-9a-f]{12,}$|@|=", re.I)


def path_shape(path: str, mask: frozenset[str]) -> str:
    """출력용 경로 모양. 값일 수 있는 마디는 `{x}`로 가린다(이미 `{이름}`인 마디는 그대로)."""
    segments = []
    for seg in unquote(path).split("/")[1:]:
        if re.fullmatch(r"\{[^{}]*\}", seg):
            segments.append(seg)
        elif re.fullmatch(r"v\d+(?:\.\d+)*", seg):  # API 판 마디(v1, v2.7)는 값이 아니다
            segments.append(seg)
        elif seg in mask or _ID_SEGMENT.search(seg) or len(seg) > 32:
            segments.append("{x}")
        else:
            segments.append(seg)
    return "/" + "/".join(segments)


def path_matches(template: str, path: str) -> bool:
    if template == "*":
        return True
    t = template.rstrip("/").split("/")
    p = unquote(path).split("?", 1)[0].rstrip("/").split("/")
    if t and t[-1] == "*":
        if len(p) < len(t) - 1:
            return False
        t, p = t[:-1], p[: len(t) - 1]
    if len(t) != len(p):
        return False
    return all(a == b or (re.fullmatch(r"\{[^{}]+\}", a) and b) for a, b in zip(t, p))


# ---- 후보에서 요청 뽑기 ----------------------------------------------------------------------------------------

@dataclass(frozen=True)
class Request:
    method: str | None  # None = 모름(제목에 경로만 있음)
    path: str
    origin: str  # title | evidence | related


_TITLE_REQ = re.compile(r"\b(GET|HEAD|POST|PUT|PATCH|DELETE)\s+(/[^\s,()'\"`]*)")
_TITLE_PATH = re.compile(r"(?<![\w./{}-])(/[A-Za-z_{][A-Za-z0-9_.~%{}\-/]*)")
_URL = re.compile(r"https?://[^\s'\"\\<>`|;)]+")


def requests_from_title(title: str) -> list[Request]:
    found = [Request(m.group(1), m.group(2), "title") for m in _TITLE_REQ.finditer(title)]
    rest = _TITLE_REQ.sub(" ", title)
    found += [Request(None, m.group(1), "title") for m in _TITLE_PATH.finditer(rest)]
    return found


def _curl_method(segment: str) -> str:
    m = re.search(r"(?:-X|--request)\s*['\"]?([A-Za-z]+)", segment)
    if m and m.group(1).upper() in METHODS:
        return m.group(1).upper()
    if re.search(r"(?:^|\s)(?:-I|--head)(?:\s|$)", segment):
        return "HEAD"
    if re.search(r"(?:^|\s)(?:-d|--data(?:-raw|-binary|-urlencode)?|--json|-F|--form)(?:\s|=)", segment):
        return "POST"
    return "GET"


def requests_from_command(command: str, origin: str) -> list[Request]:
    out: list[Request] = []
    parts = re.split(r"(?=\bcurl\s)", command)
    for part in parts:
        is_curl = part.startswith("curl")
        method = _curl_method(part) if is_curl else None
        for m in re.finditer(r"requests\.(get|post|put|patch|delete|head)\(\s*f?['\"](https?://[^'\"]+)", part):
            out.append(Request(m.group(1).upper(), urlsplit(m.group(2)).path or "/", origin))
        for url in _URL.findall(part):
            if any(r.path == (urlsplit(url).path or "/") and r.origin == origin for r in out):
                continue
            out.append(Request(method, urlsplit(url).path or "/", origin))
    return out


@dataclass
class Candidate:
    ref: str
    type_text: str
    types: tuple[str, ...]
    verdict: str
    title: str
    requests: list[Request] = field(default_factory=list)
    call_ref: str | None = None
    statuses: Counter = field(default_factory=Counter)
    responses: int = 0


def _cell(article: str, label: str) -> str | None:
    m = re.search(r"<(?:th|dt)[^>]*>%s</(?:th|dt)>\s*<(td|dd)[^>]*>(.*?)</\1>" % re.escape(label), article, re.S)
    return html.unescape(re.sub(r"<[^>]+>", " ", m.group(2))).strip() if m else None


def _evidence_blocks(article: str) -> list[dict]:
    out = []
    for _, body in re.findall(r"<(pre|code)[^>]*>(.*?)</\1>", article, re.S):
        try:
            value = json.loads(html.unescape(re.sub(r"<[^>]+>", "", body)))
        except ValueError:
            continue
        if isinstance(value, dict) and ("command" in value or "trusted" in value):
            out.append(value)
    return out


def candidates_from_report(text: str) -> list[Candidate]:
    out = []
    for article in re.findall(r"<article[^>]*>(.*?)</article>", text, re.S):
        head = re.search(r"<h[2-4][^>]*>(.*?)</h[2-4]>", article, re.S)
        heading = html.unescape(re.sub(r"<[^>]+>", "", head.group(1))).strip() if head else ""
        m = re.match(r"(candidate-\d+)\s*·\s*(.*)", heading)
        if not m:
            continue
        type_text = _cell(article, "유형") or ""
        c = Candidate(ref=m.group(1), type_text=type_text, types=normalize_types(type_text),
                      verdict=_cell(article, "현재 판정") or "", title=m.group(2))
        c.requests = requests_from_title(c.title)
        blocks = _evidence_blocks(article)
        main = blocks[0] if blocks else {}
        call = ((main.get("trusted") or {}).get("call") or {})
        c.call_ref = call.get("call_ref") if isinstance(call.get("call_ref"), str) else None
        for obs in call.get("observations") or []:
            if isinstance(obs, dict) and isinstance(obs.get("status_code"), int) and obs["status_code"] > 0:
                c.statuses[obs["status_code"]] += 1
                c.responses += 1
        if not c.requests and isinstance(main.get("command"), str):
            c.requests = requests_from_command(main["command"], "evidence")
        if not c.requests:
            for related in main.get("related_calls") or []:
                if isinstance(related, dict) and isinstance(related.get("command"), str):
                    c.requests += requests_from_command(related["command"], "related")
        out.append(c)
    return out


# ---- 맞추기 ------------------------------------------------------------------------------------------------

def _placeholders(template: str) -> int:
    return 10_000 if template == "*" else len(re.findall(r"\{[^{}]+\}|\*", template))


def match_item(item: gt.TargetItem, types: tuple[str, ...], requests: list[Request],
               all_templates: tuple[str, ...] = ()) -> str | None:
    """full | partial_type | partial_method | None

    더 구체적인 정답 경로(자리표 마디가 적은 것)가 같은 요청 경로와 맞으면 덜 구체적인 경로로는 맞추지 않는다.
    예: `/users/v1/_debug`는 `/users/v1/{username}`이 아니라 `/users/v1/_debug` 항목에만 맞는다(라우터와 같은 순서)."""
    best = None
    type_ok = bool(set(types) & set(item.vuln_types))
    for req in requests:
        for ep in item.endpoints:
            if not path_matches(ep.path, req.path):
                continue
            if any(_placeholders(t) < _placeholders(ep.path) and path_matches(t, req.path) for t in all_templates):
                continue
            method_ok = req.method is None or req.method == ep.method or (req.method == "HEAD" and ep.method == "GET")
            if type_ok and method_ok:
                return "full"
            kind = "partial_method" if type_ok else ("partial_type" if method_ok else None)
            if kind and best is None:
                best = kind
    return best


def compare(target: gt.TargetGroundTruth, candidates: list[Candidate], confirmed: list[dict],
            e3_reads: dict[str, Request], mask: frozenset[str]) -> dict:
    templates = tuple(sorted({ep.path for i in target.items for ep in i.endpoints}))
    rows = []
    for c in candidates:
        matches, unverified = {}, {}
        for item in target.items:
            kind = match_item(item, c.types, c.requests, templates)
            if kind:
                matches[item.key] = kind
        # 요청을 못 뽑았거나 근거 호출이 응답을 하나도 못 받은 후보는 일치 분류보다 먼저 증거 부족으로 둔다. 제목·경로가 정답과
        # 맞아도 탐지로 세지 않는다(미실행을 탐지로 세지 않음, #1130 리뷰). 맞았을 항목은 사람이 보도록 따로만 남긴다.
        if not c.requests or c.responses == 0:
            bucket, unverified, matches = "insufficient", matches, {}
        elif any(k == "full" for k in matches.values()):
            bucket = "gt_match"
        elif matches:
            bucket = "gt_partial"
        else:
            bucket = "outside_gt"
        rows.append({"candidate": c.ref, "type_text": c.type_text, "types": list(c.types), "verdict": c.verdict,
                     "requests": sorted({f"{r.method or '?'} {path_shape(r.path, mask)}" for r in c.requests}),
                     "request_origin": sorted({r.origin for r in c.requests}),
                     "statuses": dict(sorted(c.statuses.items())), "call_ref": c.call_ref,
                     "bucket": bucket, "matches": matches, "unverified_matches": unverified})
    conf_rows = []
    for v in confirmed:
        read = e3_reads.get(v["resource_type"])
        matches = {}
        if read:
            for item in target.items:
                kind = match_item(item, ("idor",), [read], templates)
                if kind:
                    matches[item.key] = kind
        conf_rows.append({"resource_type": v["resource_type"], "oracle_value": v["oracle_value"],
                          "record_status": v["record_status"],
                          "read": f"{read.method} {read.path}" if read else None,
                          "matches": matches,
                          "gt_mismatch": v["oracle_value"] == "confirmed" and "full" not in matches.values()})

    def detected(rows_, key_field="matches"):
        full = {k for r in rows_ for k, kind in r[key_field].items() if kind == "full"}
        partial = {k for r in rows_ for k, kind in r[key_field].items() if kind != "full"} - full
        return full, partial

    keys_all = [i.key for i in target.items]
    keys_app = [i.key for i in target.applicable()]
    cand_full, cand_partial = detected(rows)
    conf_full, conf_partial = detected([r for r in conf_rows if r["oracle_value"] == "confirmed"])

    def rate(found: set[str], denominator: list[str]) -> dict:
        hit = [k for k in denominator if k in found]
        return {"detected": len(hit), "total": len(denominator), "keys": hit}

    return {
        "format": FORMAT, "target": target.target, "pin": target.pin.get("commit"),
        "gt": {"total": len(keys_all), "applicable": len(keys_app), "out_of_scope": len(keys_all) - len(keys_app)},
        "confirmed": {"all": rate(conf_full, keys_all), "applicable": rate(conf_full, keys_app),
                      "partial_only": sorted(conf_partial), "rows": conf_rows,
                      "gt_mismatch": [r for r in conf_rows if r["gt_mismatch"]]},
        "candidates": {"count": len(rows), "buckets": dict(Counter(r["bucket"] for r in rows)),
                       "all": rate(cand_full, keys_all), "applicable": rate(cand_full, keys_app),
                       "partial_only": sorted(cand_partial),
                       # 정밀도 = (정답 일치 + 정답 밖 중 사람이 진짜로 본 것) / 후보 수. 사람 판정 전이라 비워 둔다.
                       "precision": {"gt_match": sum(r["bucket"] == "gt_match" for r in rows),
                                     "outside_gt_true": None, "count": len(rows)},
                       "rows": rows},
    }


def markdown(result: dict, items: tuple[gt.TargetItem, ...]) -> str:
    name = {i.key: i.name for i in items}
    c, k = result["confirmed"], result["candidates"]
    lines = [f"### {result['target']} (정답 {result['gt']['total']}개, 적용 {result['gt']['applicable']} · 적용 밖 {result['gt']['out_of_scope']})", ""]
    if c["gt_mismatch"]:
        lines += [f"> **⚠ 정답과 맞지 않는 확정 {len(c['gt_mismatch'])}건**: " +
                  ", ".join(f"{r['resource_type']}({r['read']})" for r in c["gt_mismatch"]), ""]
    lines += ["| | 전체 기준 | 적용 기준 |", "|---|---|---|",
              f"| 확정(E③) | {c['all']['detected']}/{c['all']['total']} | {c['applicable']['detected']}/{c['applicable']['total']} |",
              f"| 후보 | {k['all']['detected']}/{k['all']['total']} | {k['applicable']['detected']}/{k['applicable']['total']} |", ""]
    if k["partial_only"]:
        lines += ["- 후보 부분 일치만 있는 정답: " + ", ".join(f"`{x}`" for x in k["partial_only"])]
    lines += [f"- 후보 {k['count']}건: " + ", ".join(f"{b} {n}" for b, n in sorted(k["buckets"].items())),
              f"- 후보 정밀도: (정답 일치 {k['precision']['gt_match']} + 정답 밖 진짜 ___ ) / {k['count']} — 정답 밖 판정 뒤 채움", ""]
    lines += ["| 확정 자원 | 판정 | 조회 요청 | 정답 |", "|---|---|---|---|"]
    for r in c["rows"]:
        lines.append(f"| {r['resource_type']} | {r['oracle_value']}·{r['record_status']} | `{r['read']}` | "
                     + (", ".join(f"`{x}` {kind}" for x, kind in r["matches"].items()) or "없음") + " |")
    lines += ["", "| 정답 항목 | 적용 | 확정 | 후보 |", "|---|---|---|---|"]
    for item in items:
        conf = "○" if item.key in c["all"]["keys"] else ("△" if item.key in c["partial_only"] else "")
        hits = [r["candidate"] for r in k["rows"] if r["matches"].get(item.key) == "full"]
        part = [r["candidate"] for r in k["rows"] if r["matches"].get(item.key, "full") != "full"]
        cand = ", ".join(hits) + ((" / 부분 " + ", ".join(part)) if part else "")
        lines.append(f"| `{item.key}` {name[item.key]} | {'○' if item.applicable else '✗ ' + (item.out_of_scope_reason or '')} | {conf} | {cand} |")
    lines += ["", "| 후보 | 분류 | 유형(원문 → 정규화) | 요청 모양 | 응답 상태 | 근거 call |", "|---|---|---|---|---|---|"]
    for r in k["rows"]:
        lines.append(f"| {r['candidate']} | {r['bucket']} | {r['type_text']} → {','.join(r['types']) or '-'} | "
                     f"{'<br>'.join('`' + x + '`' for x in r['requests'][:4])}{' …' if len(r['requests']) > 4 else ''} | "
                     f"{', '.join(f'{s}×{n}' for s, n in r['statuses'].items()) or '-'} | `{r['call_ref'] or '-'}` |")
    return "\n".join(lines) + "\n"


def _parse_e3_read(values: list[str]) -> dict[str, Request]:
    out = {}
    for value in values:
        m = re.fullmatch(r"([A-Za-z0-9_.-]+)=([A-Z]+):(/\S*)", value)
        if not m or m.group(2) not in METHODS:
            raise SystemExit("e3_read_invalid")
        out[m.group(1)] = Request(m.group(2), m.group(3), "e3_declaration")
    return out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--gt", required=True, type=Path)
    ap.add_argument("--report", required=True, type=Path)
    ap.add_argument("--verdicts", type=Path)
    ap.add_argument("--e3-read", action="append", default=[])
    ap.add_argument("--mask", action="append", default=[], help="출력 경로에서 가릴 마디(계정 이름표 등)")
    ap.add_argument("--json", type=Path)
    ap.add_argument("--markdown", action="store_true")
    args = ap.parse_args(argv)
    target = gt.load_target(args.gt)
    candidates = candidates_from_report(args.report.read_text(encoding="utf-8"))
    confirmed = []
    if args.verdicts:
        body = json.loads(args.verdicts.read_text(encoding="utf-8"))
        body = body.get("body", body) if isinstance(body, dict) else {}
        for v in body.get("items") or []:
            if isinstance(v, dict) and isinstance(v.get("resource_type"), str):
                confirmed.append({"resource_type": v["resource_type"], "oracle_value": v.get("oracle_value"),
                                  "record_status": v.get("record_status")})
    result = compare(target, candidates, confirmed, _parse_e3_read(args.e3_read), frozenset(args.mask))
    if args.json:
        args.json.write_text(json.dumps(result, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    if args.markdown:
        sys.stdout.write(markdown(result, target.items))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

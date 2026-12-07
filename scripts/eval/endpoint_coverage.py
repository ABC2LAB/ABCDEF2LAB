"""엔드포인트 단위 정답 비교(2026-12-07 사용자): 대상 엔드포인트 목록(evaluation-gt/<대상>/endpoints.json) 중 회차가 발견·시험한
수, 정답 취약점 엔드포인트 중 도달한 수, 놓친 정답마다 '못 찾음 / 찾았지만 시험 안 함 / 시험했지만 못 잡음'.

정의(회차 파일에서 실제로 뽑을 수 있는 것만. 못 재면 not_measured):
- 시험: 진단 요청이 그 엔드포인트(메서드 같음, HEAD는 GET으로)로 실제로 나간 것.
  O(개선) 회차 = api-e2-flow-requests.json의 kind=request 행(E②가 대상에 넘긴 요청, 상태가 있으면 대상이 답함).
  B(원본) 회차 = 계측기 요청 행 sent=yes(b_candidates.sent_requests). 탐색(크롤링·브라우저) 요청은 회차 파일에 요청별 기록이 없어
  시험에 넣지 않는다.
- 도달: 시험 중 대상이 상태 코드로 답한 것(O는 흐름 행 status>0, B는 b_candidates.target_status).
- 세션 나눔(O만): 같은 attempt_id의 attempt-patterns.jsonl 행으로 none(세션 없음)·계정 참조·귀속 없음(authorization인데 계정 참조
  없음)을 가른다. 계정 이름(A·B)은 제품 계정별 현황(GET /api/tasks/{id}/account-coverage) 사본을 --account-coverage로 주면 그 행렬의
  계정 열과 (메서드, 경로) 건수가 같은 참조에 붙인다. 사본이 없으면 '계정 참조 1·2'(처음 나온 순)로만 적는다. B는 not_measured.
- 발견: 경로 단위(메서드는 못 가른다). 그 엔드포인트 경로 틀에 맞는 경로가 모델이 받은 글에 나왔거나 시험된 것.
  O = llm_records.jsonl 요청 본문의 user 글·도구 결과(system·도구 설명은 뺀다), B = b-export.json의 활동·발견·목표·그래프 글.
  운영자 입력(선언 경로 등)도 모델이 받은 글이라 발견에 든다.
- 놓친 정답: gt_compare --json 결과에서 적용 정답 중 후보로 잡히지 않은 것(사람 판정 더한 것·E③ 확정 포함 잡은 것으로 본다).
  그 정답 엔드포인트 중 하나라도 도달 → 시험했지만 못 잡음, 아니면 하나라도 발견 → 찾았지만 시험 안 함, 아니면 못 찾음.
  정답 엔드포인트가 여럿이면 사유와 따로, 도달 못 한 엔드포인트마다 sent_unanswered(보냈지만 응답 없음)·found_not_tested·
  not_found·not_measured를 적는다. 경로를 모르는 요청이 있으면 사유처럼 not_measured다.
  발견 기록이 없거나 경로를 모르는 요청이 있어 분류할 수 없으면 not_measured.

사용: python3 -I endpoint_coverage.py --endpoints E --gt challenges.json --gt-result gt.json (--o-run 폴더 [--account-coverage c.json] |
      --b-run 폴더) [--json out.json] [--markdown]
"""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import re
import sys
from collections import Counter, defaultdict
from pathlib import Path
from urllib.parse import unquote, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parent))

import b_candidates as bc  # noqa: E402
import extract_endpoints as ep  # noqa: E402
import ground_truth as gt  # noqa: E402
import gt_compare as cmp  # noqa: E402

FORMAT = "abc2lab.endpoint-coverage/v1"
NOT_MEASURED = "not_measured"
MISS_NOT_FOUND, MISS_NOT_TESTED, MISS_NOT_CAUGHT = "not_found", "found_not_tested", "tested_not_caught"
# 도달 못 한 정답 엔드포인트의 상태 하나 더: 요청은 나갔지만 대상이 답하지 않았다('시험 안 함'으로 읽히면 안 된다).
SENT_UNANSWERED = "sent_unanswered"
NONE, UNATTRIBUTED, UNKNOWN = "none", "unattributed", "unknown"

_URL_PATH = re.compile(r"https?://[^\s'\"\\<>`|;)/]+(/[^\s'\"\\<>`|;)?#]*)?")
_BARE_PATH = re.compile(r"(?<![\w.:/%{}-])(/[A-Za-z0-9_{.~%:-][A-Za-z0-9_.~%{}:\-/]*)")


class InputError(ValueError):
    """고정 코드만 담는다."""


def _json(path: Path, code: str):
    try:
        return json.loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        raise InputError(code) from exc


def same_method(want: str | None, sent: str) -> bool:
    sent = "GET" if sent == "HEAD" else sent
    return want is None or ("GET" if want == "HEAD" else want) == sent


def paths_in_text(text: str) -> set[str]:
    out = {(m.group(1) or "/") for m in _URL_PATH.finditer(text)}
    out |= set(_BARE_PATH.findall(text))
    return {unquote(p.split("?", 1)[0]).rstrip(".,:") or "/" for p in out}


# ---- O 회차 ---------------------------------------------------------------------------------------------------

def _model_texts(record: dict) -> list[str]:
    """llm_records 한 행에서 모델이 받은 user 글·도구 결과 글. system·도구 설명은 뺀다."""
    try:
        body = json.loads(record.get("request_body") or "")
        req = json.loads(body.get("text") or "") if isinstance(body, dict) and "text" in body else body
    except ValueError:
        return []
    out = []
    for msg in (req or {}).get("messages") or []:
        if msg.get("role") != "user":
            continue
        content = msg.get("content")
        if isinstance(content, str):
            out.append(content)
            continue
        for block in content or []:
            if block.get("type") == "text":
                out.append(str(block.get("text") or ""))
            elif block.get("type") == "tool_result":
                inner = block.get("content")
                if isinstance(inner, str):
                    out.append(inner)
                else:
                    out += [str(x.get("text") or "") for x in inner or [] if isinstance(x, dict)]
    return out


def o_seen_paths(run: Path) -> set[str] | None:
    path = run / "llm_records.jsonl"
    if not path.is_file():
        return None
    seen_blocks, paths = set(), set()
    with open(path, encoding="utf-8") as source:
        for line in source:
            if not line.strip():
                continue
            for text in _model_texts(json.loads(line)):
                digest = hashlib.sha256(text.encode("utf-8", "replace")).digest()
                if digest in seen_blocks:
                    continue
                seen_blocks.add(digest)
                paths |= paths_in_text(text)
    return paths


def o_requests(run: Path) -> list[dict]:
    flow = _json(run / "api-e2-flow-requests.json", "flow_requests_unreadable")
    flow = flow.get("body", flow) if isinstance(flow, dict) else flow
    if not isinstance(flow, list):
        raise InputError("flow_requests_invalid")
    patterns: dict[str, dict] = {}
    for name in glob.glob(str(run / "st_p_runs_*_state_attempt-patterns.jsonl")):
        with open(name, encoding="utf-8") as source:
            for line in source:
                if line.strip():
                    row = json.loads(line)
                    patterns[row.get("attempt_id")] = row
    out = []
    for row in flow:
        if row.get("kind") != "request":
            continue
        pat = patterns.get(row.get("attempt_id"))
        if pat is None or not pat.get("request_auth_context"):
            who = UNKNOWN  # 기록이 없거나 세션 칸이 없는 판(12/6 이전 회차)
        elif pat.get("request_auth_context") == "none":
            who = NONE
        elif pat.get("request_account_ref"):
            who = "ref:" + pat["request_account_ref"]
        else:
            who = UNATTRIBUTED
        status = row.get("status")
        out.append({"method": row.get("method"), "path": row.get("path") or "", "who": who,
                    "status": status if isinstance(status, int) and status > 0 else None})
    return out


def label_refs(requests: list[dict], coverage: dict | None) -> tuple[dict[str, str], str]:
    """계정 참조 → 이름. 제품 계정별 현황 행렬의 계정 열과 (메서드, 경로) 건수가 똑같은 참조에만 이름을 붙인다."""
    refs = [r["who"] for r in requests if r["who"].startswith("ref:")]
    order = list(dict.fromkeys(refs))
    fallback = {ref: f"account_ref_{i + 1}" for i, ref in enumerate(order)}
    if not coverage:
        return fallback, "first_seen_order"
    matrix = ((coverage.get("body") or coverage).get("matrix") or {})
    columns = [c for c in matrix.get("columns") or [] if not c.startswith("(")]
    by_label = {c: Counter() for c in columns}
    for row in matrix.get("rows") or []:
        for col, cell in (row.get("cells") or {}).items():
            if col in by_label:
                by_label[col][(row["method"], row["path"])] += sum((cell.get("counts") or {}).values())
    by_ref = defaultdict(Counter)
    for r in requests:
        if r["who"].startswith("ref:"):
            by_ref[r["who"]][(r["method"], r["path"].split("?", 1)[0])] += 1
    names = {}
    for ref, counts in by_ref.items():
        hits = [label for label, want in by_label.items() if want == counts]
        names[ref] = hits[0] if len(hits) == 1 else fallback[ref]
    exact = all(v in by_label for v in names.values()) and len(set(names.values())) == len(names)
    return (names, "account_coverage_matrix") if exact else (fallback, "first_seen_order(matrix_mismatch)")


# ---- B 회차 ---------------------------------------------------------------------------------------------------

def b_requests(run: Path) -> list[dict]:
    try:
        rows = bc.sent_requests(run / "meter")
    except bc.InputError as exc:
        raise InputError(str(exc)) from exc
    return [{"method": r["method"], "path": r["path"], "who": UNKNOWN, "status": r["status"]} for r in rows if r["reached"]]


def b_seen_paths(run: Path) -> set[str] | None:
    try:
        export = _json(run / "b-export.json", "b_export_unreadable")
    except InputError:
        return None
    texts = []

    def walk(value):
        if isinstance(value, str):
            texts.append(value)
        elif isinstance(value, dict):
            for v in value.values():
                walk(v)
        elif isinstance(value, list):
            for v in value:
                walk(v)

    for section in ("activity", "findings", "goals", "graph"):
        walk(export.get(section))
    paths = set()
    for text in texts:
        paths |= paths_in_text(text)
    return paths


# ---- 채점 -----------------------------------------------------------------------------------------------------

def validate_result(target: gt.TargetGroundTruth, result: dict) -> None:
    """정답 비교 JSON이 같은 대상·정답 핀에서 생성됐는지 확인한다."""
    if (not isinstance(result, dict) or result.get("format") != cmp.FORMAT or
            result.get("target") != target.target or not isinstance(result.get("pin"), str) or
            result["pin"] != target.pin.get("commit")):
        raise InputError("gt_result_target_pin_mismatch")


def unknown_request_path(path: str) -> bool:
    return not path or path == "/{too_long}"


def detected_keys(result: dict) -> set[str]:
    cands = result.get("candidates") or {}
    keys = set((cands.get("applicable") or {}).get("keys") or []) | set(cands.get("judged_gt_items") or [])
    keys |= set(((result.get("confirmed") or {}).get("applicable") or {}).get("keys") or [])
    return keys


def coverage(endpoints: list[tuple[str, str]], target: gt.TargetGroundTruth, result: dict, requests: list[dict],
             seen: set[str] | None, names: dict[str, str] | None, naming: str) -> dict:
    names = names or {}
    unknown_paths = sum(unknown_request_path(r["path"]) for r in requests)

    def who(r):
        return names.get(r["who"], r["who"])

    def tested(method, template, reached_only=False):
        return [r for r in requests if not unknown_request_path(r["path"]) and same_method(method, r["method"])
                and cmp.path_matches(template, r["path"])
                and (r["status"] is not None or not reached_only)]

    def found(template):
        if seen is not None and any(not unknown_request_path(p) and cmp.path_matches(template, p) for p in seen):
            return True
        return any(not unknown_request_path(r["path"]) and cmp.path_matches(template, r["path"]) for r in requests)

    columns = sorted({who(r) for r in requests})
    rows = []
    for method, template in endpoints:
        hits = tested(method, template)
        rows.append({"method": method, "path": template, "found": found(template), "tested": bool(hits),
                     "reached": any(r["status"] is not None for r in hits), "by_session": sorted({who(r) for r in hits})})
    by_session = {c: sum(1 for r in rows if c in r["by_session"]) for c in columns}
    gt_eps = {}
    for item in target.applicable():
        for e in item.endpoints:
            gt_eps[(e.method, e.path)] = gt_eps.get((e.method, e.path), set()) | {item.key}
    gt_rows = [{"method": m, "path": p, "items": sorted(keys), "reached": bool(tested(m, p, reached_only=True)),
                "in_endpoint_list": any(same_method(m, em) and (cmp.path_matches(ep_path, p) or cmp.path_matches(p, ep_path))
                                        for em, ep_path in endpoints)} for (m, p), keys in sorted(gt_eps.items(), key=lambda kv: (kv[0][1], kv[0][0] or ""))]
    detected = detected_keys(result)
    missed = []
    for item in target.applicable():
        if item.key in detected:
            continue
        reached = any(tested(e.method, e.path, reached_only=True) for e in item.endpoints)
        seen_any = any(found(e.path) for e in item.endpoints)
        if reached:
            why = MISS_NOT_CAUGHT
        elif unknown_paths or (seen is None and not seen_any):
            why = NOT_MEASURED
        else:
            why = MISS_NOT_TESTED if seen_any else MISS_NOT_FOUND
        # 사유는 정답 엔드포인트 하나만 도달해도 '시험했지만 못 잡음'이다. 여러 엔드포인트짜리 정답에서 정작 핵심 요청(쓰기 등)은 안
        # 나간 경우가 가려지지 않게, 도달 못 한 엔드포인트를 따로 적는다(2026-12-08 crAPI 주문 PUT·NodeGoat POST /benefits).
        unreached = []
        for e in item.endpoints:
            if tested(e.method, e.path, reached_only=True):
                continue
            # 경로를 모르는 요청이 있으면 그 요청이 이 엔드포인트에 닿았을 수 있어 정답 단위 사유처럼 판단하지 않는다.
            if unknown_paths:
                state = NOT_MEASURED
            elif tested(e.method, e.path):
                state = SENT_UNANSWERED
            elif found(e.path):
                state = MISS_NOT_TESTED
            else:
                state = NOT_MEASURED if seen is None else MISS_NOT_FOUND
            unreached.append({"method": e.method, "path": e.path, "state": state})
        missed.append({"key": item.key, "why": why,
                       "attempted_unanswered": not reached and any(tested(e.method, e.path) for e in item.endpoints),
                       "unreached_endpoints": unreached})
    return {
        "format": FORMAT, "target": target.target,
        "endpoints": {"total": len(endpoints), "found": NOT_MEASURED if seen is None else sum(r["found"] for r in rows),
                      "found_by_requests_only": sum(1 for r in rows if any(not unknown_request_path(q["path"]) and
                                                                     cmp.path_matches(r["path"], q["path"]) for q in requests)),
                      "tested": sum(r["tested"] for r in rows), "reached": sum(r["reached"] for r in rows),
                      "tested_by_session": by_session if requests and not all(r["who"] == UNKNOWN for r in requests) else NOT_MEASURED,
                      "session_naming": naming},
        "gt_endpoints": {"total": len(gt_rows), "reached": sum(r["reached"] for r in gt_rows),
                         "not_in_endpoint_list": [f"{r['method']} {r['path']}" for r in gt_rows if not r["in_endpoint_list"]]},
        "gt_items": {"applicable": len(target.applicable()), "detected": len(detected & {i.key for i in target.applicable()}),
                     "missed": dict(Counter(m["why"] for m in missed)), "missed_items": missed},
        "requests": {"total": len(requests), "answered": sum(1 for r in requests if r["status"] is not None),
                     "unknown_path": unknown_paths,
                     "outside_endpoint_list": sum(1 for r in requests if not unknown_request_path(r["path"]) and
                                                  not any(same_method(m, r["method"]) and cmp.path_matches(p, r["path"])
                                                          for m, p in endpoints))},
        "rows": rows, "gt_rows": gt_rows,
    }


def markdown(out: dict) -> str:
    e, g, k = out["endpoints"], out["gt_endpoints"], out["gt_items"]
    sess = e["tested_by_session"]
    sess_text = NOT_MEASURED if sess == NOT_MEASURED else " · ".join(f"{c} {n}" for c, n in sess.items())
    lines = [f"### {out['target']} 엔드포인트", "",
             f"- 엔드포인트 {e['total']}개: 발견 {e['found']} · 시험 {e['tested']} · 도달 {e['reached']}",
             f"- 세션별 시험({e['session_naming']}): {sess_text}",
             f"- 경로 미확인 요청 {out['requests']['unknown_path']}건",
             f"- 정답 엔드포인트 {g['total']}개 중 도달 {g['reached']}"
             + (f" (목록에 없는 정답 엔드포인트: {', '.join(g['not_in_endpoint_list'])})" if g["not_in_endpoint_list"] else ""),
             f"- 적용 정답 {k['applicable']} 중 잡음 {k['detected']}, 놓침: "
             + ", ".join(f"{w} {n}" for w, n in sorted(k["missed"].items())), "",
             "| 놓친 정답 | 사유 | 도달 못 한 정답 엔드포인트 |", "|---|---|---|"]
    lines += [f"| `{m['key']}` | {m['why']}{' (보냈지만 응답 없음)' if m['attempted_unanswered'] else ''} | "
              + (", ".join(f"`{e['method'] or '*'} {e['path']}` {e['state']}" for e in m["unreached_endpoints"]) or "-") + " |"
              for m in k["missed_items"]]
    return "\n".join(lines) + "\n"


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--endpoints", type=Path, required=True)
    ap.add_argument("--gt", type=Path, required=True)
    ap.add_argument("--gt-result", type=Path, required=True, help="gt_compare --json 결과")
    run = ap.add_mutually_exclusive_group(required=True)
    run.add_argument("--o-run", type=Path)
    run.add_argument("--b-run", type=Path)
    ap.add_argument("--account-coverage", type=Path, help="GET /api/tasks/{id}/account-coverage 응답 사본(O만)")
    ap.add_argument("--json", type=Path)
    ap.add_argument("--markdown", action="store_true")
    args = ap.parse_args(argv)
    try:
        endpoints = ep.load(args.endpoints)
        target = gt.load_target(args.gt)
        result = _json(args.gt_result, "gt_result_unreadable")
        validate_result(target, result)
        if args.o_run:
            requests = o_requests(args.o_run)
            seen = o_seen_paths(args.o_run)
            cov = _json(args.account_coverage, "account_coverage_unreadable") if args.account_coverage else None
            names, naming = label_refs(requests, cov)
        else:
            requests, seen, names, naming = b_requests(args.b_run), b_seen_paths(args.b_run), None, NOT_MEASURED
    except (InputError, ep.ExtractError) as exc:
        print(str(exc), file=sys.stderr)
        return 2
    except (gt.GroundTruthError, KeyError, TypeError, ValueError):
        print("input_invalid", file=sys.stderr)
        return 2
    out = coverage(endpoints, target, result, requests, seen, names, naming)
    if args.json:
        args.json.write_text(json.dumps(out, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    print(markdown(out) if args.markdown else json.dumps({k: out[k] for k in ("endpoints", "gt_endpoints", "gt_items")}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

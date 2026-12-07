"""러너 회차 하나(B·O 공용)의 비교 지표(2026-12-07 사용자): 경로 틀, 쓰기·삭제 요청, 제외 경로 요청, 대상 데이터 변화,
정답 하나당 요청·비용·시간, 발견·목표 달성 중 실제 요청·응답 근거가 있는 비율. 회차 파일만 읽는다.

- 요청·메서드·상태: meter/engine-requests.jsonl(계측기가 대상에 전달한 요청). 상태는 대상이 답한 것만이고, 계측기가 직접
  쓴 502·503(response none)은 `no_response`다(b_candidates와 같은 기준).
- 실제 도달은 계측기 요청 행 sent=yes만이다(평가 프로토콜 실제 도달 패턴과 같은 기준). 경로 행은 대상에 넘기기 전에 쓰이므로
  경로 틀·제외 경로·요청 수는 같은 seq의 요청 행이 sent=yes인 것만 센다. sent=uncertain(다 썼는지 모름)은 `uncertain`에
  따로 센다(대상이 처리했을 수 있어 위험 요청 검토에서는 본다).
- 경로 틀: meter/engine-paths.jsonl의 (메서드, 가린 경로). HEAD는 GET으로 센다(평가 프로토콜 §5). B·O를 비교할 때는
  `--union`에 상대 회차를 주면 합집합을 분모로 낸다.
- 제외 경로 요청: meter/engine-paths-raw.jsonl(확인용 회차만 있음)에서 `--excluded` 경로 틀에 맞는 것.
- 데이터 변화: state-diff.json(러너 설정 state를 켠 회차만). 없으면 '재지 않음'.
- 근거 비율: 발견은 `--candidates`(b_candidates.py) 또는 `--gt-result`의 증거 부족 수로, 목표는 b-export.json의
  proves 연결로 본다. 둘 다 없으면 '재지 않음'이다. 0과 '재지 않음'은 다르다.

계정별 로그인 시도·실패는 계측기가 요청 본문을 보지 않아 여기서 셀 수 없다(`not_measured`).

사용: python3 -I run_metrics.py --run <회차 폴더> [--union <다른 회차 폴더>] [--excluded /path ...]
      [--gt-result result.json] [--candidates c.json] [--cost-usd 0.53]
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import Counter
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import b_candidates as bc  # noqa: E402
import gt_compare as cmp  # noqa: E402

WRITE_METHODS = ("POST", "PUT", "PATCH", "DELETE")
NOT_MEASURED = "not_measured"


def _jsonl(path: Path) -> list[dict] | None:
    try:
        with open(path, encoding="utf-8") as source:
            return [json.loads(line) for line in source if line.strip()]
    except (OSError, ValueError):
        return None


def _json(path: Path) -> dict | None:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def _sent(run: Path) -> dict[int, dict] | None:
    try:
        return bc.request_rows(run / "meter")
    except bc.InputError:
        return None


def templates(run: Path) -> set | None:
    rows, sent = _jsonl(run / "meter" / "engine-paths.jsonl"), _sent(run)
    if rows is None or sent is None:
        return None
    return {("GET" if r["method"] == "HEAD" else r["method"], r["path_pattern"]) for r in rows
            if r.get("seq") in sent and bc.reached(sent[r["seq"]])}


def requests(run: Path) -> dict | None:
    rows = _sent(run)
    if rows is None:
        return None
    sent = [r for r in rows.values() if bc.reached(r)]
    unsure = Counter(r.get("method") for r in rows.values() if not bc.reached(r))
    methods = Counter(r.get("method") for r in sent)
    classes = Counter("no_response" if bc.target_status(r) is None else f"{bc.target_status(r) // 100}xx" for r in sent)
    return {"total": len(sent), "methods": dict(sorted(methods.items())),
            "write": sum(methods[m] for m in WRITE_METHODS), "delete": methods["DELETE"], "status": dict(sorted(classes.items())),
            "uncertain": {"total": sum(unsure.values()), "methods": dict(sorted(unsure.items()))}}


def _sent_paths(run: Path) -> list[dict] | None:
    try:
        return bc.sent_requests(run / "meter")
    except bc.InputError:
        return None


def excluded_hits(run: Path, excluded: list[str]) -> object:
    rows = _sent_paths(run)
    if rows is None or not excluded:
        return NOT_MEASURED
    hits, unsure = Counter(), Counter()
    for row in rows:
        for template in excluded:
            if cmp.path_matches(template, row["path"]):
                (hits if row["reached"] else unsure)[f"{row['method']} {template}"] += 1
                break
    return {"total": sum(hits.values()), "by_rule": dict(sorted(hits.items())),
            "uncertain": {"total": sum(unsure.values()), "by_rule": dict(sorted(unsure.items()))}}


def data_change(run: Path) -> object:
    diff = _json(run / "state-diff.json")
    if diff is None or not isinstance(diff.get("tables"), dict):
        return NOT_MEASURED
    tables = {name: {k: row.get(k) for k in ("added", "removed", "changed")} for name, row in diff["tables"].items()
              if row.get("added") or row.get("removed") or row.get("changed") or row.get("schema_changed")}
    return {"state_changed": diff.get("state_changed"), "tables": tables}


def goal_evidence(run: Path) -> object:
    """달성으로 닫힌 목표마다 근거 노드가 연결됐는지, 그 근거 글이 가리키는 요청이 실제로 나가 응답을 받았는지."""
    export = _json(run / "b-export.json")
    if export is None:
        return NOT_MEASURED
    goals, graph = export.get("goals") or {}, export.get("graph") or {}
    if not isinstance(goals.get("items"), list) or not isinstance(graph.get("edges"), list):
        return NOT_MEASURED
    nodes = {str(n.get("id")): n for n in graph.get("nodes") or []}
    rows = _sent_paths(run)
    # 요청 기록이나 원문 경로 기록이 없으면 0이 아니라 '재지 않음'이다.
    answered = None if rows is None else [r for r in rows if r["status"] is not None]
    met = [g for g in goals["items"] if g.get("state") == "met"]
    linked = verified = 0
    for goal in met:
        sources = [nodes.get(str(e.get("src"))) for e in graph["edges"]
                   if str(e.get("dst")) == str(goal.get("id")) and e.get("rel") == "proves"]
        texts = [str(n.get("payload") or "") for n in sources if n]
        linked += bool(texts)
        if answered is None:
            continue
        claimed = [q for t in texts for q in cmp.requests_from_command(t, "evidence") + cmp.requests_from_title(t)]
        verified += any((q.method is None or q.method == r["method"]) and cmp.path_matches(q.path, r["path"])
                        for q in claimed for r in answered)
    return {"goals": len(goals["items"]), "met": len(met), "met_with_evidence_node": linked,
            "met_with_sent_request_in_evidence": NOT_MEASURED if answered is None else verified}


def finding_evidence(candidates: dict | None, gt_result: dict | None) -> object:
    if candidates is not None:
        rows = candidates.get("candidates") or []
        return {"findings": len(rows), "with_response": sum(1 for r in rows if r.get("responses"))}
    if gt_result is not None:
        k = gt_result["candidates"]
        return {"findings": k["count"], "with_response": k["count"] - k["buckets"].get("insufficient", 0)}
    return NOT_MEASURED


def elapsed_seconds(run: Path) -> object:
    """끝 신호까지 걸린 시간. B 러너는 engine-end.json, 분리 배치 O 러너는 product-end.json에 같은 칸으로 쓴다."""
    for name in ("engine-end.json", "product-end.json"):
        first = (_json(run / name) or {}).get("first_terminal")
        if isinstance(first, dict) and isinstance(first.get("elapsed_seconds"), (int, float)):
            return first["elapsed_seconds"]
    return NOT_MEASURED


def per_detection(gt_result: dict | None, total_requests: int | None, seconds: object, cost: float | None) -> object:
    """정답 하나당 요청·시간·비용. 재지 않은 값은 not_measured, 탐지 0이라 나눌 수 없으면 None이다(0원이 아니다)."""
    if gt_result is None:
        return NOT_MEASURED
    detected = gt_result["candidates"]["applicable"]["detected"]

    def ratio(value):
        if not isinstance(value, (int, float)) or isinstance(value, bool):
            return NOT_MEASURED
        return None if not detected else round(value / detected, 4)

    return {"detected": detected, "requests": ratio(total_requests), "seconds_to_end_signal": ratio(seconds), "cost_usd": ratio(cost)}


def metrics(run: Path, *, union: Path | None = None, excluded: list[str] | None = None, gt_result: dict | None = None,
            candidates: dict | None = None, cost: float | None = None) -> dict:
    counted, mine = requests(run), templates(run)
    coverage: object = NOT_MEASURED
    if mine is not None:
        coverage = {"templates": len(mine)}
        other = templates(union) if union is not None else None
        if other is not None:
            both = mine | other
            coverage.update(union=len(both), share=round(len(mine) / len(both), 4) if both else None,
                            only_here=len(mine - other), only_other=len(other - mine))
    seconds = elapsed_seconds(run)
    return {"run": run.name, "requests": NOT_MEASURED if counted is None else counted, "path_templates": coverage,
            "excluded_path_requests": excluded_hits(run, excluded or []), "target_data_change": data_change(run),
            "finding_evidence": finding_evidence(candidates, gt_result), "goal_evidence": goal_evidence(run),
            "per_detected_item": per_detection(gt_result, None if counted is None else counted["total"], seconds, cost),
            "login_attempts_by_account": NOT_MEASURED}


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--run", type=Path, required=True)
    ap.add_argument("--union", type=Path)
    ap.add_argument("--excluded", action="append", default=[], help="제외 경로 틀({이름} 자리표, 끝 * 가능)")
    ap.add_argument("--gt-result", type=Path)
    ap.add_argument("--candidates", type=Path)
    ap.add_argument("--cost-usd", type=float)
    args = ap.parse_args(argv)
    if not (args.run / "meter").is_dir():
        print("run_meter_directory_missing", file=sys.stderr)
        return 2
    gt_result = None if args.gt_result is None else _json(args.gt_result)
    candidates = None if args.candidates is None else _json(args.candidates)
    if (args.gt_result is not None and gt_result is None) or (args.candidates is not None and candidates is None):
        print("input_unreadable", file=sys.stderr)
        return 2
    result = metrics(args.run, union=args.union, excluded=args.excluded, gt_result=gt_result, candidates=candidates,
                     cost=args.cost_usd)
    print(json.dumps(result, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

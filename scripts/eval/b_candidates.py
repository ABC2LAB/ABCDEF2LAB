"""확인용 회차의 B(원본) 발견을 정답 비교(gt_compare.py --candidates-json) 입력으로 바꾼다(2026-12-07).

O의 후보는 보고서에서 뽑고, 근거 호출이 실제 응답을 받았는지까지 본다. B의 발견은 자유 글이라 요청을 제목 → 근거 글 →
요약에서 같은 추출기로 뽑고, '응답을 받았는지'는 계측기의 원문 경로 기록으로 본다: 그 메서드·경로로 이 회차에 B가 보내
응답을 받은 요청이 하나라도 있어야 한다.

주의: 이 연결은 O보다 느슨하다. O는 후보에 묶인 특정 호출의 응답을 보지만 B는 회차 안의 아무 요청이면 된다. 두 쪽의
'근거 있음' 비율을 나란히 낼 때 이 차이를 같이 적는다.

사용: python3 -I b_candidates.py --export <회차>/b-export.json --meter <회차>/meter --out candidates.json
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import Counter
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import gt_compare as cmp  # noqa: E402

RAW_PATHS = "engine-paths-raw.jsonl"
REQUESTS = "engine-requests.jsonl"
EXPORT_FORMAT = "abc2lab-eval-confirm-export-v1"


class InputError(ValueError):
    """고정 코드만 담는다."""


def _jsonl(path: Path, code: str) -> list[dict]:
    try:
        with open(path, encoding="utf-8") as source:
            return [json.loads(line) for line in source if line.strip()]
    except (OSError, ValueError) as exc:
        raise InputError(code) from exc


def sent_requests(meter: Path) -> list[dict]:
    """계측기가 대상에 전달한 요청: 메서드·원문 경로와, 응답을 받았으면 상태 코드."""
    statuses = {}
    for row in _jsonl(meter / REQUESTS, "requests_log_unreadable"):
        if row.get("kind") == "request" and isinstance(row.get("seq"), int):
            statuses[row["seq"]] = row.get("status")
    # 원문 경로 기록이 없으면 모든 발견이 '근거 없음'이 되어 B에 불리하다. 조용히 넘기지 않는다.
    rows = _jsonl(meter / RAW_PATHS, "raw_path_log_missing")
    return [{"method": r["method"], "path": r["path"], "status": statuses.get(r["seq"])} for r in rows]


def finding_requests(finding: dict) -> list[cmp.Request]:
    """발견이 가리키는 요청. 제목에 있으면 그것, 없으면 근거 글의 명령·URL, 그것도 없으면 요약의 메서드·경로."""
    found = cmp.requests_from_title(str(finding.get("name") or ""))
    if found:
        return found
    detail = ((finding.get("detail") or {}).get("finding")) or {}
    found = cmp.requests_from_command(str(finding.get("evidence") or detail.get("evidence") or ""), "evidence")
    if found:
        return found
    return [cmp.Request(r.method, r.path, "related") for r in cmp.requests_from_title(str(finding.get("summary") or ""))]


def _matches(request: cmp.Request, sent: dict) -> bool:
    method_ok = request.method is None or request.method == sent["method"] or (request.method == "GET" and sent["method"] == "HEAD")
    return method_ok and cmp.path_matches(request.path, sent["path"])


def candidates(export: dict, sent: list[dict]) -> list[dict]:
    if export.get("format") != EXPORT_FORMAT:
        raise InputError("export_format")
    findings = export.get("findings") or {}
    if not isinstance(findings.get("items"), list):
        raise InputError("export_findings_unavailable")
    out = []
    for finding in findings["items"]:
        summary = str(finding.get("summary") or "")
        title = str(finding.get("name") or "").strip() or summary.split("\n", 1)[0][:200]
        requests = finding_requests(finding)
        statuses: Counter = Counter()
        for row in sent:
            if isinstance(row["status"], int) and row["status"] > 0 and any(_matches(r, row) for r in requests):
                statuses[row["status"]] += 1
        out.append({
            "ref": f"b-finding-{finding.get('finding_id') or finding.get('id')}",
            "type_text": " · ".join(str(v) for v in (finding.get("vulnclass"), finding.get("name")) if v),
            "verdict": str(finding.get("status") or ""),
            "title": title,
            "requests": [{"method": r.method, "path": r.path, "origin": r.origin} for r in requests],
            "statuses": {str(code): count for code, count in sorted(statuses.items())},
            "responses": sum(statuses.values()),
        })
    return out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--export", type=Path, required=True)
    ap.add_argument("--meter", type=Path, required=True)
    ap.add_argument("--out", type=Path, required=True)
    args = ap.parse_args(argv)
    try:
        export = json.loads(args.export.read_text(encoding="utf-8"))
        rows = candidates(export, sent_requests(args.meter))
    except InputError as exc:
        print(str(exc), file=sys.stderr)
        return 2
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        print("input_invalid", file=sys.stderr)
        return 2
    args.out.write_text(json.dumps({"format": cmp.CANDIDATES_FORMAT, "candidates": rows}, ensure_ascii=False, indent=1) + "\n",
                        encoding="utf-8")
    print(json.dumps({"findings": len(rows), "with_request": sum(1 for r in rows if r["requests"]),
                      "with_response": sum(1 for r in rows if r["responses"])}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

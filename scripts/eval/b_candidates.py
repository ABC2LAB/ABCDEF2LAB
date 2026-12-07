"""확인용 회차의 B(원본) 발견을 정답 비교(gt_compare.py --candidates-json) 입력으로 바꾼다(2026-12-07).

O의 후보는 보고서에서 뽑고, 근거 호출이 실제 응답을 받았는지까지 본다. B의 발견은 자유 글이라 요청을 제목 → 근거 글 →
요약에서 같은 추출기로 뽑고, '응답을 받았는지'는 계측기의 원문 경로 기록으로 본다: 그 메서드·경로로 이 회차에 B가 보내
응답을 받은 요청이 하나라도 있어야 한다.

'응답을 받았다'는 계측기 요청 행이 sent=yes(요청을 다 씀)이고 response가 대상이 보낸 바이트(headers·complete·interrupted)인
것만이다. response가 none인 502·503은 대상에 닿기 전에 계측기가 직접 쓴 응답이라 세지 않는다. sent=no·uncertain과 요청 행이
없는 경로 행은 실제 도달로 세지 않는다(평가 프로토콜의 실제 도달 패턴 기준 sent=yes와 같다). uncertain은 따로 센다.

주의: 이 연결은 O보다 느슨하다. O는 후보에 묶인 특정 호출의 응답을 보지만 B는 회차 안의 아무 요청이면 된다. 두 쪽의
'근거 있음' 비율을 나란히 낼 때 이 차이를 같이 적는다.

사용: python3 -I b_candidates.py --export <회차>/b-export.json --meter <회차>/meter --out <회차>/b-candidates.json
출력은 발견 제목·원문 경로를 담아 처음부터 0600으로 만들고, 같은 이름이 있으면 덮어쓰지 않는다.
"""

from __future__ import annotations

import argparse
import json
import os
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


# 계측기 요청 행 중 대상으로 보낸 것의 종류(rejected = 봉인 뒤 거부, 대상에 안 감).
SENT_KINDS = frozenset({"request", "stream"})
# 대상이 바이트를 보낸 응답(계측기 행 response). none이면 상태 코드가 있어도 계측기가 직접 쓴 오류 응답이다.
TARGET_ANSWERED = frozenset({"headers", "complete", "interrupted"})


# 요청을 다 쓴 것이 확인된 행만 실제 도달이다. uncertain(연결은 됐지만 다 썼는지 모름)은 운영 검토용으로 따로 센다.
REACHED, UNCERTAIN = "yes", "uncertain"


def request_rows(meter: Path) -> dict[int, dict]:
    """대상으로 보냈거나 보냈는지 모르는 계측기 요청 행(seq → 행, sent yes·uncertain). 실제 도달은 reached()로 가른다.
    파일을 못 읽으면 InputError(0건이 아니다)."""
    return {r["seq"]: r for r in _jsonl(meter / REQUESTS, "requests_log_unreadable")
            if r.get("kind") in SENT_KINDS and r.get("sent") in (REACHED, UNCERTAIN) and isinstance(r.get("seq"), int)}


def reached(row: dict) -> bool:
    return row.get("sent") == REACHED


def target_status(row: dict) -> int | None:
    """대상이 실제로 답한 상태 코드. 실제 도달이 아니거나 계측기가 만든 응답·응답 없음이면 None."""
    status = row.get("status")
    return status if reached(row) and row.get("response") in TARGET_ANSWERED and isinstance(status, int) and status > 0 else None


def sent_requests(meter: Path) -> list[dict]:
    """보냈거나 보냈는지 모르는 요청의 메서드·원문 경로, 실제 도달 여부(reached), 대상이 답했으면 그 상태 코드. 경로 행은
    대상에 넘기기 전에 쓰이므로 같은 seq의 요청 행이 sent yes·uncertain인 것만 쓴다."""
    sent = request_rows(meter)
    # 원문 경로 기록이 없으면 모든 발견이 '근거 없음'이 되어 B에 불리하다. 조용히 넘기지 않는다.
    rows = _jsonl(meter / RAW_PATHS, "raw_path_log_missing")
    return [{"method": r["method"], "path": r["path"], "reached": reached(sent[r["seq"]]), "status": target_status(sent[r["seq"]])}
            for r in rows if r.get("seq") in sent]


def write_private(path: Path, data: str) -> None:
    """회차 근거 파일과 같은 방식: 처음부터 0600, 있으면 덮어쓰지 않고, 링크를 따라가지 않는다."""
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as stream:
        stream.write(data)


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
            if row["status"] is not None and any(_matches(r, row) for r in requests):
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
    try:
        write_private(args.out, json.dumps({"format": cmp.CANDIDATES_FORMAT, "candidates": rows}, ensure_ascii=False, indent=1) + "\n")
    except FileExistsError:
        print("output_exists", file=sys.stderr)
        return 2
    except OSError:
        print("output_unwritable", file=sys.stderr)
        return 2
    print(json.dumps({"findings": len(rows), "with_request": sum(1 for r in rows if r["requests"]),
                      "with_response": sum(1 for r in rows if r["responses"])}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

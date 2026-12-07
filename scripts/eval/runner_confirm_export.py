"""확인용 회차(purpose=wiring_check)의 B(원본 엔진) 원문 기록 내보내기(2026-12-07 사용자). 공식 회차에서는 부르지 않는다.

엔진 DB는 `compose down`과 함께 사라지므로 down 전에 루프백 API를 GET으로만 읽는다. 정답 비교·근거 비율을 세려는 것이라
발견(유형·제목·본문·근거·묶인 트래픽), 목표(문장·상태·시각), 탐색 그래프(의도·사실·목표와 그 연결), 활동 기록(도구 호출
이름·시각, 목표 닫기·발견 보고 도구는 입력까지)을 원문 그대로 담는다. 대상 응답과 시험 계정 값이 들어갈 수 있다(평가 대상은
공개 연습 대상이고 회차 디렉터리는 0600이다). 러너의 관리자 비밀번호와 토큰은 담지 않는다.

구역 하나를 못 읽어도 다른 구역은 남긴다. 실패는 회차를 무효로 하지 않고 그 구역의 `error`에 고정 코드로 남긴다.
API 형식은 고정 baseline(e53a79f)의 것이다.
"""

from __future__ import annotations

import http.client
import json
from urllib.parse import urlencode

from runner_engine import AdminSecret, EngineAPIError, _get, login

FORMAT = "abc2lab-eval-confirm-export-v1"
FILE_NAME = "b-export.json"
# 한 응답과 전체 읽기의 상한. 원본 그래프 API는 노드 2000·간선 5000에서 자르고 활동 목록은 한 번에 500줄까지다.
MAX_RESPONSE_BYTES = 16 * 1024 * 1024
MAX_TOTAL_BYTES = 128 * 1024 * 1024
ACTIVITY_PAGE = 500
MAX_ACTIVITY_PAGES = 200
MAX_DETAILS = 2000
# 입력(detail)까지 읽는 도구: 목표를 닫은 근거와 발견 보고, 사실 기록. 원본 도구 이름이다.
DETAIL_TOOLS = ("prove_goal", "goal_met", "report_finding", "record_fact")


class _Reader:
    def __init__(self, get, headers: dict, timeout: float):
        self.get, self.headers, self.timeout, self.read = get, headers, timeout, 0

    def json(self, path: str):
        if self.read >= MAX_TOTAL_BYTES:
            raise EngineAPIError("export_too_large")
        try:
            status, data = self.get(path, self.headers, self.timeout)
        except (OSError, http.client.HTTPException, ValueError, OverflowError):
            raise EngineAPIError("export_unreachable") from None
        if status != 200:
            raise EngineAPIError(f"export_http_{status}")
        if len(data) > MAX_RESPONSE_BYTES:
            raise EngineAPIError("export_too_large")
        self.read += len(data)
        try:
            return json.loads(data.decode("utf-8"))
        except (UnicodeError, ValueError):
            raise EngineAPIError("export_invalid") from None


def _section(action) -> dict:
    try:
        return action()
    except EngineAPIError as exc:
        return {"error": str(exc)}
    except (KeyError, TypeError, ValueError, AttributeError):
        return {"error": "export_invalid"}


def _goals(reader: _Reader, task_id: str) -> dict:
    return {"items": list(reader.json(f"/api/tasks/{task_id}/goals")["goals"] or [])}


def _graph(reader: _Reader, task_id: str) -> dict:
    body = reader.json("/api/exploration/graph?" + urlencode({"task": task_id}))
    return {"nodes": list(body["nodes"] or []), "edges": list(body["edges"] or [])}


def _findings(reader: _Reader, task_id: str) -> dict:
    items = reader.json("/api/exploration/findings?" + urlencode({"task": task_id}))
    if not isinstance(items, list):
        raise EngineAPIError("export_invalid")
    out = []
    for item in items:
        row = dict(item)
        # 목록에는 상세 보고서와 묶인 트래픽이 없다. 발견 표 번호(finding_id)가 있으면 상세를 더 읽는다.
        ref = str(row.get("finding_id") or "")
        if ref.isdigit():
            row["detail"] = _section(lambda: {"finding": reader.json(f"/api/exploration/findings/{ref}")})
        out.append(row)
    return {"items": out}


def _activity(reader: _Reader, task_id: str) -> dict:
    rows, since, truncated = [], 0, True
    for _ in range(MAX_ACTIVITY_PAGES):
        body = reader.json("/api/exploration/activity?" + urlencode({"task": task_id, "since": since, "limit": ACTIVITY_PAGE}))
        items, cursor = list(body["items"] or []), body["cursor"]
        if not items:
            truncated = False
            break
        if type(cursor) is not int or cursor <= since:
            raise EngineAPIError("export_invalid")
        rows += items
        since = cursor
    details = 0
    wanted = {row.get("tool_use_id") for row in rows if row.get("kind") == "tool_use" and row.get("tool") in DETAIL_TOOLS}
    wanted.discard(None)
    for row in rows:
        # 호출 입력(tool_use)과 그 결과(tool_result, 거절 문장 포함)를 함께 읽는다.
        if row.get("tool_use_id") not in wanted or details >= MAX_DETAILS:
            continue
        details += 1
        seq = int(row["seq"])
        got = _section(lambda: {"detail": reader.json(f"/api/exploration/activity/{seq}?" + urlencode({"task": task_id}))["detail"]})
        row.update(got if "detail" in got else {"detail_error": got["error"]})
    return {"items": rows, "truncated": truncated, "details_read": details}


def export(port: int, secret: AdminSecret, task_id: str, timeout: float, *, get=None, sign_in=login) -> dict:
    """작업 하나의 원문 기록. 예외를 올리지 않는다(실패는 error 칸). get·sign_in은 시험에서 바꾼다."""
    record = {"format": FORMAT, "task_id": task_id}
    if not isinstance(task_id, str) or not task_id.isdigit():
        return dict(record, error="export_task_invalid")
    if get is None:
        def get(path, headers, limit_seconds):
            return _get(port, path, headers, limit_seconds, MAX_RESPONSE_BYTES)
    try:
        token = sign_in(port, secret, timeout)
    except EngineAPIError as exc:
        return dict(record, error=str(exc))
    reader = _Reader(get, {"Authorization": f"Bearer {token}"}, timeout)
    for name, action in (("goals", _goals), ("findings", _findings), ("graph", _graph), ("activity", _activity)):
        record[name] = _section(lambda: action(reader, task_id))
    return record

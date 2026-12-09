# E③ 확정 항목 후속 이행점검 실행·API 계약

상태: 백엔드 v1. 원본 재현·판정 규칙은 `remediation-followup-program.md`를 따른다. 웹 화면은 아래 '작업대 연결' 문단의 범위만 쓴다.

## 실행 경계

- 정상 완료한 원래 진단의 E③ 제품 확정 항목과 그 항목에 저장한 조치 기록만 선택한다. 원본 후보나 다른 작업의 항목을 입력으로 승격하지 않는다.
- 계획은 원래 동결 선언·E③ 판정·생성 객체 ID·계정 자격 판과 지금 승인 대상·범위·학습 로그인 방법을 대조한다. 계획 자체에는 송신 권한이 없다.
- 모델 없는 프로그램 실행이라 계정 결속은 검증 전용 계정(multi-account-authorization §2-2)까지 포함한다. 원래 회차의 A·B 계정 판만 쓰므로 검증 전용 포함 여부가 대조 대상을 바꾸지 않는다.
- 로그인은 그 계정의 지금 verified 학습 방법만 쓴다. 검증 전용 계정만 그 방법이 없을 때 같은 대상 다른 계정의 verified 방법 모양을 빌린다(model-login-attempts §6-2 '형제 검증 방법'). 선택 후보 검증 로그인이 verified를 해제·재사용 보류하면(선택 후보 학습 로그인 계약 §5-1) E③가 다시 검증하기 전까지 그 계정의 후속 실행도 `login_method_unverified`로 막힌다.
- 승인 후 별도 task와 새 E② 권한을 발급한다. 정확한 GET 신원·객체 조회, 검증된 방법의 로그인 POST 및 필요할 때 준비 GET만 허용한다. 모델·Planner·E③ 발급과 쓰기는 없다. 원래 실행의 lease와 리셋 게이트를 재사용하지 않는다.
- 후속 정책에는 워크플로 칸이 없다. 원래 진단이 워크플로 모드(AI 자동·사용자 승인)였으면 그 운영자 제외 경로를 실행 정책 최상위 `excluded_paths`로 이어받아 E②가 송신마다 같은 규칙으로 거부한다(`detachFollowupWorkflow`, 사용자 선택형 후속 검토와 같다 — selected-access-review §4). 이전에는 워크플로 칸을 지우면서 제외 경로 집행이 빠졌다(2026-12-02 작업 16 종단에서 발견).
- 송신 직전 현재 승인·계정·원본 digest·계획·실행 상태를 다시 검사한다. 회차당 최대 8항목, 항목당 대상 요청 최대 10건, 요청당 10초, 실행 비용 0이다. 기한은 승인·설치·실행 제한 중 이른 값이다.
- 응답 비밀값은 보호된 E② 검사 안에서만 비교한다. 반환·저장하는 것은 판정, 고정 사유, 실행 키 digest와 감사 호출 참조다. Host 봉인까지 확인한 뒤에만 완료 판정을 저장한다.
- 실행이 중단되거나 재시작되면 송신 결과를 추정하거나 자동 재송신하지 않고 실패로 기록한다. 사용자는 별도 키로 새 요청을 만들 수 있다.

## 제품 API

관리자 인증과 원래 task 소유권 검사 후에만 동작한다. 모든 경로의 `{task}`는 원래 진단 task ID이고 `{key}`는 요청자가 만든 멱등키(영숫자로 시작, 8~128자, 이후 영숫자·점·밑줄·하이픈)다. 조회는 저장 자료만 읽고 대상에 송신하지 않는다.

| 메서드·경로 | 본문 | 응답 |
|---|---|---|
| `GET /api/product/tasks/{task}/remediation-followups` | 없음 | 해당 작업의 요청 목록, 최신순. 빈 목록은 `[]` |
| `GET /api/product/tasks/{task}/remediation-followups?request_id={key}` | 없음 | 요청 한 건과 전체 이벤트·결과 |
| `POST /api/product/tasks/{task}/remediation-followups` | `{"request_id":"...","items":[{"record_id":1,"entry_id":"product-verdict-1","original_digest":"<sha256>"}]}` | 201, 접수된 요청. 같은 키·같은 선택의 재요청도 같은 요청 반환 |
| `POST /api/product/tasks/{task}/remediation-followups/{key}/plan` | 빈 본문 | 원본·현재 조건 검증 후 계획과 `awaiting_approval` |
| `POST /api/product/tasks/{task}/remediation-followups/{key}/approve` | `{"plan_digest":"<sha256>"}` | 승인 기록 후 비동기 실행 예약 |
| `POST /api/product/tasks/{task}/remediation-followups/{key}/reject` | 같은 본문 | `rejected` |
| `POST /api/product/tasks/{task}/remediation-followups/{key}/execute` | 같은 본문 | 승인된 요청의 비동기 실행 예약. 승인 대신 쓸 수 없음 |
| `POST /api/product/tasks/{task}/remediation-followups/{key}/cancel` | 같은 본문 | `cancelled`, 실행 중이면 취소 전달 |

`entry_id`는 원래 회차 제품 판정(`product-verdict-<id>`) 또는 사용자가 고른 후속 검토가 확정한 원본 후보 항목(`candidate-<id>`, 작업 16)이다. 둘 다 준비 서비스 `followup_sources`가 돌려준 목록에 있어야 받고(아니면 409 `followup_original_unavailable`), 항목 추가 트리거가 같은 결속을 다시 본다.

POST 본문은 `application/json`이다. 처리 상태는 `requested → planned → awaiting_approval → approved → running → completed`이며, 승인 대기에서는 `rejected` 또는 `expired`, 승인·실행 중에는 `cancelled`·`expired`·`failed`가 가능하다. `latest`는 현재 처리 상태이고 `events`는 변경 불가 이력이다. `results`는 `completed`일 때만 있다. 판정 `fixed`, `reproduced`, `inconclusive`와 처리 상태를 혼합하지 않는다. `approval_ref`는 승인 결속 참조이며 전송 자체의 증거가 아니다. 실제 송신은 `results[].audit_refs`와 새 실행 task·run 참조로 대조한다.

오류는 `{"error":"<고정 사유>"}` 형태다. 인증 401, 다른 작업 403, 없는 요청 404, 바뀐 계획·이미 닫힌 결정·원본 불일치 409, 저장소·준비 서비스 장애 503을 쓴다. 계획 불가에는 `followup.PlanReasons`(결과 사유 + 계획 전용 사유 `object_id_not_supported`)의 고정 사유를 409로 돌려준다. `followup_plan_changed`가 오면 새 계획을 임의 승인하지 말고 현재 상태를 다시 조회한다.

## 합성 응답 예시

```json
{
  "id": 17,
  "source_task": 41,
  "requester": "ARTEX",
  "request_key": "review-book-001",
  "requested_at": "2026-12-01T00:00:00Z",
  "items": [{"record_id": 9, "entry_id": "product-verdict-7", "original_digest": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],
  "latest": {"step": 6, "state": "completed", "reason": "completed", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "approval_ref": "approval-synthetic", "execution_task": 52, "run_ref": "run-remediation-followup-17-synthetic", "at": "2026-12-01T00:05:00Z"},
  "events": [
    {"step": 1, "state": "requested", "reason": "requested", "at": "2026-12-01T00:00:00Z"},
    {"step": 2, "state": "planned", "reason": "planned", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "at": "2026-12-01T00:01:00Z"},
    {"step": 3, "state": "awaiting_approval", "reason": "awaiting_approval", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "at": "2026-12-01T00:01:00Z"},
    {"step": 4, "state": "approved", "reason": "operator_approved", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "approval_ref": "approval-synthetic", "at": "2026-12-01T00:02:00Z"},
    {"step": 5, "state": "running", "reason": "execution_started", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "approval_ref": "approval-synthetic", "execution_task": 52, "run_ref": "run-remediation-followup-17-synthetic", "at": "2026-12-01T00:03:00Z"},
    {"step": 6, "state": "completed", "reason": "completed", "plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "approval_ref": "approval-synthetic", "execution_task": 52, "run_ref": "run-remediation-followup-17-synthetic", "at": "2026-12-01T00:05:00Z"}
  ],
  "plan": {"plan_digest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "scope_digest": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", "max_requests": 10, "request_timeout_ms": 10000, "expires_at": "2026-12-01T00:10:00Z"},
  "results": [{"position": 1, "outcome": "fixed", "reason": "cross_read_denied", "rule_version": "remediation-followup-program/v1", "evidence_digest": "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", "audit_refs": [{"call_ref": "call_synthetic", "attempt_ref": "attempt_synthetic"}], "completed_at": "2026-12-01T00:05:00Z"}]
}
```

예시는 형태 설명용 합성 자료다. 실제 단계 수·사유·참조값은 저장된 사건을 따른다.

## 보고서 연동

한 후속 실행의 A·B 등록 계정은 각각 최대 한 번 재로그인한다. 여러 조치를 선택해도 로그인 POST를 조치마다 반복하지 않고, 각 조치의 신원 GET·객체 GET은 별도로 송신·감사한다. 로그인 POST 결과가 불명이면 남은 조치의 대상 송신을 멈추고 `result_unknown`으로 남긴다. Host의 v3 봉인 확인 결과가 없거나 발급 근거가 봉인 체인에 포함되지 않으면 완료 판정을 저장하지 않는다.

후속 요청 접수 때 `product_api`는 보고서 전체를 직접 읽지 않는다. 준비 서비스의 비공개 `product_control/followup_sources` 조회가 `product_runtime` 역할로 저장 보고서와 동일한 종료 기록·정책 동결본·E③ 정본·봉인 검사를 수행한 후 `task_id`, `run_completed`, 검증된 `confirmed_entries`만 돌려준다. 관리 API는 응답의 작업 결속을 확인하고 선택 항목·저장 조치 digest를 대조한다. 진행 중 회차는 `diagnosis_not_completed`, 확정 목록에 없는 항목은 `followup_original_unavailable`이다. 준비 서비스/원천을 확인할 수 없으면 `followup_source_unavailable`이다. 조회만으로 대상 송신이나 모델 호출을 하지 않는다. 계획과 송신 직전에는 원본·범위를 다시 확인한다. `product_api`에 `diagnosis_workflows`·`request_approvals` SELECT 권한을 추가하지 않는다.

DB 사건 트리거는 `requested`·`approved`·`rejected`의 추가를 관리 API 역할 또는 설치 소유자로 제한한다. `planned`·`awaiting_approval`는 준비 서비스의 실행 역할이 계획 표와 같은 트랜잭션에서 추가한다. 실행 역할은 운영자 승인·거부 사건을 직접 만들 수 없다. 같은 원본 조치에 대해 첫 요청이 `approved` 또는 `running`인 동안 다른 요청의 승인은 원본 행 잠금 아래 거부된다. 종료 뒤 새 요청은 별도 이력으로 가능하다.

`GET /api/report/diagnostic?task={task_id}&audience=internal&format=followup-json`은 인증된 내부 보고서 호스트의 읽기 전용 현재 투영이다. 응답은 `version: remediation-followup-report/v1`, `task_id`, `remediation_followups`를 제공한다. 각 행은 `entry_id`, `request_id`, `state`, `reason`, `outcome`, `previous_outcome`, `stale`를 제공한다. 행이 없으면 빈 배열이다. 이는 `review-json`(업무 규칙 검토)과 다른 형식이며 조회만으로 대상 송신이나 모델 호출을 하지 않는다. 최신 시도가 실패·취소되면 `outcome`은 비고 과거 완료 판정은 `previous_outcome`에 남는다. 원본 조치 digest가 바뀌면 `stale=true`, `reason=original_changed`이며 현재 고쳐짐으로 표시하지 않는다. 원본 E③ 제품 확정 근거가 현재 보고서에서 유효하게 투영되지 않으면 `stale=true`, `reason=original_verdict_unverified`로 표시한다. 서버 생성 HTML·DOCX도 같은 투영을 쓴다. 과거 다운로드 파일은 바뀌지 않는다.

```json
{"version":"remediation-followup-report/v1","task_id":42,"remediation_followups":[{"entry_id":"product-verdict-7","request_id":16,"state":"failed","outcome":"","reason":"execution_interrupted","previous_outcome":"fixed","stale":false}]}
```

UI는 원래 진단 보고서에서 확정 항목의 조치 기록을 선택하고, 계획·승인·상태 조회·중지·이력을 위 API에 연결한다. 화면 문구와 버튼 구현은 UI 담당 범위다.

작업대 연결(2026-12-02 팀 결정, 화면 담당 리뷰): 보고서 [이행점검] 탭 아래 '프로그램 재현' 칸이 이 API를 쓴다. 조치 자료를 읽은 뒤 저장한 조치 중 `product-verdict-N`은 `product_entries`에 있는 행만, `candidate-N`은 `entries`의 해당 행이 `selected_access_review_e3` 검증·`confirmed` 결과·원본 읽기 성공인 경우만 줄로 둔다. 두 종류 모두 조치 원본 digest가 있어야 한다. 실제 접수 여부는 서버가 요청 때 다시 정한다. 줄마다 그 조치의 가장 최근 요청 상태와(끝난 요청이면) 결과·사유를 보인다. 요청은 조치 하나씩 보내며, 요청 뒤 바로 계획을 세우고, 계획(대상 요청 최대 건수·요청당 제한·승인 기한)을 보인 뒤 운영자가 승인하거나 거절한다. 승인·실행 중에는 중지만 둔다. 계획을 못 세운 요청은 '요청함'으로 남으므로 같은 요청으로 계획을 다시 세울 수 있다. 프로그램 결과는 같은 탭의 담당자 판정·종결 현황·대시보드 '조치 완료'에 넣지 않는다. v1 범위 안내(표식 기반 확정만 자동 재현)는 화면과 서버 생성 HTML·DOCX에 같이 적는다.

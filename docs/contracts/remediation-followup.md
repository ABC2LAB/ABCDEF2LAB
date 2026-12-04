# 저장 보고서 이행점검 API

운영자는 원래 보고서를 열어 저장된 조치와 검증 기준을 읽고, 같은 대상의 후속 회차를 직접 선택해 판정한다. 이 API는 저장된 보고서와 담당자 판정만 읽고 쓴다.

## 조회와 회차 선택

- `GET /api/tasks/{source_task}/remediation-followup`은 원래 조치 전체를 돌려준다. `entry`를 반복해 표시할 조치를 고를 수 있다. `current_task`는 이행점검 근거를 고를 회차이고 `general_task`는 추가 발견을 읽을 일반 점검 회차다. 각 ID는 원래 작업보다 크고, 같은 대상 ID와 origin에 결속돼야 한다. 원래 작업과 선택한 각 작업에 대해 조회 권한을 확인한다.
- `items[].original_requests`는 원래 보고서의 감사 완료 관찰에서 확인한 `method`, 표시용 `path`, 비교용 `vuln_class`의 목록이다. 원래 조치의 현재 저장 판본과 관찰이 결속된 경우에만 값을 제공한다. `HTTPObservation.Endpoint`는 같은 기능 묶음용 일반화 값(`{segment}`·`{resource}`)이고 비교 근거가 아니다. 보고서 단계 경로(`path`)는 표시 전용으로, E②가 보호 값 검사를 통과시켜 남긴 요청 대상 원문(`request_target`: 경로 + 질의, 2048바이트 이하, 보내지 않은 시도는 뒤에 `(보내지 않음)`, 승인 origin 밖 거부 시도는 `scheme://host` 포함)이 있으면 그 원문, 없으면 옛 관찰의 실제 요청 경로(`request_path`, digest 일치), 그것도 없으면 일반화 값이다(2026-12-04 팀 지시: 보고서 경로 가림 해제, 절대규칙 2). 후보 근거의 256KiB 상한에 닿으면 뒤 관찰의 표시 원문부터 생략하고 일반화 값으로 보인다. 보내지 않은 시도는 보고서·조치 맥락에만 보이며 `original_requests`에는 들지 않는다. 조치 상세·보고서의 관찰 행 표시 경로(`observed_endpoint`)도 같은 원문이다. 관찰 요약 글은 저장 글이 E②가 그 관찰로 만든 일반화 요약과 정확히 같을 때만, 같은 요약을 원문 경로로 다시 쓴 글로 보인다(사람이 고친 글은 그대로). 모두 표시용 사본에만 쓰고 저장 맥락(관찰 행 `endpoint`·요약)과 그 묶음은 일반화 값 그대로다. 대신 AI 수정 작업용 프롬프트에는 같은 원문을 조치 입력 `observed_targets`(관찰 행 `evidence_ref`·`method`·`target`·`sent`, 라벨 없이 보낸 여부를 따로 둠)로 싣는다. 맥락의 실행 관측 행에 이어진 것만 그 순서대로, 원문 하나 2048바이트·합계 16KiB까지 싣는다. URL 인코딩과 폼 질의를 반복해서 푼 지시문 모양은 제외한다. 합계 16KiB 또는 저장 기록 256KiB 상한을 넘으면 뒤부터 빼고 `observed_targets_truncated`로 알린다. 이 칸은 입력 해시에 들어간다. 이 칸이 생기기 전에 만든 조치 자료(저장 입력에 칸이 없음)는 같은 근거에서 낡음으로 보지 않고 그대로 유효하며, 다시 만들면 원문이 실린다(2026-12-05). 이행점검 표시 경로 상한은 요청 대상 원문 상한과 같은 2048이다. 비교는 같은 `call_ref`와 시도 순번에 결속된 실제 요청 `EscapedPath`와 그 digest로 서버 내부에서만 한다. 보고서 HTML·DOCX 및 조치 상세의 후보 원문 근거는 `request_path`를 지우지 않고 그대로 보인다. 이행점검 API에는 비교용 digest를 제공하지 않는다. 자체 보호값이 있어 원문을 보류한 경로, query가 있는 요청, 정확 경로가 없는 과거 관찰은 비교에 쓰지 않는다.
- `current.findings[].observations[]`의 `reviewable`은 현재 회차의 관찰이 완료·감사·범위 조건 및 시도별 실제 경로 결속을 충족한다는 뜻이다. 서버가 원본 조치와 정확 경로·메서드·유형을 대조한 결과를 `matching_original_entries`에 원본 `entry_id` 목록으로 제공한다. 화면은 `reviewable=true`이고 이 목록에 선택한 조치가 있는 관찰만 판정 근거로 제공한다. PUT은 서버 내부의 동일 비교 키로 다시 확인한다. `path`는 표시 전용이다. 담당자는 계정·입력 등 나머지 확인 조건과 검증 기준을 별도로 대조한다.
- 유형 비교는 SQLi/SQL Injection, XSS/Cross-Site Scripting, SSRF/Server-Side Request Forgery 등 좁게 열거한 별칭만 정규화한다. 후보의 원문 `vuln_class`는 바꾸지 않는다. IDOR와 BOLA, 인증과 인가, SQLi와 명령 주입은 서로 다른 유형이다.
- `items[].result`는 `fixed`(수정 확인), `reproduced`(다시 관찰됨), `inconclusive`(확인 불가) 중 하나다. 현재 회차에 후보가 없거나 비교할 원래 관찰이 없으면 `inconclusive`로 남는다. 일반 점검에서 **추가 발견 0건**은 `results_state=available`이고 해당 회차의 추가 항목이 비었을 때 표시한다.

## 판정 저장과 근거 변경

- `PUT /api/tasks/{source_task}/remediation-followup?current_task={id}`는 원래 조치의 `entry_id`, `record_id`, `original_digest`와 관찰의 `evidence_entry_id`, `step_id`, `binding_digest`를 서버에서 다시 확인한다. `fixed`와 `reproduced`는 완료된 후속 회차의 감사 완료 관찰, 현재 승인과 회차 제외 경로 검사, 원래 관찰과 같은 경로·메서드·유형, 담당자의 직접 비교를 요구한다. `conditions_comparable`은 둘 다 참이고 `all_criteria_met`은 `fixed`일 때 참이다. 근거가 맞지 않으면 409를 반환한다.
- `inconclusive`는 결과가 준비된 후속 회차에서 관찰 없이도 저장할 수 있다. `reason`은 `insufficient_evidence`, `outside_scope`, `conditions_changed`, `access_unavailable` 중 하나다. 최초 `expected_revision`은 0이며, 수정할 때는 직전 `review.revision`을 보낸다. 근거가 계속 유효한 같은 판정 요청을 다시 보내면 기존 판본을 반환한다.
- 조회할 때도 같은 대조를 적용한다. 저장 후 관찰이나 원래 조치 판본이 바뀌거나 승인 만료·철회·범위 변경으로 관찰을 다시 사용할 수 없으면 현재 결과는 `inconclusive`, 이유는 `review_evidence_changed`가 된다. 저장된 판정은 보존하며 응답의 `review`에는 판본·담당자·시각을 남긴다.

## 요청 제한과 운영 기록

쿼리와 JSON 본문은 각각 최대 8 KiB이고, 요청 처리 제한 시간은 15초다. 준비 서비스 또는 저장소 장애는 503으로 반환한다. 서버 로그에는 고정된 처리 단계와 사유를 남긴다. 이행점검 표가 없으면 `table_missing`, DB 권한이 없으면 `permission_denied`로 기록한다.

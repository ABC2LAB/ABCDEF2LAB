# 첫 통합 진단 JSONL 운영 기록

첫 진단 CLI의 개발자용 관측 기록이다. E② 송신 허가, 영속 감사 정본, 증거 또는 확정 취약점 판정을 대신하지 않는다.
실제 OpenRouter Qwen3.6·실제 승인 대상 수용 시험은 별도다. 합성 HTTP/모델/DB 시험을 실제 진단 완료로 세지 않는다.

## 생성 시점과 위치

`prepare-task`, `prepare-intents`, `run`, `serve`, `report`는 유효한 보호 실행 설정을 읽은 직후,
DB·모델·실행 호스트를 열기 전에 필수 JSONL 파일을 자동 생성한다. 별도 디버그 명령이나 외부 로그 서비스는 없다.
`check`는 기존 읽기 전용 준비 검사 그대로이며 진단 실행 기록을 만들지 않는다.
설정 자체가 읽히지 않거나 파싱되지 않으면 신뢰할 저장 경로를 알 수 없으므로 기존 stderr 오류만 반환한다.
이 경우 임의 경로나 현재 작업 디렉터리로 대체하지 않는다.

저장 기준은 보호 실행 설정의 `data_dir`이다.

- task ID를 이미 아는 `prepare-intents`, `report`: `<data_dir>/diagnostic-logs/task-<실제 ID>/<명령>-<임의 128비트 파일 식별자>.jsonl`
- task ID가 아직 없는 `prepare-task`, `run`, `serve`: `<data_dir>/diagnostic-logs/preparation/<명령>-<임의 128비트 파일 식별자>.jsonl`

뒤의 파일 식별자는 파일 충돌 방지용이며 task/run/call 식별자가 아니다.
알게 된 실제 task ID를 이후 행에 결속하므로 preparation 디렉터리도 검색해야 한다. 경로를 나중에 옮기거나 기존 파일에 이어 쓰지 않는다.
같은 task라도 프로세스마다 별도 파일이고, 반복 명령은 새 파일이다. `run_ref`는 파일명에 사용하지 않는다.

`diagnostic-logs`와 그 하위 디렉터리는 실행 UID 소유 `0700`, 파일은 실행 UID 소유 `0600`이다.
상위 경로는 기존 보호 입력 계약처럼 신뢰 가능한 root/실행 UID 소유 및 쓰기 권한을 검사한다.
symlink, hardlink, 상대·탈출 경로, 저장소 `.git` 아래 및 일반 `web/public/www/wwwroot` 경로는 거부한다.
운영자는 그 밖의 사용자 지정 웹 공개 경로에도 `data_dir`을 두면 안 된다. 파일 서버 설정을 자동 탐지하지 않는다.
파일을 `O_EXCL`로 만들며 매 쓰기/마감에 열린 FD와 현재 경로의 소유·권한·동일성을 다시 검사한다.
권한이 틀린 기존 디렉터리를 자동 chmod하거나 기존 파일을 덮어쓰지 않는다.

## 형식과 연결

각 행은 독립 JSON 객체다. `version=1`, UTC `timestamp`, 파일 안의 증가하는 `sequence`,
`level`, `component`, `event`, 실제 단계에 해당하는 `stage/status/reason_code`를 기록한다.
행은 mutex 안에서 직렬화·쓰기·동기화되므로 여러 Worker가 같은 프로세스의 파일을 써도 섞이지 않는다.
시각은 벽시계이므로 같은 파일의 정확한 기록 순서는 `sequence`를 우선한다.

- `task_id`, `intent_id`: 실제 DB/런타임 숫자 ID. 존재하지 않으면 생략한다.
- `run_ref`, `call_ref`, `attempt_ref`: 실제 프로그램 참조의 SHA-256. 임의 문자열·비밀이 원문으로 남지 않는다.
- `model/provider`: 고정 허용 식별자만 원문. 임의 로컬 모델이나 승인된 provider 식별자는 별도 해시 참조다.
- `duration_ms`, 토큰·비용·건수: 실제 관측값. 원문 에러를 분석해 숫자를 만들지 않는다.
- 입력 토큰 칸(2026-12-04): `input_tokens`는 제공자가 보고한 입력 전체(캐시 읽기 포함)다. `cache_read_input_tokens`는 그 가운데 캐시에서 읽은 몫(OpenRouter `usage.prompt_tokens_details.cached_tokens`, 로컬은 SDK가 받은 값)이고, `uncached_input_tokens`는 나머지다(둘의 합 = `input_tokens`). 두 칸은 `model_request_finished`(호출 하나)와 감독자·cli `run_summary`(회차 합)에 남고, 입력이 0이면 싣지 않는다. 회차 입력 토큰 상한(승인 manifest `max_input_tokens`·회차 예산)은 `uncached_input_tokens`만 센다. 캐시 읽기는 비용 상한이 실제 청구액으로 센다.
- 모델 제공자 요청 한도(429, `http_rate_limited`)의 `model_request_finished`에만 `retry_after_ms`(응답 `Retry-After`, 초·HTTP 날짜, 한 시간 상한), `provider_name`(응답 본문 `error.metadata.provider_name`, 영문·숫자·공백·`._/-`만 64바이트), `provider_error`(본문 `error.metadata.raw`, 없으면 `error.message`, 제어 문자는 공백·512바이트)가 있을 수 있다(사용자 결정 2026-11-26, 429 원인 분석). 진단 기록에서 원문을 싣는 유일한 칸이다. 전송이 이 호출의 API 키를 `[REDACTED]`로 가린 뒤에만 싣고, 제어 비밀은 남지 않는다(절대규칙 2). `provider_name`은 해시하지 않는다(`provider_ref`는 응답한 제공자의 해시 그대로).
- `goals`(`supervisor` `run_summary`만): 회차 목표 결론. `total`·`met`(계획자 판단 달성)·`unresolved`(프로그램이 이룰 수 없다고 닫은 미결, 판단 불가)·`open`(끝날 때 결론 없음)과 `unresolved_goals`(미결 목표별 `class` `idor`·`access_control`·`other`, `reason` 사유 어휘, 16개까지). 목표를 못 읽으면 칸이 없고 `observation_complete`는 거짓이다(계약 model-login-attempts.md §5-1).
- `goal_class`(`server` `goal_closed`만): 프로그램이 미결로 닫은 목표 유형. `reason_code`는 `test_accounts_unavailable`(`count`는 그때 인증 가능한 시험 계정 수) 또는 `planner_no_direction`(`count`는 의도 0개로 끝난 '멈춤' 라운드 수)이다.
- `request_split`(`cli` `run_summary`만): 회차 대상 요청 수를 나눈 상한과 쓴 수다. `run_requests`(N, 발급 실행 정책), `confirmation_cap`(E③ 확정 몫), `exploration_cap`(탐색에 준 상한 = (N − 확정 몫) × 설치 비율), `exploration_requests`(경계가 확정한 탐색 요청 수), `diagnosis_requests`(검증한 E② 저널의 모델·로그인 요청 수), `confirmation_requests`(확정 단계 요청 수). 모르는 칸은 비운다. 실행 정책 발급 전에 끝난 회차는 칸이 없다.
- `response_check`: transport가 HTTP 200 응답을 버린 검사(첫 하나). 회계 검사(`accounting_unknown`): `provider_not_allowed`(승인 목록 밖 제공자) · `model_mismatch` · `usage_invalid`(사용량·비용 없음·범위 밖) · `cost_over_reservation`. 도구 호출 계약(`response_invalid`): `json_invalid` · `choices_invalid`(선택지 수≠1) · `response_error`·`choice_error`(error 칸) · `finish_reason_invalid`(stop·tool_calls 아님) · `tool_id_invalid` · `tool_type_invalid` · `tool_args_invalid` · `finish_tool_mismatch`(finish_reason과 도구 호출 유무 불일치). `tool_unknown`(요청에 없는 도구 이름)은 2026-12-04 전 기록에만 있다(그 뒤로는 버리지 않고 하네스가 오류 결과로 돌려준다, 아래 `model_tool_error_returned`).
- `finish_reason`: 제공자 응답의 finish_reason을 `stop`·`tool_calls`·`length`·`content_filter`·`error`로, 없거나 null이면 `none`, 그 밖이면 `other`로 줄인 값(200 응답을 읽은 `model_request_finished`).
- `response_shape`: 버린 모델 응답의 모양(`model_response_rejected`, transport가 `response_invalid`로 버린 `model_request_finished`). transport 쪽은 `args_field`가 없고(스키마 검사는 agent provider 몫), `args_error`는 `not_json`·`not_object`만이다. `text`·`thinking`은 공백 아닌 글·추론이 있는지, `tool_calls`는 도구 호출 수, `tools`는 호출마다(16개까지) `name`(요청에 등록된 도구 이름, 아니면 `unregistered` — 모델이 고른 이름은 남기지 않음) · `id_invalid` · `args_error`(`not_json` · `not_object` · `missing_required` · `wrong_type`) · `args_field`(오류가 난 칸, 스키마 `properties`로 닿는 이름일 때만, 예: `command` · `items[1].id`)다. 글·추론·인수 값은 남기지 않는다.
- `protected_kind`: 모델 입력 보내기 전 검사([계약](contracts/model-input-presend-check.md))가 막은 모델 요청(`model_request_denied` + `model_input_protected_value`)이나 시작 전에 거부한 보호 값(`stage_finished` + `protected_value_too_short` · `protected_value_invalid`)의 종류다(`llm_api_key` · `rule_credential` · `e3_marker` · `admin_api_token` · `e2_ca_private_key` · `e2_journal_key` · `e2_authority_token` · `admin_password`). 값 · 값 일부 · 해시는 남기지 않는다.
- `count_known`이 있는 집계는 0과 조회 불가를 구분한다. 조회 불가를 0으로 확정하지 않는다.
- `account_auth_checked`의 `account_label`은 설정에서 검증된 32자 이하 시험 계정 라벨이다. 다른 이벤트에는 이 칸을 허용하지 않는다. 같은 이벤트의 `login_method_from`은 검증 전용 계정이 같은 대상 다른 계정의 검증된 로그인 방법을 빌려 다시 로그인했을 때 그 방법의 계정 라벨이다(같은 라벨 규칙, 그 계정 자신과 다름, 자기 방법이면 칸 없음, [계약](contracts/model-login-attempts.md) §6-2). 설정에 따라 계정 라벨이 실제 사용자명과 같을 수 있으므로 보호 로그를 공유할 때는 라벨도 가린다. 자격 파일의 사용자명·비밀번호·토큰·쿠키와 대상 응답 본문은 기록하지 않는다. 재로그인 간격·횟수 제한이나 호출 시작 실패로 보내지 못했을 때는 `not_sent`·`auth_not_sent`를 남긴다.

task로 여러 준비/실행/조회 파일을 묶고, run/call/attempt 해시와 intent ID로 상세 흐름을 찾는다.
동일 task의 준비 단계는 run을 아직 모를 수 있다. 서버가 신뢰된 실행을 결속하기 전까지 run을 생성하지 않는다.
서로 다른 프로세스의 sequence는 서로 비교하지 않는다. task와 UTC 시각, 실제 참조를 함께 쓴다.

## 이벤트와 읽는 순서

1. `stage_started/stage_finished`: 설정, 보호 파일, 모델 프로필, DB 연결/권한, task 생성/결속, 호스트/정책, 출력/마감.
2. `planner_started/planner_finished`, `planner_session_finished`: 실제 계획과 생성 intent 수, 모델·턴·시간 한도, 실행 계획 부재. 진단 Planner 라운드는 Plan 상한(턴·시간)에 닿은 뒤 마무리 시간 60초(`E2HTTPPlannerWrapUpWindow`)가 지나면 진행 중인 모델 호출·재시도·도구까지 끊는다. 이때 `planner_session_finished`는 `timeout`·`planner_round_wrapup_deadline`이고, 계획 실패가 아니라 `planner_finished`는 `succeeded`다(사용자 2026-12-03, 12/3 VAmPI 회차 Plan 상한 170초 라운드가 1116초). 라운드만 끝나는 마무리 턴의 도구 목록에는 `prove_goal`이 없다(작업 기한으로 끝나는 마무리는 그대로). 끊길 시각까지 남은 시간이 그 라운드에서 가장 오래 걸린 모델 호출보다 짧으면 새 호출을 보내지 않고 라운드를 닫는다. 이때 `planner_session_finished`는 `timeout`·`planner_round_no_time`이고 `planner_finished`는 `succeeded`다(사용자 2026-12-15, 4차 Juice Shop 회차에서 끊긴 호출 2개가 남은 38초·157초에 시작).
3. `model_call_started/finished`: llmrec의 실제 호출·역할·보고된 토큰. 수집기를 소비하지 않으면 호출 이벤트도 만들지 않는다.
4. `model_request_started/finished/denied`: OpenRouter 실제 요청, 예약 입력/출력 토큰·비용, 보고 비용·불확실성, 사전 정책 차단.
5. `worker_started/finished`, `worker_session_finished`, `tool_selected`, `tool_schema_checked`, `tool_started/finished`, `tool_result_observed`: 등록 도구·schema·실행 결과. 미등록 도구 이름은 기록하지 않는다.
6. `request_approval_pending/resolved/decided`: 실제 영속 승인 상태. `allowed`는 승인 결정이며 송신 완료가 아니다.
7. `http_dispatch_authorized`, `http_forward_attempted`, `http_response_received`, `http_finished`, `audit_event_recorded/failed`: E②의 허가·시도·응답·불명·감사 결과. 취약점 확인이 아니다.
8. `candidate_submitted/validated/saved/duplicate`: 후보 증거 참조 검증과 DB 결과. 일반 후보는 `manual_review_required`다.
9. `result_save_started/finished`, `run_summary`, `run_finished`, `diagnosis_finished`: 실행·감사·저장 마감과 실제 종료 단계.
   E② 실행 닫기(감사 마감)는 회차마다 `stage_started`/`stage_finished` `audit_close` 한 번이다. 정상 마감은 회차 안에서 `run_finished` 전에 남는다. 제품 화면 중지·대상 승인 만료·실패로 끝난 회차는 실행 문맥이 끊겨 회차가 E②를 닫지 못하므로 게이트웨이 마감이 닫으며 `run_finished` 뒤·`run_summary` 전에 남긴다(D2). 작업대 중지는 회차 안에서 닫으며 `shutdown` 단계로 남고 `audit_close`를 따로 남기지 않는다.
10. `service_request_finished`, `report_queried`: 보고서 서비스의 HTTP 응답 범주와 실제 저장 결과 조회. URL이나 본문을 기록하지 않는다.
11. `account_auth_checked`: 최초 인증 준비 또는 재로그인에서 계정별 세션 확보 결과. `reason_code`는 자격 파일 읽기 실패, 로그인 거절, 응답에서 안전한 세션을 얻지 못함, 세션 가림 등록 실패·용량 초과, 결과 불명 등을 고정 코드로 구분한다. `auth_session_unavailable`은 토큰 위치 오류와 E②의 세션 안전성 거절을 함께 포함하므로 이 코드만으로 더 좁은 원인을 확정하지 않는다. 이 이벤트의 성공도 대상의 신원 경로 검증이나 이후 세션 유효성을 증명하지 않는다.
12. `login_attempt_refused`: 모델 직접 로그인 회차에서 E②가 보내기 전에 막은 모델 로그인. `reason_code` `login_attempts_exhausted`는 같은 아이디의 연속 실패 상한(회차당)이다. E② 영수증 사유는 운영자 제외 경로처럼 `policy_denied`이고, 시도별 칸은 회차 상태 디렉터리의 `login-attempts.jsonl`(계약 `docs/contracts/model-login-attempts.md`)에 있다. `login_attempt_record_failed`는 그 기록을 쓰지 못한 것이며 송신을 멈추지 않는다.
13. `goal_closed`: 모델 직접 로그인 회차에서 등록 계정이 잠겨 이룰 수 없게 된 인가 목표를 프로그램이 미결(`abandoned`)로 닫은 것. `status` `blocked`, `reason_code` `test_accounts_unavailable`, `goal_class`, `count`(인증 가능한 시험 계정 수). 판단 불가이지 취약점 없음이 아니다(계약 `docs/contracts/model-login-attempts.md` §5-1). 진단 Planner가 열린·도는 의도 없이 '멈춤' 머리말 라운드를 연달아 2번 의도 0개로 끝냈을 때 남은 목표를 닫는 것도 같은 사건이다: `reason_code` `planner_no_direction`, `count` 2(`server/planner_stall.go`, 2026-12-09 NodeGoat 24분 공회전).

`run_summary`는 일반 HTTP의 기존 승인/실행 상태와 OpenRouterUsage를 재사용한다.
실제 송신 수, 허용/거절/차단 수, 후보 수와 감사·drain·결과 저장 확인을 구분한다.
`registered_get`은 별도 기존 E③ 결과 확인·마감 단계를 사용하며 일반 HTTP 집계를 합성하지 않는다.
`diagnosis_finished`의 원인 단계는 cleanup 성공 때문에 지워지지 않는다. 원래 실행 실패와 별도의 마감 실패 행을 함께 확인한다.

## 대표적인 실패 분류

| 코드 | 의미 및 다음 확인 |
|---|---|
| `database_unavailable`, `database_role_invalid` | 연결 또는 최소 역할 검사. DSN은 별도 보호 설정에서 확인 |
| `model_profile_invalid` | 승인 프로필/manifest 결속 실패 |
| `http_unauthorized`, `http_rate_limited`, `http_server_error`, `http_client_error` | 모델 endpoint HTTP 상태 범주. 외부 오류 본문은 없음(`http_rate_limited`만 위 `retry_after_ms`·`provider_name`·`provider_error`) |
| `timeout`, `transport_failure`, `response_invalid` | 시한, DNS/TLS/연결 등 전송 실패, 응답 형식 실패. 세부 raw 오류는 없음. HTTP 200 응답을 transport가 버린 `response_invalid`(도구 호출 계약)·`accounting_unknown`(회계 검사)에는 `response_check`(검사 이름, 아래), `finish_reason`(고정 어휘), `provider_name`(응답 본문 `provider`, 위와 같은 다듬기)이 같이 남고, `response_invalid`는 `response_shape`도 남는다(사용자 2026-12-03, 12/3 밤 NodeGoat 2건이 어느 조건인지 기록이 없었음). 모델 호출 시간 상한(`timeout_seconds`)에 끊긴 요청도 `timeout`이다(2026-11-27 전에는 `transport_failure`로 남기도 했다). 응답 머리를 받은 뒤 본문을 기다리다 끊겼으면 `http_status`가 같이 남고, 받은 본문이 없어 `provider_name`·`provider_error`는 없다 |
| `model_timeout` | 모델 호출이 다시 보내기를 다 쓰고 마지막 시도가 모델 호출 시간 상한(`timeout_seconds`)에 끊겨 끝났다(호출자가 문맥을 먼저 끝낸 취소는 아님). `worker_session_finished`·`planner_session_finished`(status `timeout`), Worker `worker_finished`(Worker는 실패 그대로), 탐색 세션 마감 사유(`exploration_reason`, 탐색은 PARTIAL)에 남는다. 그 밖의 모델 호출 실패(응답 거부·요청 한도·5xx 등)는 지금처럼 `model_error`다(사용자 2026-12-03: 12/3 crAPI 탐색이 120초 시간 초과 4번으로 끝났는데 끝 사유가 `model_error` 하나였다). 호출 하나하나의 시한은 지금처럼 `model_request_finished` `timeout`이다 |
| `response_empty`, `tool_id_invalid`, `tool_unknown`, `tool_args_invalid`, `tool_schema_invalid` | OpenRouter가 응답(200)을 줬지만 agent provider가 버림(`openrouter` `model_response_rejected`, `model_call`, `failed`). transport의 `model_request_finished`는 `succeeded`로 남고, 이 사건이 버린 이유를 남긴다. 사유는 첫 문제 하나다: 글도 도구 호출도 없음(추론만 온 응답 포함) `response_empty` · 도구 호출 ID 빠짐·겹침 `tool_id_invalid` · 인수가 JSON 객체가 아님 `tool_args_invalid` · 하네스가 못 잡는 스키마 불일치(Go `[]string` required의 필수 칸 빠짐) `tool_schema_invalid`. `tool_unknown`(요청에 등록 안 된 도구)과 하네스가 잡는 스키마 불일치로 버린 기록은 2026-12-04 전 것이다. `output_tokens`와 `response_shape`(아래)가 같이 남는다. 응답 글·추론·인수 값은 남기지 않는다(12/3 최종 체인 crAPI·NodeGoat 탐색: 200 응답 셋을 버리고 같은 요청을 다시 보냈는데 이유가 남지 않음) |
| `tool_unknown`, `tool_hidden`, `tool_schema_invalid` (`model_tool_error_returned`) | 받은 응답의 도구 호출을 실행하지 않고 오류 결과로 돌려줌(`agent` `model_tool_error_returned`, `failed`, 응답은 버리지 않고 루프가 계속 돈다, 2026-12-04). 이번 요청 목록에 없는 이름 `tool_unknown`(하네스 `Error: unknown tool`) · 마무리 턴에 숨긴 도구·그 별칭 `tool_hidden`("이번 턴에는 쓸 수 없는 도구") · 하네스 스키마 검사에 걸린 인수 `tool_schema_invalid`(`Error: invalid tool input`). `stage`는 세션 단계(`exploration` · `worker` · `planning` · `goal_creation`, 그 밖의 세션은 비움), `role`은 모델 역할이다. 모델이 고른 이름·인수 값은 남기지 않는다(다음 요청 기록에 남는다). 연속 횟수로 끊는 규칙은 없고 턴·시간·비용 상한이 막는다 |
| `token_limit`, `cost_limit`, `request_limit`, `model_transient_limit`, `expired`, `approval_consumed` | 기존 모델 예산/승인 정책의 사전 차단. 추가 요청이나 자동 재시도 없음. 회차의 승인 모델 예산이 예약을 거절하면 `server` `model_request_denied`(`model_call`, `denied`)에 모자란 칸 하나(`request_limit` 요청 수 · `token_limit` 입력 · `output_limit` 출력 · `cost_limit` 비용, 여럿이면 이 순서로 앞의 것)와 그 호출의 예약 칸을 남긴다. 외부 승인이 연속 일시 오류 상한으로 잠겨 거절하면 사유는 `model_transient_limit`이다(2026-12-12 D 회차 뒤, 그 전에는 사건 없이 거절했다). 잠김 자체는 그 전 호출들의 transport `model_request_finished`(실패 사유) 연속으로 보인다. 보내기 전이라 `model_request_started`는 없다. `token_limit`의 입력은 **캐시 읽기를 뺀 입력**이다(2026-12-04, 아래 '입력 토큰 칸'). 진행 중 호출의 예약은 캐시 몫을 미리 모르니 요청 전체 크기다 |
| `e2_http_model_budget_limited` | 승인 모델 예산이 다음 모델 호출을 받지 못해 Worker 세션이 끝남(`worker_finished`, 화면 결과 줄도 같은 사유). 결과 불명·마감 미완료·실행 막힘·취소·실행기 실패가 있으면 그 사유가 먼저다. 회차는 실패가 아니라 `budget_limited` 마감이다 |
| `target_unresponsive` 마감 | 대상이 연달아 응답하지 않아 E②가 새 송신을 멈춘 회차(실행 결과 계약 §3.7). 감독자 `stage_started`(`drain`, `target_unresponsive`), 유예 끝 취소면 `target_unresponsive_drain_timeout`, `run_summary`(`succeeded`) `reason_code`도 `target_unresponsive`다. 멈춘 뒤 거부한 요청은 E② 사유 `target_unresponsive`다 |
| `budget_limited` 마감의 원인 | 감독자 `run_summary`(`succeeded`)의 `reason_code`에 먼저 닿은 상한 하나: 실행 상한(`planning_request_budget` E② 요청 예산 · `planning_round_limit` · `planning_tool_limit` · `planning_time_budget` · `time_budget_reached` 시간 상한)이나 승인 모델 예산(`request_limit` · `token_limit` · `output_limit` · `cost_limit` · 외부 승인 잠김 `model_transient_limit`). 각 상한의 당시 사건(`stage_finished` blocked, `stage_started` drain, `model_request_denied`)도 따로 남는다. 외부 승인 잠김은 감독자가 처음 본 때 `stage_started`(`drain`, `model_transient_limit`)를 한 번 남긴다(실행 결과 계약 2-3b) |
| `no_intents`, `planner_failed`, `max_turns` | 계획 부재 또는 Planner 종료. 생성 intent 수와 모델 이벤트 대조 |
| `unregistered_tool`, `schema_invalid` | 미등록 도구 또는 모델 입력 schema 불일치. SDK가 붙이는 Planner `TodoWrite`는 등록 도구로 보고, SDK가 직접 실행하므로 `tool_selected`·`tool_schema_checked`만 남고 `tool_started`·`tool_finished`는 없음 |
| `scope_denied`, `policy_denied`, `approval_denied`, `approval_expired` | E② 정책/사용자 결정/유효기간. 실제 송신과 구분 |
| `result_unknown`, `e2_http_execution_result_unknown` | 송신 결과를 확인 못함. 성공/미전송으로 추정하지 않음 |
| `candidate_store_failed`, `result_storage_failed` | 후보 DB 저장 또는 최종 결과 저장 실패 |
| `report_service_failed` | 저장 보고서 조회 서비스를 열지 못함. URL 실행기는 결과를 저장한 회차를 마감하면서 보고서 조회를 미리 여는데, 거기서 실패하면 `cli` `stage_finished`(`report_service`)로 남긴다. 회차 상태는 바꾸지 않고, 보고서 경로는 다음 조회 때 다시 연다(B2, [실행 결과 상태 값 계약](contracts/run-outcome-states.md) §3.1) |
| `audit_failed`, `drain_failed` | 감사·실행 마감 실패. 로깅 장애와 다름 |
| `closure_*`, `engine_task_failed` | 일반 HTTP 마감 판정에서 막은 검사(예: `closure_tool_outcome_invalid` 호출 분류, `closure_policy_limited_unmatched` 정책 제한 근거 없음, `closure_call_mismatch` 신뢰 결과와 E② 기록 불일치), 엔진이 작업을 실패로 표시함. 감독자 `stage_finished`·`run_finished`·`run_summary`에 `execution_failed` 대신 남음. 엔진이 계획 준비 실패로 작업을 실패로 표시했으면 `engine_task_failed` 대신 그 분기 사유(`planning_exploration_failed` 등)가 남는다(B1). 실패 실행의 `run_finished` 사유는 진단 상태·진단 준비 Job의 `reason_code`로도 간다([실행 결과 상태 값 계약](contracts/run-outcome-states.md) §3.1) |
| `user_cancelled`, `cancelled` | 사용자/문맥 취소. 일부 요청이 이미 나갔는지는 E② 감사 확인 |
| `target_ended` | 대상 승인이 철회·만료되어 회차를 멈춤(운영자 중지 아님, 초안 사유와 같음, D2). 감독자 `stage_finished`·`run_finished`(`cancelled`) |
| `model_input_protected_value` | 보낼 모델 요청에 보호 값(우리 제어 비밀 · 규칙 자격 · E③ 표식)이 있어 그 요청을 보내지 않음. 회차는 `cancelled` + 같은 사유로 멈추고 종류는 `protected_kind`에만 |
| `protected_value_too_short`, `protected_value_invalid` | 꼭 지킬 보호 값이 8바이트보다 짧거나 찾을 모양으로 바꾸지 못해 회차를 시작하지 않음. 종류는 `protected_kind` |

대상이 HTTP 4xx/5xx를 반환한 것은 응답을 받은 사실이며 모델 HTTP 오류나 정책 거절과 다르다.
모델 비용 누락/응답 형식 문제는 `cost_uncertain` 등 기존 회계의 불확실성에 맞춰 기록한다.
현재 transport 실패는 DNS/TLS/connect를 한 범주로 묶는다. 원문 에러 문자열을 복사해 과도하게 세분화하지 않는다.

## 로깅 장애와 종료 코드

- 파일 생성/필수 초기 행 실패: stderr `diagnostic_logging_unavailable`, 종료 1. DB·모델·대상 실행 전에 중지한다.
- 실행 중 쓰기/Sync/권한·경로 변조/한도 실패: sticky 오류와 즉시 한 번의 안전한 stderr 경고. 기존 E② 감사·실행 마감은 그대로 수행하되 CLI 성공 stdout을 출력하지 않는다.
- stderr `diagnostic_logging_incomplete:log_storage_failed|log_limit|log_invalid_event|log_closed`, 종료 1.
- 관측용 집계 조회 실패 등: 원래 실행 결과를 변경하지 않고 `incomplete`/`observation_complete=false`를 남기며 CLI `diagnostic_observation_incomplete`, 종료 1.
- 위 종료 코드는 CLI 명령 기준이다. URL 진단 실행(웹에서 시작한 실행)은 로깅 장애·관측 불완전이 실행 상태를 바꾸지 않는다. 완료 실행에 경고 칸 `diagnostic_log_incomplete`만 붙고(마감 사유 `reason_code`와 따로), 로그 장애 사유와 누락 건수는 서버 로그 한 줄(`[first-diagnosis] 진단 로그 기록 실패: 사유=… 누락=N건`)로 남는다(P3 결정안 C10).

`prepare-task`의 task 생성과 `prepare-intents`의 모델 호출·intent 저장은 로그 최종 확인 전에 끝날 수 있다.
따라서 로깅 장애나 관측 불완전으로 종료 1이 되고 성공 stdout의 `task_id`·`intent_ids`가 없어도,
이미 생성된 DB 행이나 발생한 모델 비용이 취소된 것은 아니다. 이는 성공 출력을 보류하는 현재 계약이다.
**같은 준비 명령을 자동 재실행하지 않는다.** 먼저 남은 보호 로그의 비민감 ID를 확인하고,
로그에 ID가 없으면 운영자의 허가된 읽기 전용 DB 조회로 해당 준비 시점의 `tasks` ID·exploration 연결과
그 exploration의 intent ID·상태를 확인한다. `prepare-intents`는 기존 `--task-id`로 조회 범위를 좁힌다.
작업·intent의 존재를 확인해 중복 생성·추가 모델 비용을 피하고, 행이나 회차를 특정할 수 없으면 결과 불명으로 남긴다.
전체 payload·계정·키·prompt를 복구 근거에 복사하지 않으며, 확인한 ID도 새 실행 허가나 단회 승인 재사용 근거로 쓰지 않는다.

로깅 오류를 E② 감사 실패로 바꾸지 않으며 로그가 송신 허가를 만들지도 않는다.
이미 승인된 요청이 로그 오류 때문에 감사 정본에서 취소/미전송으로 바뀌지 않는다.
저장된 기존 실행 결과는 실행/감사의 결과이며 관측 파일의 완전성을 증명하지 않는다.
마지막 행이 있어도 후속 Sync/Close 실패가 가능하므로 CLI 종료 코드/stderr와 함께 확인한다.
갑작스러운 SIGKILL/전원 손실은 terminal 행이 없을 수 있다. terminal 부재를 완료로 해석하지 않는다.
쓰기 일부 실패는 이전 유효 줄까지 복구를 시도하지만, 저장 장치 자체 장애까지 완전 복구를 보증하지 않는다.

## 운영자 확인 예시

승인된 로컬 실행 UID로만 읽는다. 로그 경로를 stdout JSON/API/UI 또는 공유 문서에 자동 노출하지 않는다.
다음 명령에서 경로와 task 숫자는 운영자가 실제 보호 설정/prepare-task 응답에서 선택한다.

```sh
find /approved/private/data/diagnostic-logs -type f -name '*.jsonl' -print
jq -c 'select(.task_id == 42) | {timestamp,sequence,event,stage,status,reason_code,intent_id,call_ref}' /approved/private/data/diagnostic-logs/preparation/run-*.jsonl
jq -c 'select(.status == "failed" or .status == "timeout" or .status == "incomplete" or .status == "unknown")' /approved/private/data/diagnostic-logs/task-42/*.jsonl
```

로그 자체를 외부로 보내거나 공개 디렉터리로 복사하지 않는다. 사용자 지정 path가 안전한지는 운영자가 확인한다.
개발 검증은 요청·응답·키·비밀번호·DSN·명령·모델 prompt/response sentinel이 파일에 없는지 자동 검사한다.
허용 enum/수치/해시 참조만 직렬화하며 DLP 문자열 치환을 안전성의 근거로 삼지 않는다.

## 용량·보존

파일별 상한은 16 MiB 및 20,000행이다. 먼저 도달한 상한에서 실패 상태가 고정된다.
새 프로세스는 새 파일이므로 총 디스크 사용량에는 별도 운영 관리가 필요하다. 자동 삭제·압축·업로드는 없다.
운영 기본 권고는 종료와 분석이 확인된 진단 로그만 7일 보관한 뒤 로컬 운영자가 정리하는 것이다.
조사·사고 보존이 필요하면 기관 정책을 우선한다. 실행 중 파일을 삭제/교체하거나 다른 UID에 읽기 권한을 주지 않는다.
정리 대상은 이 `diagnostic-logs` 아래의 종료된 개발자용 JSONL에 한정한다.
E② 감사 저널, 체크포인트, 증거, 결과 DB, 원래 보호 설정은 용량 정리 대상으로 삭제하지 않는다.


### Planner 준비의 고정 실패 사유 (VAmPI 후속 E)

`PreparePlanning`은 기존 반환 오류·예산/호출 횟수·goal_met 마감 의미를 유지하고 실패한 검사 분기만 `component: planner`, `event: stage_finished`, `stage: planning`으로 남긴다. task ID는 호출자 객체에서 가져오지 않고 로거의 기존 회차 결속을 사용한다. 원문 오류·URL·query·본문·자격 값은 넣지 않는다. 로거 부재/실패는 새 중지 조건이 아니다(C10).

| reason_code | 검사 |
|---|---|
| `planning_task_unavailable` | task/실행 등록·문맥 결속 조회 실패 |
| `planning_context_closed` | 입력 context 없음·취소·기한 종료 |
| `planning_authority_rejected` | 실행 권한 확인 거부 |
| `planning_exploration_failed` | 탐색 준비 실패(원래 typed 오류 반환) |
| `planning_workflow_blocked` | workflow BeforePlanning 차단(원래 typed 오류 반환) |
| `planning_time_budget` | 탐색 단계나 workflow BeforePlanning 대기(범위 선택·흐름 일시정지) 중 시간 상한 마감 유예가 끝나 감독자가 멈춤(`AbortTimeBudgetDrain`). 실패가 아니라 실행 상한으로 반환(`ErrE2HTTPBudgetLimited`, `budget_limited` 마감) |
| `planning_task_closed` | 닫힌 task |
| `planning_task_blocked` | 차단된 task |
| `planning_task_cancelled` | task context 종료 |
| `planning_round_limit` | Planner 라운드 상한 |
| `planning_tool_limit` | 도구 호출 상한 |
| `planning_lease_invalid` | 이미 연 실행(lease)의 결속·조회 재검증 실패 |
| `planning_e2_acquire_failed` | 앞 의도가 E② 실행을 열지 못함(실행 획득 오류 또는 받은 실행의 결속 검사 실패). 탐색 단계가 있어도 탐색 실패로 감싸지 않는다(2026-12-01). 서버 로그에 `[E2] task N E② 실행을 열지 못함(acquire_error\|lease_invalid)` |
| `planning_request_budget` | 검증된 lease의 승인 요청 예산 소진 |

context 취소/기한 종료의 status는 cancelled/timeout이고, 권한 거부는 failed다. 라운드·도구·요청 예산은 blocked로 관측해도 반환은 기존 `ErrE2HTTPBudgetLimited`다. 검증된 복구나 재시작을 새로 허용하지 않는다. 실제 24b 마감 실패 원인의 확정이나 목표 달성 수정의 성능 근거로 계산하지 않는다.

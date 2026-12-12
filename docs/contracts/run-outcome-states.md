# 실행 결과 상태 값 (C08) — 계약안

상태: **계약안(2026-11-12, 최민준 작성·이동찬·이경준 리뷰).** 리뷰로 확정되기 전에는 구현하지 않는다. 일정은 적지 않는다.

[P3 결정안](../run-outcome-model-decision.md) C08은 "intent 하나·상한 도달이 실행 실패"를 고치기로 했고, 구현 순서 4에서 "상태 값을 먼저 계약으로 올리고 구현한다"고 정했다. 이 문서가 그 계약이다. 서버(진단 실행 → 진단 준비 Job)와 화면(이경준)이 만나는 값만 정한다. 화면 문구는 이경준이 #411 리뷰에서 낸 원칙을 옮겨 적고, 정본은 화면 쪽이다.

원칙(절대 규칙 5): 미실행·판단불가를 "발견 없음"으로 기록하지 않는다. 실행이 끝났다는 것은 취약점이 없다는 뜻이 아니다.

## 1. 지금

- 진단 실행 결과(`diagnosis.Snapshot.state`, 진단 준비 Job의 `state`)는 `completed`·`cancelled`·`failed`·`unknown`이다.
- 일반 HTTP 마감 검사(`server/first_diagnosis_supervisor.go` `generalCompletion`)는 intent가 하나라도 `done`이나 정책 제한(`blocked` + `e2_http_policy_limited`·`e2_http_unsupported`)이 아니면 실행을 `failed`로 끝낸다. 턴·시간 상한(`exhausted`), Bash 미호출·일시 실패(`blocked` + 그 밖의 사유), Planner의 `kill_work`(`stopped`)가 모두 여기에 걸린다.
- Planner 라운드 상한·도구 호출 상한에 닿으면 Planner 준비가 실패하고 task가 `failed`가 된다(`server/engine.go` `PreparePlanning` 오류 처리).
- 완료 실행에 붙는 사유 칸(`reason_code`)은 진단 로그 경고(`diagnostic_logging_incomplete`, #418)에도 쓴다.

## 2. intent 결과 (5값)

intent 결과는 **그래프의 지금 상태에서 계산하는 투영**이다. DB 상태 값은 새로 만들지 않는다.

| intent 결과 | 그래프 상태 (`state`, `blocked_reason`) | 뜻 |
|---|---|---|
| `done` | `done` | Worker가 정상 마무리했다. 발견 여부와 무관하다. |
| `policy_limited` | `blocked` + `e2_http_policy_limited`·`e2_http_unsupported` | E②가 거부했거나 지원하지 않는 요청이라 확인하지 못했다. |
| `incomplete` | `exhausted`, `stopped`, `blocked` + 위·아래에 없는 사유(사유 없음 포함), 실행 마감 때 남은 `open` | 턴·시간 상한, Bash 미호출, 일시 실패, 모델 할당량, Planner가 그 방향을 멈춤, 예산 상한으로 시작하지 못함. |
| `unknown` | `blocked` + `e2_http_result_unknown` | 결과 불명 송신이 있다. |
| `stopped` | `paused` (실행 마감 때) | 운영자 중지·대상 철회로 끊겼다. |
| `goal_met` | `stopped` + `goal_met`, 목표 달성 마감 때 남은 `open` | 목표를 달성해 작업이 끝나(원본과 같은 끝 규칙) 진행 중이던 작업이 취소됐거나 시작하지 않았다. 남은 작업이 아니다(2026-11-24 사용자 결정, #875 발견 6). 목표 달성은 계획자(모델) 판단이지 프로그램이 검증한 사실이 아니라서, 화면·보고서는 "목표 달성(계획자 판단)으로 중단 n"으로 보이고 중지된 실행의 "끝난"에도 넣지 않는다. |

- `deleted`는 세지 않는다. `running`이 남아 있으면 마감 전이다(지금처럼 기다린다).
- 그래프 `stopped`(Planner `kill_work`·task 마감 뒤 취소)는 운영자 중지가 아니라서 `incomplete`로 센다. 단 목표 달성(작업 `done`)으로 끝나 취소된 intent는 엔진이 사유 `goal_met`을 붙이고 `goal_met`으로 센다. 실행 상한(`budget_limited`) 마감에서 남은 `open`은 지금처럼 `incomplete`다. 운영자 중지는 지금 코드에서 `paused`로 남는다(`server/engine.go` cancel 처리).
- intent `stopped`는 보통 실행 `state`가 `cancelled`일 때 나온다. 그래서 `intent_outcomes`는 `cancelled`에도 싣는다(3.2). `completed`에 `paused`가 남는 경로는 지금 코드에 없지만(완료 판정은 열린·진행 중 intent가 있으면 기다린다), C26에서 Planner `goal_met`이 복원되면 생길 수 있어 `completed`의 대조식에도 `stopped`를 넣어 둔다.
- `unknown` intent의 쓰기 요청은 다시 보내지 않고, 그 intent에 기대는 후속 intent만 보류한다(개발 계획, C01). 지금 구현 범위는 6절 3을 본다(다른 intent 재전송 차단·후속 보류는 열린 항목 3).

## 3. 실행 결과

### 3.1 `state` — 지금 값 그대로

| `state` | 언제 |
|---|---|
| `completed` | 감사가 닫히고 실행 마감·결과 저장이 확인됐다. |
| `cancelled` | 운영자 중지·대상 철회. |
| `failed` | 감사 저장 실패, E② 집행 장애, 격리 실패, 권한 철회·만료·결속 실패, 저장소 읽기 실패, 워크플로 실패. |
| `unknown` | 실행 마감·결과 저장·모델 사용량을 확인하지 못했다(지금과 같음). |

`reason_code`(진단 실행 상태와 진단 준비 Job, 2026-11-26 B1: NodeGoat 화면 회차에서 실패 초안의 사유가 비어 화면에 '실패'만 보였다): 실행이 이미 분류한 고정 사유를 끝 상태까지 싣는다. 원문 오류는 싣지 않는다. 형식은 `^[a-z][a-z0-9_]{0,63}$`이고 화면은 모르는 코드를 코드 그대로 보인다.

| `state` | `reason_code` | 뜻 |
|---|---|---|
| `failed` | 진단 로그 `run_finished`와 같은 값 | 계획 준비 실패로 엔진이 작업을 실패로 표시했으면 그 분기 사유(`planning_exploration_failed` 탐색 단계 실패, `planning_workflow_blocked` 진단 흐름 막힘, `planning_e2_acquire_failed` 앞 의도가 E② 실행을 열지 못함(Host 막힘 등), `planning_authority_rejected`·`planning_lease_invalid`·`planning_task_*`·`planning_context_closed`), 그 밖의 엔진 실패는 `engine_task_failed`, 감독자 마감 검사는 `closure_*`, 실행 시한은 `timeout`, 단계 일반 사유(`task_binding_failed`·`e2_policy_failed`·`drain_failed`·`audit_failed`·`execution_failed` 등). 진단 로그 사유 표(`docs/first-diagnosis-diagnostic-logs.md`)와 같은 어휘다 |
| `unknown` | `execution_closure_unconfirmed`, `execution_result_unconfirmed`, `status_read_failed`, `model_usage_unknown` | 마감(감사·결과 저장) 미확인, 마감은 확인했지만 실행 결과가 없거나 계약에 맞지 않음, 상태 조회 포기, 모델 사용량 미확인 |
| `cancelled` | `stop_requested`, `target_ended`, `account_binding_changed`, `authority_recheck_failed`, `progress_save_failed`, `model_input_protected_value`, `run_time_limit_reached`, 없음 | 운영자 중지 요청(진단 준비 서비스가 중지 요청 때 붙이고 끝 상태에 남김), 대상 승인 철회·만료, 결속 계정 변경(3.4), 실행 중 설치·위임 재확인 실패(승인 기간 밖·보호 파일 변경·대상 기록 확인 실패, 0.25초마다 확인), 실행 중 진행 상태(실행 시작·계정별 인증 상태) 저장 실패, 보낼 모델 요청에 보호 값이 있어 보내기 전 검사가 그 요청을 막고 회차를 멈춤([계약](model-input-presend-check.md), 준비 계획 중에 걸려도 이 사유), 회차 실행 시간 한도(실행 문맥 기한)에 닿아 끊김. 원인을 모르는 중지는 사유가 없다 |
| `completed` | 없음(옛 기록은 `diagnostic_logging_incomplete`일 수 있음) | 완료의 내용은 `outcome`·`closing_reason`이 말한다. 시간 상한 마감은 `closing_reason: budget_limited`다(3.5) |

탐색 실패(`failed` + `planning_exploration_failed`)·시간 상한(`completed` + `budget_limited`)·운영자 중지(`cancelled` + `stop_requested`)는 이 세 칸으로 구분된다. 화면 문구는 이경준 몫이다.

진단 로그와의 관계: `failed`의 사유는 감독자 `run_finished`와 같은 값이다. `cancelled`의 사유는 진단 로그와 어휘가 다르다. 감독자는 실행 문맥이 취소된 것만 알아 대부분 원인과 관계없이 `user_cancelled`(기존 어휘)로 남기고, 원인 이름(`stop_requested`·`authority_recheck_failed` 등)은 진단 준비 서비스와 URL 실행기가 알아 상태 칸에만 싣는다(2026-11-27 러너 합성에서 확인). 예외 둘은 실행 문맥·감독자 문맥의 취소 원인을 읽어 상태 칸과 같은 사유를 진단 로그에도 남긴다: 보내기 전 검사가 멈춘 회차 `model_input_protected_value`(2026-11-30), 대상 승인 철회·만료 `target_ended`(D2, 사용자 2026-12-04).

설치·위임 재확인 실패·진행 저장 실패·보내기 전 검사 중지·실행 시간 한도는 운영자 중지가 아닌데도 지금은 `cancelled`다. 사유로 운영자 중지와 구분하고, 상태 값을 바꿀지는 측정 뒤에 정한다(2026-11-26 사용자 결정).

실행 시간 한도(`run_time_limit_reached`)는 시간 상한 마감(3.5, `completed` + `budget_limited`, #830·#964)과 다른 경로다. 감독자는 실행 끝 시각에서 확정 단계 몫·진행 중 작업 유예·결과 저장 여유를 뺀 때 마감을 시작해 보통 `budget_limited`로 끝낸다(범위 선택 대기 중이어도 #964). 그 마감이 남긴 여유 안에 끝나지 않으면 실행 문맥 기한(설치 승인 실행 시간)이 실행을 끊고, 그때 `cancelled` + `run_time_limit_reached`(마감을 확인하지 못하면 `unknown`)다.

저장 보고서 조회 준비는 마감 확인에 들지 않는다(B2, 2026-11-30). 결과 저장과 자원 종료를 확인한 회차는 보고서 조회를 열지 못해도 `state`·`reason_code`가 그대로다(전에는 `unknown` + `execution_closure_unconfirmed`로 덮였다). 조회 가능 여부는 따로 보인다.
- 보고서 경로: 다음 조회 때 다시 열고, 계속 못 열면 503이다.
- 진단 로그: `cli` `stage_finished`, `report_service` 단계, `failed` + `report_service_failed`다.

바뀌는 것: intent 결과, Planner 라운드·도구 호출·intent 재실행 상한, 모델 예산 소진(사용량은 확인됨), E② 승인 요청 예산 소진은 더 이상 `failed`가 아니다. 감사가 닫히면 `completed`이고, 아래 칸이 내용을 말한다.

### 3.2 새 칸

| 칸 | 있는 `state` | 값 | 규칙 |
|---|---|---|---|
| `outcome` | `completed` | `complete` · `partial` · `no_intents` | 아래 대조식. |
| `closing_reason` | `completed` (없을 수 있음) | `budget_limited` · `target_unresponsive` | `budget_limited`: Planner 라운드·도구 호출·intent 재실행 상한, 승인 모델 예산(외부 승인이 연속 일시 오류 상한으로 잠겨 모델을 더 부를 수 없게 된 경우 포함, 2-3), E② 승인 요청 예산 또는 회차 실행 시간(3.5)에 닿아 새 작업 없이 마감했다. `target_unresponsive`: 대상이 응답을 멈춰 E②가 새 송신을 멈추고 마감했다(3.7). 둘 다 찾은 후보·근거는 보존하고, 취약점 없음이 아니다. |
| `intent_outcomes` | `completed` · `cancelled` | `{done, policy_limited, incomplete, unknown, stopped, goal_met}` 정수 | 위 2절 투영의 개수. 모두 0 이상. `goal_met`은 이 칸이 생기기 전 기록에는 없고 0으로 읽는다. `cancelled`에서는 "끝난 것·끊긴 것"을 보이는 데 쓴다(#429 이경준 제안). |
| `diagnostic_log_incomplete` | `completed` | 참·거짓 | 진단 로그 기록 실패·관찰 불완전(C10). `reason_code`에 넣던 경고를 여기로 옮긴다(#418 이경준 지적: 다른 사유가 있으면 경고가 덮였다). |
| `account_auth` | 인증 준비가 끝난 뒤의 `running` · `stopping`, 그리고 `completed` · `cancelled` · `failed` (시험 계정을 결속한 실행만, 2026-11-25부터 실행 중에도) | 라벨 → `authenticated` · `login_failed` · `session_not_found` · `result_unknown` · `not_sent` | 계정별 인증 상태(C14 결정 3, S08). 실행 중에는 확정 단계와 같은 기준(인증 준비 결과에 지금 회차 세션 결속을 덮은 값, 3.4)으로 바뀌고, 끝난 상태는 마지막으로 실은 값이다. 계정별 마지막 변경 시각은 `account_auth_updated_at`(라벨 → UTC 시각, 키가 같음)이다. 라벨은 계정 등록 라벨(소문자·숫자·`_`·`-`, 사용자명 원문 아님), 값은 결과뿐이고 자격·세션 값은 없다. 1…16개. 인증 준비가 없던 실행(계정 미결속, 그리고 지금은 외부 API 실행 — 사전 공지·승인 동의 칸이 생기기 전까지 결속하지 않음)에는 칸이 없다. 받는 쪽은 모드로 거부하지 않는다(동의 칸이 생기면 외부 API 실행에도 실림). 아래 3.4. |

`outcome`과 `intent_outcomes` 대조식(받는 쪽이 검사하고, 맞지 않으면 응답을 거부한다):

- `no_intents` ⇔ 여섯 개수가 모두 0.
  - 흐름 모드(`workflow_mode`)도 같다: 진단 Worker가 한 번도 없었고 마지막 계획(Plan)이 오류 없이 끝났으면 `no_intents`로 마감한다. 마지막 계획 호출이 실패했거나 계획 기록이 없으면 `failed`(진단 로그 사유 `closure_workflow_not_ready`)다(2026-11-22 사용자 결정, `firstDiagnosisWorkflowNotReady`).
- `complete` ⇔ `done + policy_limited + goal_met ≥ 1` 이고 `incomplete + unknown + stopped = 0`. `goal_met`은 남은 작업이 아니라서 `partial`을 만들지 않는다.
- `partial` ⇔ `incomplete + unknown + stopped ≥ 1`.

조합 규칙:

- `no_intents`는 실행이 끝날 때(3.6의 끝나는 길: 실행 상한·목표 달성 선언) 그때까지 intent가 0이면 판정한다. 빈 계획 한 번으로는 판정하지 않는다. 그래서 보통 `no_intents` + `budget_limited`다(시간 상한까지 계획한 작업이 없었음, 또는 첫 계획을 세우기 전에 모델 예산에 닿음). 뜻은 "상한까지 계획한 작업이 없음, 검사 안 함"이다. Planner가 작업 없이 목표 달성을 선언한 경우만 `closing_reason` 없이 `no_intents`다.

- 결정안은 `no_intents`를 마감 사유로 적었다. intent가 없으면 `complete`·`partial` 어느 쪽도 맞지 않아서 `outcome` 값으로 둔다. `closing_reason`은 `budget_limited` 하나로 시작했고, 2026-12-10에 `target_unresponsive`를 더했다(3.7).
- `budget_limited`와 `outcome`은 따로다. 상한에 닿았어도 시작한 intent가 모두 `done`이면 `complete` + `budget_limited`다(상한 때문에 더 못 했다는 뜻은 `closing_reason`이 말한다).
- 회차 실행 시간(`Budget.DurationSeconds`)도 실행 상한이다. 시간에 닿으면 `budget_limited`로 마감한다(3.5, 열린 항목 1 결정).
- 위 표의 "있는 `state`" 밖에서 새 칸이 오면 받는 쪽은 거부한다.

### 3.3 사용량 회계와 실행 결과는 다른 축이다

모델 사용량의 `unknown_usage_calls`(C05, #419)는 "사용량을 못 받아 예약량으로 계산한 호출 수"다. 운영자 중지로 끊긴 호출도 여기에 들어간다. 실행이 중지됐는지는 `state`(`cancelled`)가 말하고, intent가 끊겼는지는 `intent_outcomes.stopped`가 말한다(#411 이경준 비차단 1).

### 3.4 시험 계정 인증 결과(`account_auth`, C14)

- `authenticated`: 로그인했고 설정한 세션 위치에서 세션을 얻었다. 그 계정으로 진단할 수 있었다.
- `login_failed`: 대상이 4xx·5xx로 답했다(자격 틀림·잠금 등).
- `session_not_found`: 대상은 성공으로 답했지만 설정한 세션 위치(쿠키 이름·JSON 필드)에 값이 없거나 가릴 수 없을 만큼 짧았다. 고칠 곳(세션 위치 설정 vs 대상 세션 형식)을 화면에서 나눠야 하면 값을 둘로 나눈다(#521 이경준 메모, 지금은 한 값).
- `result_unknown`: 로그인 요청이 대상에 닿았는지 모른다(연결 뒤 끊김). 다시 보내지 않았다.
- `not_sent`: 보내지 않았다(자격 파일 대조 실패, 보호할 수 없는 비밀번호, E② 거부·예산 소진 등).
- `authenticated`가 아닌 계정은 그 실행에서 비인증으로 진행한 것이다. 그 계정 기준의 인가 결과를 "접근 차단 확인"으로 읽지 않는다(절대 규칙 5). 실행 중 결속 계정이 해제·만료·자격 교체되어 새 송신이 멈춘 것은 이 칸이 아니라 실행 `state`·`reason_code`가 말한다: `cancelled` + `reason_code: account_binding_changed`(대상 철회처럼 운영자 쪽 중지로 저장되고, 마감·결과 불명 확인이 우선하면 그 사유로 바뀐다).
- 실행 중 갱신(2026-11-25 사용자 지시, 11/24 B 계정 `session_not_found`를 끝날 때까지 몰랐던 일): 인증 준비가 끝난 직후부터 `running`·`stopping` 상태 응답에도 싣는다. 값은 확정 단계(#906)와 같은 기준이다: 인증 준비 결과에, 지금 회차에 결속된 세션이 있으면 `authenticated`, 처음에 `authenticated`였는데 지금 세션이 없으면 `session_not_found`를 덮는다(세션 다시 받기로 살아나거나 잃은 계정이 바뀐다). 이 덮기는 프로그램 인증 준비 결과가 있는 계정에만 한다. 모델 로그인 판정기 값은 [모델 로그인 계약](model-login-attempts.md) §4 표 그대로다: 탐색에서 모델이 로그인에 성공한 계정은 세션이 진단으로 넘어오지 않아도(기록 행만 인계) `authenticated`다(2026-12-01 NodeGoat 실제 회차). 확정 단계가 계정을 고를 때는 지금처럼 결속된 세션이 있어야 한다. 인증 준비 전, 지금 세션을 볼 수 없는 순간(실행 lease를 아직·이미 쓸 수 없음)에는 값을 새로 정하지 않고 앞에 실은 값을 둔다. 결과 불명(`unknown`)에는 싣지 않는다. 값이 바뀐 때만 준비 작업을 갱신하고, 준비 서비스가 그때 계정별 `account_auth_updated_at`을 찍는다(값이 같은 계정은 앞 시각 유지). 마감 갱신은 실행 중 마지막으로 실은 값을 이어, 끝나는 순간 인증 준비 결과로 되돌아가 화면 값이 뒤집히지 않는다(실행 중에 싣지 못했으면 실행 서비스 마감의 인증 준비 결과). 라벨과 고정 상태 코드만 싣고 자격·세션 값은 없다.
- 보내는 순서: 웹 파서가 이 칸을 받는 변경(이경준)이 먼저 들어가고, 그 뒤 서버가 싣는다. 웹 파서는 칸을 정확히 검사하므로 서버가 먼저 실으면 상태 화면이 응답을 거부한다. 웹 파서는 #530으로 들어갔고, 서버는 실행이 잡을 때 받은 결과를 실행 서비스 마감(`diagnosis.Closure`·`Snapshot.account_auth`)과 준비 작업(`diagnosisprep.Job.account_auth`)으로 넘긴다. 실행 중 갱신과 `account_auth_updated_at`도 같은 순서다: 웹 파서가 `running`·`stopping`의 `account_auth`와 새 칸 `account_auth_updated_at`을 받는 변경(이경준)이 먼저 또는 함께 들어가야 한다(지금 파서는 끝난 상태 밖의 `account_auth`와 모르는 칸을 거부한다). 실행을 잡지 못하고 실패해도 인증 준비가 돌았으면 싣는다. 결과 불명 상태에는 싣지 않는다.

### 3.5 시간 상한 마감 (열린 항목 1 결정, 2026-11-14)

회차 실행 시간은 승인한 예산의 한 칸이라, 닿으면 다른 실행 상한과 같이 `completed` + `budget_limited`로 마감한다. 끝난 작업의 결과를 버리지 않는다.

- 마감 시작 시각 = 회차 실행 끝 시각(승인한 실행 시간) − E③ 확정 단계 시간 몫 − 진행 중 작업 유예 − 결과 저장 여유. 확정 몫은 실행 시작 때 발급 정책에 적은 값(`limits.e3_confirmation_timeout_ms`, 확정 단계가 실제로 받는 몫과 같은 값)이고 실행 시간의 1/4을 넘지 않는다. 유예는 엔진 원래 정리 유예(90초) 상한, 결과 저장 여유는 launch 정리 시간(`shutdown_timeout_seconds`) 상한이고, 둘 다 실행 시간의 1/4을 넘지 않는다. 그래서 모델 단계가 시간 상한까지 가도 확정 단계는 예약한 몫을 다 쓰고, 마감이 승인한 실행 시간 안에서 끝난다(실행 문맥·권한 기한은 지금 그대로). 발급 정책을 읽지 못하면 확정 몫을 지킬 수 없으므로 실행을 시작하지 않는다.
- 마감 시작 시각부터 엔진의 원래 정리 순서를 켠다: 새 Planner 라운드·새 intent를 시작하지 않는다. 진행 중 작업은 유예 동안 마무리한다.
- 유예가 지나도 끝나지 않은 작업은 엔진 정리 순서의 마지막 단계처럼 멈춘다. 그 intent는 `incomplete`(엔진 `exhausted`)로 세고, 진행 중이던 E② 송신이 있었으면 그 intent만 `unknown`이다(결과 불명 송신은 다시 보내지 않는다).
- 진행 중 작업이 끝나면 감독자가 `budget_limited`로 마감한다. `outcome`은 intent 결과대로 `complete`·`partial`이다.
- 실행 시간 안에 마감을 끝내지 못하면 지금과 같다(실행 문맥 종료로 멈춤).
- 엔진 자체 기한(첫 실행 + 실행 시간)은 마감 시작 시각보다 늦게 오고, 이미 정리 중이면 다시 정리하지 않는다.
- 화면에 새 값은 없다(`budget_limited` "예산 상한에서 마감"). 시간 상한이었다는 세부는 진단 로그(`stage_started`·`drain`·`time_budget_reached`)에 남는다.
- URL 진단 경로(진단 준비 서비스)가 이 마감을 켠다. 시간 상한을 정하지 않은 CLI 단발 실행은 엔진 기한(작업 시간 상한)을 시간 상한으로 써서, 기한 − 유예(엔진 정리 유예 90초와 작업 시간의 1/4 중 작은 값)에 같은 마감을 켠다. 그래서 엔진 기한 정리(`timeout` 상태, 감독 실패)보다 먼저 `budget_limited`로 마감한다(2026-11-19, 3.6 때문에 빈 계획 마감이 없어져서).
- **시간 상한 마감은 실패가 아니라 정상 종료 사유다.** 3.6에 따라 계획이 비어도 실행을 마감하지 않으므로, 목표 달성 선언이 없으면 회차는 보통 시간 상한(또는 다른 실행 상한)에서 끝난다. 화면·보고서는 `budget_limited`를 실패·오류 색이나 문구로 보이지 않는다(4절).

### 3.6 끝 규칙: 빈 계획으로는 마감하지 않는다 (2026-11-19 사용자 결정)

실행이 끝나는 길은 원본 ARTEX와 같다.

- **목표 달성 선언**(Planner `prove_goal`로 모든 목표 달성·`goal_met`, C26): `closing_reason` 없음. 엔진이 아는 `open`·`running` intent가 남아 있으면 목표가 다 met이어도 작업을 끝내지 않고 그 intent를 취소하지 않는다. 다 끝나면 목표 없음 분기가 작업을 `done`으로 마감한다(사용자 결정 2026-12-03, 12/3 최종 체인에서 세 대상 모두 약한 근거로 열린 intent를 남긴 채 complete). Planner 할 일 메모(TodoWrite)는 보지 않는다.
- **목표 결론**(사용자 결정 2026-12-06): 목표가 모두 `met` 또는 `abandoned`(미결)이면 목표 달성 선언과 같이 끝낸다. `abandoned`는 모델 직접 로그인 회차에서 등록 계정이 잠겨 이룰 수 없게 된 인가 목표를 프로그램이 닫은 것이다(model-login-attempts.md §5-1). 미결은 판단 불가이지 "취약점 없음"이 아니다. 실행 결과(`outcome`·`intent_outcomes`)는 바뀌지 않는다. 목표 결론은 진단 로그 `run_summary` `goals`와 보고서 목표 줄에 따로 싣는다.
- **실행 상한**: Planner 라운드·도구 호출 상한, 승인 모델 예산, E② 승인 요청 예산, 회차 실행 시간(3.5). `closing_reason: budget_limited`.
- **대상 무응답**: E②가 대상이 응답을 멈췄다고 보고 새 송신을 멈춤(3.7). `closing_reason: target_unresponsive`.

Planner가 새 작업 없이 계획을 끝내도(빈 계획) 실행을 마감하지 않는다. Planner는 원본처럼 다음 알림(Worker 완료·발견)이나 심장박동(원본 최소 600초) 때 다시 계획한다. 운영자 중지·실패는 지금과 같다.

- 이유: 원본 ARTEX와 같은 끝 규칙이다(보존 원칙). "마지막 작업 뒤 Planner가 한 번 계획했는데 남은 작업이 없으면 마감"하던 규칙(#304, 2026-11-07)은 근거 없이 들어갔고, O 회차 8번 중 2번 미완 의도를 남긴 이른 마감의 유력 후보였다.
- 결과 판정(`outcome`·`intent_outcomes`)과 근거 대조는 바뀌지 않는다. 바뀌는 것은 마감하는 때뿐이다.

### 3.7 대상 무응답 마감 (2026-12-10 검토안, 발표 뒤 적용 검토)

12/10 NodeGoat 3차에서 Worker의 긴 입력(파국적 정규식 역추적)으로 대상이 06:40부터 응답을 멈췄는데, 회차는 45분 동안 요청 35건을 더 보내며 헛돌았다. 대상이 멈춘 뒤의 송신은 탐지 성능에 보탬이 없고 실배포에서는 고객 서비스를 더 누른다. 그래서 대상이 연달아 응답하지 않으면 E②가 새 송신을 멈추고 회차를 마감한다.

- **판정(E②)**: 대상에 전달했는데 응답을 받지 못한 요청(연결 뒤 요청 시간 상한·연결 끊김, 결과 불명)이, 사이에 받은 응답 하나 없이 서로 다른 Bash 호출 `max_unanswered_calls`개에 걸쳐 이어지면 멈춘다. 한 호출 안의 거듭된 무응답은 한 번만 센다. 응답을 하나라도 받으면(부분 응답 포함) 처음부터 다시 센다. 우리가 끊은 요청(호출자 취소·호출 기한·모델 단계 마감)과 보내지 않은 거부·연결 전 송신 실패는 세지 않는다. 정책 칸이 없거나 0이면 판정하지 않는다(이 칸 전 정책과 같은 지문). 제품 설치 기본값은 3이다(12/10까지 체인 8회차의 전달 뒤 무응답은 0건, NodeGoat 3차는 17개 호출에서 35건).
- **멈춤(E②)**: 그 뒤 새 요청은 확정 단계를 포함해 보내지 않고 `target_unresponsive`로 거부해 감사에 남긴다. 이미 송신 중인 요청은 끊지 않고, 결과 불명 요청은 다시 보내지 않는다. 실행 자체는 감사·마감을 위해 열려 있다(`state: active`, 실행 보기의 `target_unresponsive: true`).
- **마감(감독자)**: 실행 보기의 표시를 보면 시간 상한(3.5)과 같은 정리 순서를 켠다. 새 계획·새 intent를 멈추고, 진행 중 작업은 같은 유예 안에 마무리(후보 제출)하게 둔 뒤 끝나지 않으면 취소한다(`target_unresponsive_drain_timeout`). 결과는 `completed` + `closing_reason: target_unresponsive`이고 `outcome`은 intent 결과대로다(보통 `partial`). 진단 로그는 `stage_started`·`drain`·`target_unresponsive`, `run_summary` 사유 `target_unresponsive`다.
- 시간 상한 마감이 먼저 시작됐으면 그 마감(`budget_limited`)을 그대로 두고, E②는 그때도 새 송신을 받지 않는다. 먼저 닿은 원인이 마감 사유다.
- 대상이 죽어서 연결 자체가 거부되는 경우(연결 전 송신 실패)는 이 판정에 넣지 않는다. 그 경우는 지금처럼 호출 단위 송신 실패 상한(`max_transient`)이 그 호출만 막는다.

## 4. 화면 표시 원칙 (이경준, #411 리뷰)

- `partial`: "일부 완료". 실패 색을 쓰지 않고, 남은 intent 수(`incomplete`·`unknown`·`stopped`)를 같이 보인다.
- `budget_limited`: "예산 상한에서 마감". 찾은 후보는 보존된다고 보인다. 실패가 아니라 정상 종료 사유다(3.5·3.6: 빈 계획으로 마감하지 않으므로 시간 상한 마감이 흔하다). 실패·오류 색을 쓰지 않는다.
- `target_unresponsive`: "대상 무응답으로 마감". 찾은 후보는 보존된다고 보인다. 취약점 없음이 아니다(2026-12-10, 문구는 이경준 확인 대기).
- `no_intents`: "시도한 계획 없음(검사 안 함)". "발견 없음"과 다른 문구·색.
- `complete`에 `policy_limited`가 있으면 "정책상 검증 안 됨" 건수를 따로 보인다(완료가 "전부 검사됨"으로 읽히지 않게).
- `cancelled`: "중지됨". `intent_outcomes`가 있으면 "중지됨 · 끝난 n / 끊긴 m"을 보인다(없으면 개수 없이).
- 접근통제 지도: intent `incomplete`·`unknown`·`stopped`는 지도 `untested`로 가고 `na`로 가지 않는다(#383 Open #2와 같은 규칙).
- `account_auth`(#500 이경준 제안): 계정별로 "인증됨"·"비인증 진행(로그인 실패·세션 없음·결과 불명·보내지 않음)"을 보인다. 비인증 계정 기준 인가 결과는 "접근 차단 확인"이 아니라 "비인증으로 확인 안 됨"으로 보인다.

## 5. 전달 경로

1. `generalCompletion`이 2절 투영으로 `intent_outcomes`·`outcome`을 만들고, 상한 마감이면 `closing_reason`을 붙인다. 투영에 쓰는 그래프 읽기가 실패하면 지금처럼 `failed`다.
2. `diagnosis.Closure`에 결과 칸을 더하고 `diagnosis.Snapshot`이 `completed`·`cancelled`일 때 3.2 표대로 싣는다. 버전 문자열(`diagnosis.Version`)은 올린다. 중지된 실행도 마감 때 같은 투영을 읽는다. 읽기가 실패하면 `intent_outcomes`를 싣지 않는다(중지 상태는 그대로).
3. 진단 준비 Update·Job(`diagnosisprep`)이 받아 저장하고 API로 내보낸다. 저장된 Job 갱신 규칙(사실을 되돌리지 않음)은 새 칸에도 적용한다: 한 번 `completed`로 기록된 칸은 바뀌지 않는다.
4. 웹 파서(`web/src/lib/diagnosis/diagnosis-url.ts`)는 키를 정확히 검사하므로 서버가 새 칸을 내는 변경과 같은 PR에서 받는다. 파서는 3.2의 대조식·조합 규칙·"있는 `state`"를 그대로 검사한다.
5. 저장 보고서에도 `outcome`·`closing_reason`·`intent_outcomes`를 싣는다(#429 이경준: 저장 보고서만 보는 사람이 `partial`·`no_intents`를 "발견 없음"으로 읽지 않게, 절대 규칙 5).

## 6. 구현 순서

1. 이 계약 확정.
2. intent 투영·새 칸·`partial`(`incomplete`·`stopped`)·`no_intents`·`budget_limited`·`diagnostic_log_incomplete` 분리. 웹 파서·표시는 같은 PR에서 이경준 리뷰(표시 문구는 이경준이 정하면 따른다). 나눠서 넣는다.
   - 2-1(먼저): 투영·`completed`의 `outcome`·`intent_outcomes`·`partial`(불완전·중지 intent가 있어도 실패가 아님)·전달 칸(`diagnosis.v2`)·진단 준비 Job·웹 파서와 결과 한 줄. 결과 없이 새로 `completed`가 되는 갱신은 받지 않는다.
   - 2-2: `cancelled`의 `intent_outcomes`(중지 마감 때 투영 읽기). 감독자가 감사·drain 마감 뒤(task 정지 확인 뒤) 투영을 읽고, 실행 중 intent가 남았거나 읽기에 실패하면 싣지 않는다. 시작하지 않은 `open`은 `incomplete`다. `outcome`·`closing_reason`은 싣지 않는다(중지 요청 직후 완료와 겹쳐도 개수만). 지금 중지 경로에서 진행 중 intent는 그래프 `paused`가 아니라 E② 실행 차단(`blocked` + `e2_http_execution_blocked`)이면 `incomplete`, 진행 중 송신이 끊겼으면(`e2_http_result_unknown`) `unknown`으로 센다. 화면의 "끊긴 m"은 둘 다 포함한다.
   - 2-3: `budget_limited`(Planner 라운드·도구 호출·모델 예산). E② 런타임이 Planner 라운드·실행 전체 도구 호출 상한 도달을 `ErrE2HTTPBudgetLimited`로 따로 돌려주고 task에 표시하며, 엔진은 이를 실패로 바꾸지 않는다. 승인 모델 예산이 다음 호출을 받을 만큼 남지 않은 경우(`LimitReached`, 사용량 불명·정책 차단은 제외)에는 Planner와 Worker가 새 작업을 시작하지 않고, 실패한 intent도 모델 오류 재시도로 다시 실행하지 않는다. 그 거절로 끝난 Worker는 `e2_http_model_budget_limited`로 남고, 마감 원인(먼저 닿은 상한)은 감독자 진단 로그 `run_summary`의 `reason_code`에 남는다(API의 `closing_reason`은 `budget_limited` 그대로). 감독자는 실행 중 intent가 끝나면 Planner를 기다리지 않고 마감하고, 시작하지 못한 open intent는 incomplete로 센다. intent 하나의 재실행 상한(`MaxIntentRuns`)은 그 intent만 incomplete로 끝내고 실행 전체 상한은 아니다.
   - 2-3b: 외부 승인 잠김(2026-12-12 D 회차 VAmPI: Worker 호출이 같은 길이 초과로 8번 연달아 실패해 승인이 잠긴 뒤, Planner가 심장박동마다 사건 없이 거절되며 시간 상한까지 100분 서 있었다). 외부 승인(OpenRouter manifest)이 연속 일시 오류 상한(`max_consecutive_transient_errors`)에 닿아 잠기면 그 회차에서는 풀리지 않으므로, 승인 모델 예산은 잠근 호출을 정산할 때(또는 그 뒤 첫 예약 때) 실행 상한(`LimitReached`)으로 표시한다. 그 뒤는 2-3과 같다: 새 Planner 라운드·Worker 작업·intent 재실행 없음, 진행 중 intent가 끝나면 `budget_limited`로 마감, 원인은 `run_summary` `reason_code` `model_transient_limit`. 그 뒤 예약 거절은 진단 로그 `model_request_denied`(`model_transient_limit`)로, 잠김으로 마감을 시작한 때는 감독자 `stage_started`(`drain`, `model_transient_limit`)로 남는다. 잠근 실패 호출은 예약량으로 닫고(C05) 회계는 계속 믿으므로 결과 불명이 아니다. 회계·정책 원인의 막힘(사용량 불명·모델/제공자 불일치 등)은 지금처럼 막힘이다. 탐색 단계에서 잠기면 탐색도 예산 마감(`settledLimit`)으로 닫힌다.
   - 2-3a: E② 승인 요청 예산 소진. 결속한 실행의 남은 요청 예산이 0이면 Planner 준비·새 작업 준비가 결속 오류가 아니라 `ErrE2HTTPBudgetLimited`를 돌려주고 task에 표시한다(예산 조회 실패·결속 불일치는 지금처럼 오류). 한 명령 안에서 예산을 넘친 요청은 E②가 `budget_exhausted`(송신 시도 상한이면 `attempt_limit`)로 보내지 않는데, 마감은 이 거부를 그 호출의 정책 제한으로 받는다(거부 수가 있어야 함).
   - 2-4: `no_intents`(C11 결정 2, 첫 계획 0개). 진단 준비의 첫 계획에서 intent가 0개여도 실패로 끝내지 않고 실행으로 넘어간다(저장소를 못 읽은 경우만 `intent_storage_failed`). 실행이 끝날 때(실행 상한·목표 달성 선언, 3.6) intent가 없으면(삭제된 intent는 세지 않음) `completed` + `no_intents`로 마감한다(2026-11-19부터 빈 계획 한 번으로는 마감하지 않는다). 이때 E② 호출이 있으면 대조가 맞지 않으므로 실패다.
   - 2-5: `diagnostic_log_incomplete` 칸 분리. 진단 준비 Job의 완료 실행에만 있고 `reason_code`를 쓰지 않는다. 이 칸 이전에 저장된 완료 실행에는 `reason_code: diagnostic_logging_incomplete`가 남아 있을 수 있어 화면은 둘 다 읽는다.
   - 2-6: 저장 보고서에 싣기(5절 5). 실행 종료 기록(`first_diagnosis_run_v1`)에 `result` 칸을 더한다(버전 1 그대로, 이 칸 이전 기록에는 없음). `completed`는 대조식이 맞는 결과, `cancelled`는 개수만, 실패·마감 실패에는 싣지 않고, 같은 결과로만 다시 저장된다. 보고서(HTML·DOCX) 3장 관리자 요약에 화면과 같은 문구로 "실행 결과: …" 한 줄을 싣는다. 기록이 없거나 형식이 틀리면 "확인하지 못함"으로 쓰고 완료로 바꾸지 않는다. 진단 준비 중지·대상 철회는 실행 문맥 취소로 끝나 요청 승인 상태가 `failed`로 남는데, URL 실행이 운영자 중지(상위 문맥 취소)나 대상 철회(`ErrFirstDiagnosisTargetEnded`)로 확인하고 마감이 확인되면 저장 기록에 `cancelled`로 남긴다. 설치·위임 검사 실패, 상태 조회·진행 저장 실패, 시간 상한처럼 원인 없는 취소는 `failed` 그대로다(#454 윤재상 지적). 화면(`diagnosis.Service`)은 지금도 문맥 취소를 모두 `cancelled`로 보므로 같은 구분이 필요하다(열린 항목).
3. `unknown` intent가 있는 실행을 `completed` + `partial`로 마감한다(C01 #477 뒤). 결과 불명 송신이 나오면 그 intent는 멈추고 더 보내지 않는다. 다른 intent에서 다시 보내는 것은 결과 불명 명령과 글자가 같은 명령을 막고(진단 Worker 공유 제어 `same_action_not_retried`), 진단 흐름(workflow 회차)은 결과 불명으로 끝난 상태 변경 가능 요청(쓰기 메서드, 그리고 GET 폼처럼 비변경 확인 `attested_read`가 아닌 끝점)과 같은 메서드·경로를 명령이 달라도 그 회차 끝까지 거부한다(`diagnosisflow`, #525). workflow 없는 일반 회차는 GET·HEAD만 보내므로 상태 변경 요청이 없다. 그 intent에 기대는 후속 intent 보류(2절 끝 문장)는 아직 없다(열린 항목 3).
   - 근거 대조: 결과 불명 송신(`Counts.Unknown`)이 있는 호출의 intent는 `blocked` + `e2_http_result_unknown`이어야 하고, `unknown` intent 수는 그런 호출이 있는 intent 수(와 C09의 신뢰 결과 대조 실패 intent)와 같아야 한다. 결과 불명 송신 없이 `unknown`으로 표시된 intent가 있으면 마감하지 않는다(`partial`·`policy_limited`처럼 개수를 E② 기록으로 뒷받침한다).
   - 호출 결과: `result_unknown`(결과 불명 송신 수가 있음)과, 대상 연결을 맺지 못한 송신 실패(`transient_failure` + 송신 실패 수, C02)는 그 호출의 결과로 받는다. 실행 전체 누계의 결과 불명은 다른 intent의 것이라 다른 intent의 마감을 막지 않는다(C03).
   - 그대로 실패인 것: 감사 저장 실패, 실행 권한 철회·만료, 송신 실패 수도 명령 시간 상한 원인도 없는 `transient_failure`(E② 프록시 장애 `termination: proxy_unavailable` 포함), 비최종·미드레인 호출. 명령 시간 상한(`termination: timeout`)은 결과 불명 송신이 없으면 그 intent의 `incomplete`다(열린 항목 2 결정).
   - 멈춘 명령(2026-11-16 사용자 결정): Planner `kill_work`·목표 달성 취소·시간 상한 정리·호출 시간 상한으로 bash가 끝나기 전에 멈춘 명령(그리고 마지막 요청 사유가 `closed`·호출 안 상한인 명령)도, 감사가 끝났고 실행 사유가 정상이며(감사 실패·권한 철회·만료·무효·`proxy_unavailable`·`isolation_unavailable`은 그대로 실패) **시도 하나하나가 대상에 전달되지 않았거나(보내지 않음, 또는 연결 전 송신 실패 `transport_failed`) 응답을 끝까지 받았으면(complete·withheld)** 그 intent의 결과로 받는다. 연결 전 송신 실패는 연결을 시도해 전달 표시(`forward_attempted`)가 켜졌어도 E②가 전달하지 않은 송신 실패로 기록하는 것과 같은 기준이다(C02, E②는 연결(TLS 포함)이 맺어진 뒤의 송신 오류만 `unknown`). 그래서 연결 전 송신 실패만 있는 멈춘 명령은 그 intent의 `incomplete`다. 연결 뒤 응답을 끝까지 받지 못한 시도(`unknown`, 전달된 뒤 `closed`·호출 안 상한 사유 등)가 하나라도 있으면 그 intent는 `unknown`이다(E② 런타임이 그 intent를 `blocked` + `e2_http_result_unknown`으로 고정). **끊긴 intent는 거부·미지원이 있어도 `incomplete`로 센다**(2026-11-16 사용자 결정). 엔진은 kill·목표 달성 취소로 끊긴 intent를 `stopped`(시간 상한 정리는 `exhausted`)로 두는데, 이 상태 전이는 공식 비교 대상인 원본 루프라 바꾸지 않는다. 마감 기록에서만 정책 제한으로 다시 세는 것도 하지 않는다. intent 결과는 그래프 상태의 투영(2절)이라, 그러면 그래프(화면의 intent 상태)와 회차 결과 개수가 어긋난다. 거부·미지원 수는 E② 근거로 그대로 남는다. 시도 단위로 확인하므로 종료 원인과 무관하게 안전하다. 판정 기준은 `firstDiagnosisAttemptUnknown`이고 감독자 마감(`firstDiagnosisStoppedToolOutcome`)과 E② 런타임의 intent 마감이 같이 쓴다(`server/first_diagnosis_attempts.go`). 원격 실행은 시도 기록이 없어 지금처럼 마감하지 않는다.
4. C09(intent 결과를 모든 호출 분류로, #428)와 C26(Worker 마무리 보고)은 이 투영을 그대로 쓴다.
5. C26 1단계(Planner `prove_goal`·`goal_met`): Planner가 목표 달성으로 작업을 끝내면(작업 `done`) 실행 상한과 같이 Planner를 기다리지 않고 실행 중 intent가 끝나는 대로 마감하고, 남은 `open` intent는 `incomplete`로 센다(그래서 `partial`). 2026-12-03부터 목표 달성 판정은 `open`·`running` intent가 없을 때만 작업을 끝내므로(위 목표 달성 선언) 목표 달성으로 취소되는 intent(`goal_met`)와 남은 `open`은 생기지 않는다. 칸과 셈법은 이전 기록을 읽으려고 그대로 둔다. `closing_reason`은 붙이지 않는다(`budget_limited`는 실행 상한일 때만).

## 7. 열린 항목

초기화 도중 중지는 호스트 문맥과 샌드박스 시작 결과로 나눈다. 실제 helper·namespace 실패는 `isolation_unavailable`이고,
확인된 중지는 `termination: canceled`·`terminated`, 호출 시간 상한은 `termination: timeout`·`transient_failure`다.
프로세스·프록시·감사·자원 마감이 미완료면 최종 결과로 받지 않고 슬롯도 돌려주지 않는다. 이 값은 취약점 판정이 아니다.

1. ~~**시간 상한**: task deadline 도달을 `budget_limited`로 볼지.~~ 결정함(3.5, 2026-11-14): 실행 시간은 예산 칸이라 `budget_limited`로 마감한다.
2. ~~**명령 시간 초과**: 신뢰 결과에 종료 원인이 없어 E② 프록시 장애와 구분되지 않아 마감 실패.~~ 결정함(2026-11-14): 신뢰 결과에 `termination`(`timeout`·`proxy_unavailable`)을 싣는다. 시간 상한은 runner 장애가 아니라 그 명령의 실패로 모델에 돌려주고(같은 intent에서 계속), 마감 때는 결과 불명 송신이 없으면 그 intent의 `incomplete`로 센다. 프록시 장애는 그대로 집행 장애(마감 실패)다.
3. **결과 불명 상태 변경 요청의 후속 보류**(E② 실행 허용 판단 담당과 정함, #489 윤재상 지적): 같은 메서드·경로의 재전송 차단은 진단 흐름에 넣었다(6절 3, #525 — 상태 확인 장치가 없어 회차 끝까지 거부). 남은 것은 그 intent에 기대는 후속 intent를 보류하는 것이다.

정해진 것(#429 이경준 답): `budget_limited` 세부는 처음에는 보이지 않는다("예산 상한에서 마감"만). 세부를 넣을 때는 `closing_reason`을 늘리지 않고 별도 칸을 둔다. 저장 보고서에는 싣는다(5절 5).

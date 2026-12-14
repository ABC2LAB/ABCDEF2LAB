# 공개 활동(에이전트 활동) 계약

운영자 화면의 '에이전트 활동'(점검 진행)이 읽는 경계다. 점검 중인 작업(task)에서 계획(Planner) · 작업자(Worker)가 무엇을
하는지 한 줄씩 보인다. 2026-12-01 사용자 요청 · 이동찬 승인으로, 고정 문장만 주던 공개 활동에 종류 · 도구 이름 · 한 줄
요약을 싣는다.

## 경계

`GET /api/exploration/activity?task={task}[&since=&limit=]`, `GET /api/exploration/activity/history?task={task}[&session=main|plan&before=&limit=]`,
`GET /api/exploration/activity/stream?task={task}[&since=]`(SSE)는 제품 관리 중계(`server/diagnosis_management_bridge.go`)가
인증한 운영자의 결속된 task에만 실행 서버로 넘긴다. task 명시 · 허용 질의 · 스트림의 매 이벤트 인증/결속 재검사 · 스트림
상한은 `docs/url-diagnosis-preparation.md`의 공개 관리 API 절과 같다(바꾸지 않았다). 읽기 전용이며 새 전송 · admission을
열지 않는다.

### 끝난 회차

회차가 끝나면 제품 서버는 그 task의 저장 보고서 조회(`NewFirstDiagnosisReportHandler`)로 바뀐다. 이 조회는 저장된 활동
목록 하나만 연다(2026-12-01 사용자 — 끝난 점검의 기록을 다시 봐야 한다): `GET /api/exploration/activity?task={task}[&since=&limit=]`.
- 그 task의 저장된 활동을 순번 오름차순으로 준다(`items` · `cursor`, 실행 중 목록과 같은 모양). `limit` 기본 300 · 최대 500.
- `task` · `since` · `limit`만, 하나씩 정규 자연수로 받는다. 다른 task · 다른 질의 · 이력 · 스트림 · 상세 · 쓰기는 403.
- 읽기 전용 DB 조회다. 실행 · 모델 · 전송을 시작하지 않고, 보고서 전용 DB 역할이 이미 가진 `activity` 읽기 권한만 쓴다.
- 중계는 실행 중과 같은 투영(아래 '싣는 것' · '싣지 않는 것')을 그대로 쓴다. 내부 추론 행은 저장 조회에서도 읽지 않는다.
- 이 기능 전 판의 서버는 끝난 회차의 활동 조회를 403으로 닫는다.

## 싣는 것

행마다 `seq`(실제 활동 순번), `ts`(RFC 3339, 모양이 틀리면 빈 값), `intent_id`(정규 자연수가 아니면 빈 값),
`worker`, `kind`, `tool`, `is_error`, `summary`, `detail`(늘 빈 값), 선택 `summary_withheld`만 있다.

| 칸 | 값 |
|---|---|
| `worker` | `planner` · `mainagent` · `system` · `exploration`(자산 탐색 에이전트, 2026-12-02) · `work#N`(엔진이 붙인 작업자 이름, N은 1~9999)만 그대로. 그 밖은 `worker` |
| `kind` | `text`(모델 글) · `tool_use` · `tool_result` · `result` · `round` · `e2_prompt` · `e2_execution` · `llm_switch`는 그대로. `usage`는 종류만(요약 · 토큰 수 없음). 그 밖(내부 추론 · 사용자 글 · 모르는 종류)은 `status` |
| `tool` | 위 종류에서 식별자 모양(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)일 때만. 아니면 빈 값 |
| `summary` | 위 종류는 엔진이 남긴 한 줄 요약(제어 문자는 빈칸, 400자 넘으면 자르고 `…`). `status`는 고정 글 `진단 활동 기록`, `usage`는 빈 값 |
| `summary_withheld` | 보호 값이 걸려 요약 대신 고정 글 `보호 값이 들어 있어 요약을 싣지 않습니다`를 실은 줄에만 `true` |

목록 응답은 `{items, cursor}`, 이력은 `{items, snapshot_cursor, earliest_cursor, has_more}`다(실행 서버 값 그대로).
`cursor`는 걸러진 행까지 포함한 실제 위치라 화면은 `cursor`로 이어 받는다.

## 싣지 않는 것

- 상세 원문(도구 인자 전체 · 도구 출력 전체 · 모델 글 전체 · 프롬프트), metadata, 토큰 수, 도구 호출 ID.
  `GET /api/exploration/activity/{seq}`는 지금처럼 원문 대신 고정 안내만 돌려준다.
- 다른 task에서 이어받은 기록(`inherited` · `source_task_id`).
- 보호 값(우리 제어 비밀 · E② 규칙 자격 헤더 · E③ 표식)이 걸린 줄의 요약.

## 보호 값

대상 응답과 시험 계정 자격 · 세션 값은 제품 기록에서 가리지 않는다(절대 규칙 2, 2026-11-26). 우리 제어 비밀은 두 겹으로 막는다.

1. 기록할 때: E② 작업자 세션 · 탐색 세션은 글을 먼저 가린 뒤 요약을 자른다(`agent/capture.go` `captureRunSessionWith`).
   제어 비밀은 모델 입력에 들어가지 않으므로(모델 입력 보호, `modelguard`) 가림 없이 기록하는 세션(Planner)의 모델 글에도
   나올 자리가 없다.
2. 조회할 때: 실행 서버가 줄마다 요약 · 도구 이름을 그 회차의 보호 값 목록(`modelguard.List`, 모델 입력 보호와 같은 목록)과
   대조해 걸리면 `protected` 표시를 단다(`Server.taskActivityDTO`). 중계는 그 줄의 요약을 싣지 않고 `summary_withheld`를
   단다. 값 · 값 일부 · 종류는 응답 · 로그에 남기지 않는다.

요약은 200자(최종 답 400자)에서 잘린 글이라, 가림 없이 기록된 줄에서 보호 값이 잘린 자리에 걸치면 2의 대조에 걸리지
않는다. 그런 값이 요약에 들어올 길은 1에서 막혀 있다.

끝난 회차의 저장 조회는 실행이 끝나 그 회차의 보호 값 목록(모델 키 · E② 권한 · 규칙 자격 · E③ 표식)이 없다. 2의 대조는
저장 보고서 서버가 가진 값(관리 API 서명 키 · 관리자 비밀번호)으로만 하고, 나머지는 1(기록할 때의 가림과 모델 입력 보호)에
기댄다. 실행 중보다 두 번째 겹이 얇다는 뜻이다 — 회차 목록까지 대조하려면 값이 아닌 대조용 자료를 회차와 함께 남겨야 한다(후속).

## 화면

- 점검 진행 화면 가운데 '에이전트 활동'(`web/src/workbench/views/live/AgentActivity.tsx`): 작업이 생긴 뒤 점검 중에만,
  탐색 흐름이 있는 점검도 같다. 2초마다 `cursor` 뒤를 이어 받아 최근 2000줄을 쓴다.
- 모든 줄을 한꺼번에 흘리지 않는다(2026-12-01 사용자). 왼쪽은 세션 목록 — `planner` · `mainagent` · `system`은 주체마다,
  작업은 `intent_id`마다 하나(없으면 `worker` 이름마다 — `exploration`은 '자산 탐색'). 순서는 고정이다(2026-12-02 사용자):
  계획 항목이 없는 세션 다음에 작업을 번호 순으로 두고, 줄 앞 번호는 흐름 스냅숏 계획 목록에서의 순서(1부터, 없으면
  `intent_id`)라 한 번 매겨지면 바뀌지 않는다. 처음 고르는 세션만 가장 최근에 움직인 작업이다. 오른쪽은 고른 세션의 기록만, 오래된 줄이
  위이고 새 줄이 아래로 이어진다. 작업 세션 이름은 흐름 스냅숏의 계획 제목(같은 번호가 있을 때), 없으면 `의도 #n`.
- 작업 세션 상태는 그 세션의 `result` 줄로 본다: 없으면 진행 중, 있으면 끝남(`is_error`면 오류로 끝남), 그 뒤에 다시
  움직이면 진행 중. 서버가 준 상태가 아니라 받은 줄에서 화면이 읽은 것이다.
- `usage` 행은 줄로 그리지 않는다. 도구 호출 요약 앞의 도구 이름은 한 번만 보인다.
- 도구 이름은 도구 호출 · 도구 결과 줄에만 보인다. 엔진이 `e2_prompt` · `e2_execution` 줄의 `tool` 에 싣는 내부 표식
  (`E2HTTP`)은 워커가 부른 도구가 아니라 화면에서 뺀다(종류 딱지 '작업 지시' · '전송 통제'가 같은 뜻).
- 조회 실패(403 · 404 · 503 등)는 빈 활동이나 미지원으로 바꾸지 않고 실패로 보인다.
- 끝난 점검: 보고서 탭 줄 끝 [에이전트 활동](`SavedAgentActivity`). 탭을 열 때 한 번 읽고 다시 읽지 않는다. 같은 세션 목록 ·
  기록 모양이고 맨 위(처음)부터 본다. 줄을 버리지 않는다 — 한 번에 10쪽(5000줄)까지 읽고 더 있으면 [이어 읽기]. 결과 줄 없이
  멈춘 작업은 '진행 중'이 아니라 '결과 없이 끝남'. 저장 조회가 없는 서버(403)는 '이 서버는 완료된 점검의 활동 기록을 주지
  않습니다'로 보인다(권한 오류로 보이지 않게).

## 검증

- `server/diagnosis_public_activity_test.go`: 종류별 공개 모양, 접는 종류, 보호 값 줄, 주체 이름, 요약 길이, 목록 · 이력 ·
  상세 응답, 실행 서버의 `protected` 표시와 목록 · 이력 · 스트림 배선(전용 PostgreSQL).
- `server/diagnosis_runs_public_linux_test.go` `TestRunListPublicEntryReconnectStopAndRestartOwnedPostgres`: 실제 설치 인증 →
  URL v2 → 보호 Unix IPC → 저장된 활동 → 실행 서버 처리기 → 중계까지 끝에서 끝.
- `server/saved_activity_linux_test.go`: 끝난 회차 — 실제 설치 인증 · 보고서 전용 DB 역할로 저장 활동 목록(순서 · `since` ·
  `limit` · 내부 추론 제외 · 보호 값 표시 · 중계 투영), 다른 task · 다른 질의 · 이력 · 스트림 · 상세 · 쓰기 403(전용 PostgreSQL).
- `server/diagnosis_operations_public_test.go`: 금지 질의 · 다른 task · 스트림 철회(바꾸지 않았다).
- 화면: `web/src/workbench/__tests__/agent-activity.test.tsx`, `live-url.test.tsx`, `product-runs.test.tsx`.

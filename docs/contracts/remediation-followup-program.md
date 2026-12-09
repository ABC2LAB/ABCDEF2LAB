# 프로그램 이행점검 — 원본 재현 입력(②)·판정(④) 계약

상태: v1 구현(`followup` 패키지). 읽기 기반으로 확정된 후보까지 넓힘(2026-12-08). 근거는 설계 초안 `docs/implementation/programmatic-remediation-followup-design.md`(#1065)의 §21 결정(#1065 댓글에서 최민준·이동찬 합의, 2026-12-01)이다. 실행 방식은 사용자 결정(2026-12-01)으로 **별도 후속 실행**이다.

이 문서는 ①후속 실행 틀·③계정 로그인·⑤결과 저장(이동찬)이 ②·④(최민준)와 만나는 경계를 적는다. API·저장 및 화면 연동은 `remediation-followup-runtime.md`를 따른다.

## 1. 범위 (v1)
- 대상: **E③가 CONFIRMED로 확정한 소유자 전용 종류**의 조회 하나.
  - 종류 선언이 `Confirmable()`(소유자 전용이고 표식 칸이 소유자 전용 필드)이어야 한다.
  - 모델 후보 BOLA·공유 종류·그 밖의 유형은 `class_not_supported`다.
  - "인증 없이 열림"(`object_anonymous_owner_data_exposed`) 확정은 읽기 기반 계획에 세션 없는 조회를 더해 다시 본다([결정안](../unauthenticated-owner-data-decision.md) §3-6, 판정은 아래 §4).
    읽기 기반 실행 기록이 없으면 `class_not_supported`다(거절 단계 `anonymous_open_not_supported`).
- 다시 보내는 것은 원래 회차 동결 선언의 신원 확인 GET과 조회 GET(`read.path_template` + 원래 객체 ID)뿐이다.
  - 쓰기·표식 생성은 없다. 그래서 E③ 리셋 게이트(리셋 확인·잔존 표식 점검)를 거치지 않는다.
  - 새 E② 권한과 송신 직전 검사는 그대로 거친다.
  - 대상이 리셋돼 원래 객체가 없으면 `object_missing`이다. 고쳐짐이 아니다.
- 원래 객체 ID는 요청 본문 칸 ID(`create.id_field`) 종류에만 있다(`RunResult.Writes[].object_id`).
  - 응답 경로 ID(`id_path`) 종류는 ID가 E② 밖으로 나오지 않으므로 v1에서 `original_request_unavailable`이다.
- **읽기 기반으로 확정된 후보(2026-12-08, [결정안](../remediation-followup-read-based-decision.md)).** 후속 검토가 기존 객체를 조회만 해서 확정한 후보(읽기 기반 수평 확정, selected-access-review §4-1)도 대상이다.
  - 종류 선언이 `ReadComparable()`(소유자 전용, 경로 ID 조회, 소유자 칸·소유자 전용 칸 선언)이면 된다. 생성 선언이 없는 조회 전용 종류와 배열 응답 종류도 된다.
  - 원래 객체와 계정 방향은 그 후보를 확정한 후속 검토 실행 기록에서만 읽는다(§2). 기록이 없거나 동결 선언과 어긋나면 `original_request_unavailable`이다.
  - 읽기 요청만 보낸다. 신원 확인 GET, 객체 조회 GET(소유·교차), 교차 거부 뒤 신원 재확인 GET이다. 대상 쓰기는 0건이다(시험 `TestRemediationFollowupReadBasedExecution`).
  - 표식을 만들어 확정한 후보의 계획·판정·사유·몫은 그대로다. 표식 확정 계획의 직렬화와 계획 digest는 읽기 기반 칸이 생기기 전과 글자 그대로 같다(시험 `TestMarkerPlanBytesUnchanged`·`TestProductFollowupPlanDigestUnchangedForMarkerPlan`).
  - 어느 갈래인지는 그 회차 실행 결속에 E③ 객체 조회 목적 규칙이 있는지로만 가른다.
- **알려진 한계(읽기 기반).**
  - 객체 ID에 이스케이프가 필요한 글자(공백·비ASCII 등)가 있으면 계획 단계에서 `object_id_not_supported`로 거절한다. 이행점검 실행은 계획 경로를 E② 정확 경로 규칙으로 보내는데 그 규칙이 `%`를 받지 않는다. 기록은 온전히 있으므로 `original_request_unavailable`과 다른 사유로 남긴다(사용자 2026-12-08).
  - 객체 ID가 질의 값(`read.id_query`)인 종류는 실행 결속에 값이 남지 않아 `original_request_unavailable`이다.

## 2. ② 재현 입력 — `followup.Prepare(Source, Current) (Plan, reason)`
`Source`는 준비 서비스가 원래 회차에서 읽어 채운다.

| 칸 | 출처 |
|---|---|
| `ResourceType`, `Verdict` | 조치가 가리키는 E③ 판정 |
| `Declaration`, `Policy` | 원래 회차 동결 선언과 정책 출처. `VerifyFrozen`으로 대조한다 |
| `Writes` | 원래 회차 `e3-confirmation.json`의 `writes` |
| `Accounts` | 원래 회차 계정 라벨 → 자격 판 |
| `ReadBased` | 읽기 기반 후속 검토였을 때만: 그 실행 기록의 비교 방향(`declaration`·`observation`), 소유·교차 계정 라벨, 객체 조회 규칙의 정확한 경로 목록. 표식 확정 회차면 없다 |

제품에서는 준비 서비스의 `productFollowupSource`가 조치가 가리키는 DB 제품 판정 행(`product-verdict-<verdict_id>`, 제품 발급)에서 시작해 그 회차의 보호 입력만 읽어 `Source`를 만든다(#1067 이동찬 합의). 지금 대상 등록의 선언·계정으로 대신하지 않는다(OD06).

사용자가 고른 후속 검토가 확정한 원본 후보 항목(`candidate-<id>`, 작업 16)은 그 후속 검토 task의 제품 판정 행 하나로 잇는다(selected-access-review §6, DB 함수 `remediation_followup_access_review_verdict` — 항목 추가 트리거·원본 목록·계획이 같은 함수). 잇는 시도는 보고서 현재 판정과 같은 결정 시도(`diagnostic_candidate_access_review_decisive`)라서, 확정 뒤 대상을 다시 보지 못하고 끝난 재선택은 원본을 끊지 않고 대상을 다시 본 재선택(접근 거부 등)은 끊는다(팀 결정 2026-12-02). 아래 표의 `<job_ref>`·판정 task는 그 후속 job(`e3-review-<요청>-<digest 16자>`)·후속 task이고, 원래 작업의 승인·범위·제외 경로·예산 검사는 원래 job으로 그대로 한다. 후속 확정이 표식 쓰기 기록 없는 읽기 기반(R1·R4)이면 v1 범위 밖이라 계획이 `original_request_unavailable`로 멈춘다(§1).

| 칸 | 정본 | 대조(맞지 않으면 `original_request_unavailable`) |
|---|---|---|
| 판정 | DB 판정 행의 종류·값·결속(`job_ref`·`run_ref`·`e2_policy_ref`·세대·인스턴스·정책 참조·digest·대상 승인 판) | 행이 진위 실패(`record_integrity_failed`)이거나 봉인 `inclusion_failed`면 거부. 봉인 미확인은 진행 |
| `Declaration`·`Policy` | `runs/<job_ref>/e3-declaration.json`·`e3-policy.json` | `VerifyFrozen`, 정책 참조·digest·대상 승인 판이 DB 행과 같음 |
| `Verdict`·`Writes` | `runs/<job_ref>/e3-confirmation.json`(모르는 칸·뒤 바이트·다른 판 거부) | 실행 결속이 DB 행과 같고, 그 종류 판정이 하나이며 값이 DB 행과 같음 |
| `Accounts` | 그 회차 실행 결속 `runs/<job_ref>/policy.json`의 `auth.accounts[].{label, credential.sha256}`(`openRunBinding`: 운영자 승인 `authority.json`의 정책 해시와 같고 실행 정책 검증을 지남, #1069 이동찬 조사) | 정책 `run_ref`·`policy_ref`가 DB 행 결속과 같고 지금 발급 규칙(`run-<job>`·`policy-<job>`)이며, 승인 `task_id`가 판정 행 task와 같음. 계정 칸이 없거나 읽지 못하면 거부 |

| `ReadBased` | 객체 경로: 그 회차 실행 결속 `policy.json`의 E③ 객체 조회 목적(`e3-object`) 규칙의 `path_prefix`(디코드 모양). 방향·라벨: 그 task의 실행 행 `diagnostic_candidate_access_review_executions`(`read_direction`·`owner_account_label`·`cross_account_label`, `server.ReadAccessReviewDirection`) | 실행 결속 대조는 `Accounts`와 같다. 실행 행의 선언 digest가 판정 행 결속의 정책 digest와 같아야 한다. 객체 조회 규칙이 없으면 표식 확정 회차로 본다(`ReadBased` 없음). 실행 행이 없거나 방향 칸이 비었으면 방향 없이 넘겨 계획이 거절한다 |

자격 판은 별도 번호가 아니라 자격 보호 파일 sha256이다(학습 로그인 재사용의 `credential_changed`와 같은 기준). 지금 판(`Current.Accounts`)은 실행 결속과 같은 규칙(`runAccounts`: 보호 파일이 저널 해시와 같은 등록 계정)으로 만든다.

`Current`는 ①이 새 lease를 받기 전에 채운다.
- `Accounts`: 지금 등록된 계정 라벨 → 자격 판.
- `Allows(method, pathAndQuery)`: 지금 승인 범위·제외 경로·대상 판으로 그 요청을 보낼 수 있는지. 없으면 막힌 것으로 본다.

계획을 만들지 못하면 송신 없이 아래 사유로 확인 못 함이다.

| 조건 | 사유 |
|---|---|
| CONFIRMED 아님, 소유자 전용 확정 가능 종류 아님 | `class_not_supported` |
| 동결 선언 digest 불일치, 종류 없음, A·B 역할 미선언, 같은 권한 미확인, 원래 자격 판 모름, `id_path` 종류, 생성된 객체 ID 없음·둘 이상·E② 정확 경로로 표현할 수 없는 문자 포함 | `original_request_unavailable` |
| A·B 중 하나라도 지금 자격 판이 원래와 다르거나 없음(D5, 승계 없음) | `account_changed` |
| 조회 경로나 신원 확인 경로가 지금 승인 범위 밖 | `scope_changed` |

읽기 기반 갈래(`Source.ReadBased`가 있음)는 위에서 CONFIRMED·동결 선언 대조·계정 판·승인 범위를 그대로 보고, 객체와 방향만 다르게 정한다.

| 조건 | 사유 |
|---|---|
| 종류가 `ReadComparable()`이 아님, 질의 ID 종류, A·B 역할 미선언·같은 권한 미확인 | `original_request_unavailable` |
| 방향이 없거나 모르는 값, 라벨 짝이 동결 선언의 소유·교차 짝이 아님(뒤집은 짝은 방향이 `observation`일 때만 받음) | `original_request_unavailable` |
| 객체 경로가 없거나 둘 이상, 경로가 그 종류 조회 틀과 맞지 않음, 조회 틀로 다시 만든 정확한 경로가 기록과 글자 그대로 같지 않음 | `original_request_unavailable` |
| 위는 다 맞는데 객체 ID에 이스케이프가 필요한 글자가 있음 | `object_id_not_supported` |

객체 ID는 기록의 정확한 경로(디코드 모양)에서 조회 틀의 `{id}` 자리 조각을 꺼내고, E③와 같은 규칙(`e3contract.ObjectPath`)으로 정확한 경로와 보낼 경로를 다시 만들어 대조한다. 소유·교차 라벨은 실행 행의 것을 쓴다(선언 짝을 뒤집은 방향이면 뒤집힌 그대로).

표식 갈래의 "E② 정확 경로로 표현할 수 없는 문자"는 지금 그대로 `original_request_unavailable`이다. 그 ID는 프로그램이 정한 값(`e3id-…`)이라 실제로는 생기지 않는다.

`Plan`에는 다음이 들어간다. 객체 ID와 실제 경로는 ①이 E②로 보낼 때만 쓰고, 모델 입력·공유 기록에는 넣지 않는다(E③ 객체 ID와 같은 취급).
- A·B 라벨과 자격 판
- 신원 확인 선언
- 조회 선언과 원래 객체 ID
- 실제 경로: `url.PathEscape`로 만들되, 인코딩이 필요한 ID는 계획 단계에서 거부한다. 현재 E②의 정확 경로 권한은 `%`를 받지 않으므로 승인 후 실행 실패로 미루지 않는다.
- 표식 칸
- 원래 동결 선언 digest
- 조치당 요청 상한
- 읽기 기반 계획에만: `ReadBased` 표시와 소유자 전용 칸 목록(`OwnerOnlyFields`). 표식 칸은 비어 있다. 이 두 칸은 비어 있으면 직렬화에서 빠진다.
- 인증 없이 열림 확정의 읽기 기반 계획에만: `AnonymousRead`(세션 없는 조회를 더함). 원본 E③ 결과의 그 종류 판정 사유에 `object_anonymous_owner_data_exposed`가 있을 때 참이다. 거짓이면 직렬화에서 빠진다. 운영자 승인이 계획 digest에 묶이므로, `Plan`에 칸을 더할 때는 비어 있을 때 빠지게 해서 표식 확정 계획의 digest가 바뀌지 않게 한다.

## 3. 예산 (§21-5)
- 조치당 대상 요청 **최대 10건**(`MaxRequestsPerItem`).
  - 계정당 CSRF 준비 GET + 로그인 POST
  - 신원 확인 2
  - A·B 조회 2
  - B 거부 뒤 신원 재확인 1
  - 인증 없이 열림 계획이면 세션 없는 조회 1
- 로그인은 실행에 한 번이다. 조치가 하나면 실행기는 최대 9건(인증 없이 열림 계획이면 10건)을 보낸다. 인증 없이 열림 계획은 상한 여유가 0건이다. 상한은 10건 그대로 둔다(이동찬 리뷰 2026-12-09, #1232: 11건으로 올리면 계획 상한·저장 검사·예약 시간·E② 권한 결속이 같이 바뀌고 이미 요청된 계획이 걸림). 로그인을 뺀 6건이면 고쳐짐까지 가는지는 시험 `TestRemediationFollowupAnonymousOpenFixedWithinLoginFreeBudget`이 본다. 넘치면 E②가 보내지 않고 `budget_exhausted`(확인 못 함)다(시험 `TestRemediationFollowupAnonymousOpenBudgetExhausted`). 무세션 대조 요청은 보내지 않는다.
- 실행당 조치 **최대 8개**(`MaxItemsPerRun`).
- 다시 보내기는 없다. 결과 불명이면 `result_unknown`이다.
- 요청당 시한은 E③ 확정 요청 시한과 같다.
- 실행 기한은 승인·lease 만료와 예약 시간 중 이른 값이다.
- 추가 모델 비용은 0이다.
- 이 예산은 E③ 확정 몫·진단 예산과 따로 예약한다. 모자라면 그 조치는 `budget_exhausted`이고 보내지 않는다.

## 4. ④ 판정 — `followup.Judge(Plan, Evidence) Result`
`Evidence`는 ①·③이 E② 관찰·감사에서 채운다. 응답 본문과 표식 원문은 없다.

| 칸 | 채우는 쪽 | 뜻 |
|---|---|---|
| `BudgetExhausted` | ① | 이 조치 몫이 모자라 (일부를) 보내지 않음. 조회는 E② 영수증 사유 `budget_exhausted`·`attempt_limit`, 로그인은 학습 로그인 사유 `budget_exhausted`일 때 참 |
| `OwnerLogin`, `CrossLogin` | ③ | `ok`, `method_unverified`(검증된 방법 없음, 보내지 않음), `failed`(실패·결과 불명·연속 실패 상한) |
| `OwnerIdentity`, `CrossIdentity`, `CrossRecheck` | ③ | 신원 확인 GET의 송신 사실과 `Matches`(응답 신원이 그 계정과 같음). `CrossRecheck`는 B 조회가 거부된 뒤 B 세션으로 다시 한 확인 |
| `Owner`, `Cross` | ① | 조회 GET의 송신 사실, `Normal`, `FieldPresent`, `FieldDigest`. 읽기 기반 계획이면 `OwnerMatches`(응답의 소유자 칸 값이 소유 계정 신원 값과 같음)도 채운다 |
| `Anonymous` | ① | 인증 없이 열림 계획에서만. 같은 조회 GET을 자격 헤더 없이 보낸 사실(칸은 `Owner`와 같음). E② 프로그램 호출 `followup_anonymous_read`로 보내고, E②는 자격 헤더가 있거나 등록 계정으로 귀속되면 보내지 않는다. 그 밖의 계획에서는 없음(근거 digest 바이트 그대로) |

송신 사실(`Step`) 칸은 `Sent`, `Unknown`, `AuditComplete`, `ResponseComplete`, `Truncated`, `Status`다. 쓸 수 없는 송신은 다음 순서로 사유가 정해진다.
1. 결과 불명 → `result_unknown`
2. 미송신 → `request_not_sent`
3. 감사 누락 → `audit_incomplete`
4. 잘림 → `response_truncated`
5. 응답 미완료·5xx → `target_error`

`Normal`과 `FieldDigest`는 E②가 E③ 조회와 같은 규칙(`e2proxy` `inspectRead`)으로 정한다.
- `Normal`
  - 예: 2xx·JSON이고, 선언 `status_path`가 있으면 그 값이 `normal_value`일 때
  - 아니오: 2xx가 아니거나 상태 값이 다를 때
  - 모름: JSON이 아니거나 상태 칸이 없을 때
- `FieldDigest`: 응답 `data_path` 아래 표식 칸(문자열) 값의 실행 키 digest. 값은 메모리에서만 다룬다(§21-3).
- 읽기 기반 계획(`e2proxy.InspectFollowupObjectRead`, E③ 객체 조회와 같은 규칙):
  - `FieldDigest`는 선언한 소유자 전용 칸 값들의 실행 키 digest다. 칸이 없거나 비었거나 객체 ID를 되돌린 값이면 `FieldPresent`가 거짓이다.
  - `OwnerMatches`는 응답 소유자 칸 값의 digest가 소유 계정 신원 확인 값의 digest와 같을 때 참이다.
  - 배열 응답 종류는 ID가 같은 원소가 정확히 하나일 때만 그 원소로 비교한다.
  - 오류 봉투 응답은 `Normal` 아니오다.

판정 규칙(`Result.rule_version` = `remediation-followup-program/v1`):
- **`fixed`/`cross_read_denied`** — 아래가 모두 참일 때다.
  - A·B 로그인 `ok`, 신원 확인 통과
  - A 조회가 2xx·`Normal` 예·표식 칸 있음
  - B 조회가 401·403·404
  - 그 뒤 B 세션 신원 재확인 통과
- **`reproduced`/`cross_read_exposed`** — B 조회가 2xx·`Normal` 예이고 표식 칸 digest가 A와 같을 때다.
- 나머지는 **`inconclusive`**다. 실패를 정상으로 올리지 않는다.
  - A 조회 404·410 → `object_missing`
  - A 조회가 2xx가 아니거나 `Normal` 아니오 → `owner_read_failed`
  - A 응답에서 비교할 칸이 없거나 `Normal` 모름 → `protected_data_uncomparable`
  - B가 거부도 노출도 아님(다른 내용 200, 3xx, 400 등) → `cross_response_ambiguous`
  - B 거부 뒤 재확인이 없거나 실패 → `account_identity_unverified`, 또는 재확인 송신 사유
- 401·403·404 하나만으로는 `fixed`가 아니다.

읽기 기반 계획은 같은 뼈대에서 "표식 칸 있음"을 "소유자 칸이 소유 계정이고 소유자 전용 칸을 읽음"으로 바꿔 읽는다.
- **`fixed`**: 소유 계정 조회가 여전히 성공하고(2xx·`Normal` 예·`OwnerMatches`·소유자 전용 칸 읽음), 교차 계정 조회가 401·403·404이고, 그 뒤 교차 세션 신원 재확인이 통과했을 때만이다.
- **`reproduced`**: 교차 계정 조회가 2xx·`Normal` 예이고, 소유자 칸이 소유 계정이며 소유자 전용 칸 digest가 소유 계정이 읽은 것과 같을 때다.
- **소유 계정 조회가 실패하면 확인 못 함이다. 고쳐짐이 아니다.** 404·410은 `object_missing`, 그 밖의 실패는 `owner_read_failed`, 소유자 칸·소유자 전용 칸을 읽지 못했거나 소유자 칸이 소유 계정이 아니면 `protected_data_uncomparable`이다.
- 실행 틀은 소유 계정 조회가 위 조건을 채운 뒤에만 교차 계정 조회를 보낸다.

인증 없이 열림 계획(`AnonymousRead`, 결정안 §3-6)은 소유 계정 조회 뒤 세션 없는 조회를 먼저 보고, 막혔을 때만 교차 계정으로 간다.
- 소유 계정 조회가 실패하면 위와 같은 확인 못 함이다. 세션 없는 조회도 교차 조회도 보내지 않는다.
- **`reproduced`/`anonymous_read_exposed`**: 세션 없는 조회가 2xx·`Normal` 예이고 소유자 칸이 소유 계정이며 소유자 전용 칸 digest가 소유 계정이 읽은 것과 같을 때다. 교차 조회는 보내지 않는다.
- 세션 없는 조회가 401·403·404면 교차 계정 조회로 간다.
  - **`reproduced`/`cross_read_exposed_after_anonymous_denied`**: 교차 계정 조회가 위 읽기 기반 재현 조건을 채울 때다. 인증 없는 접근만 막히고 객체 수준 권한 위반은 남은 것이라 고쳐짐이 아니다.
  - **`fixed`/`cross_read_denied`**: 교차 계정 조회도 막히고 재확인이 통과했을 때다(읽기 기반과 같은 조건).
- 세션 없는 조회가 거부도 노출도 아니면(공개용 요약, 다른 값, 소유자 칸 다름, 3xx 등) `anonymous_response_ambiguous`(확인 못 함)다. 송신 사유(미송신·감사 누락·5xx 등)는 위 순서 그대로다.
- 읽기 기반이 아닌 계획에 `AnonymousRead`가 있으면 판정하지 않는다(`original_request_unavailable`).

확인 못 함 사유 19개는 `followup.InconclusiveReasons`에, 재현됨 사유 셋은 `followup.ReproducedReasons`에 있다(결과 저장 검사·DB 결과 표 CHECK와 같은 목록, 시험 `TestRemediationFollowupResultCheckMatchesReasons`).
- 계획 거절에서만 나오는 `object_id_not_supported`는 `followup.PlanReasons`(위 19개 + 계획 전용 사유)에만 있다. 계획이 거절되면 실행도 결과 저장도 없으므로 결과 사유 목록에는 넣지 않는다.
- 계획 거절은 사유와 함께 거절한 검사 이름(`followup.PlanSteps`·준비 서비스의 원본 읽기·계획 단계 이름)을 준비 서비스 로그에 `[이행점검] 요청 N 계획 거절: 사유 …, 검사 …`로 남긴다. 같은 사유를 내는 검사가 여럿이라 로그로 어느 검사인지 가른다. 검사 이름은 API·결과 이력에 나가지 않는다.
- `original_not_read_only`는 ①이 재현 조건이 모호할 때 쓴다(이동찬 §21 답).
- 화면·보고서 문구 표는 윤재상·이경준 몫이다(§21-4). 서버는 결과·사유 코드·출처(`program`)·규칙 판·실행 참조·E② 호출 참조만 넘긴다.

## 5. 수용 순서 (§21-6, VAmPI)
1. `vulnerable=1` 회차에서 E③가 책 BOLA를 CONFIRMED로 판정한다.
2. 조치를 저장한다.
3. 같은 DB·계정을 유지한 채 `vulnerable=0`으로 바꾼다.
4. 후속 실행을 한다. 기대 결과는 `fixed`다.

- `vulnerable` 값을 바꿀 때 컨테이너를 새로 만들면 sqlite DB가 초기화된다. 그러면 `object_missing`이 된다. 그래서 DB를 볼륨에 두고, `/createdb`·계정 재가입을 하지 않는다(러너 준비 조건).
- 원래 계정 자격 판도 그대로여야 한다. 바뀌면 `account_changed`다.

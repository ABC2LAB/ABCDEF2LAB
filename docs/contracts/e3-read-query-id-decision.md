# E③ 조회 쿼리 ID 결정안 (crAPI 정비 보고서)

상태: 결정됨(#1057), 안 1 구현됨(서버·E②·웹 파서 한 PR). 화면 입력 칸·실제 crAPI 응답 모양 확인(§6)은 남았다. 리뷰: 이동찬(E② 쪽 변경 포함).

근거: 2026-12-01 실제 회차에서 crAPI의 확정 단계가 `declaration_missing`으로 꺼졌다. 대상 구조로 보면 crAPI의 소유자 전용 자원 가운데 표식 텍스트 칸이 있고 시험 계정이 직접 만들 수 있는 것은 정비 보고서뿐이다(주문은 숫자 칸만 있고, 차량은 이미 있는 객체이며, 커뮤니티 글은 공유 자원이다, §7). 그런데 정비 보고서 조회(`GET /workshop/api/mechanic/mechanic_report?report_id=…`)는 객체 ID가 쿼리에 있어서 지금 선언 형식으로는 저장할 수 없다([2단계 대상](../evaluation/phase2-targets.md) §0.3·§2). 선언 대상은 대상 구조로만 고른다. 알려진 취약점 목록은 사람이 결과를 읽을 때만 본다([2단계 대상](../evaluation/phase2-targets.md) §0.1). 이 문서는 그 조회 하나를 선언으로 확정할 수 있게 하는 **최소 확장**만 정한다.

## 1. 지금 쿼리를 막는 곳

| 곳 | 지금 규칙 |
|---|---|
| `e3contract/declaration.go` `validPathShape` | 경로에 `?`·`#`·공백이 있으면 거부 |
| `e3contract/declaration.go` `readTemplate` | `read.path_template`은 `{id}` 경로 조각이 정확히 하나 |
| `e2proxy/execution.go` `validE3RulePath` | 목적 규칙 경로에 `?`·`#`·`%`가 있으면 거부, 조회는 `{id}` 조각 하나 |
| `e2proxy/execution.go` `matchPurposeLocked` | 목적 규칙(확정 단계 요청)은 쿼리가 있으면 맞지 않음 |
| `e2proxy/execution.go` `matchE3ReadPath` | 경로 조각 단위로 틀과 대조, `{id}` 자리만 바뀜 |
| `e2proxy/e3_read_send.go` `SendE3Read` | `{id}`를 `url.PathEscape(id)`로 채움, 규칙은 경로 틀 정확 일치로 찾음 |
| `e2proxy/execution.go` `e3InWorkerScope` | 조회 틀은 `/{id}` 앞 고정 접두 전체가 Worker 승인 규칙에 덮여야 함 |
| `e2proxy/execution.go` 정책 컴파일(제외 경로 대조) | 조회 틀의 `{id}`를 `?`로 바꿔 제외 패턴과 대조 |
| `cmd/first-controlled-diagnosis/product_declarations.go` | 저장 때 `{id}`를 자리표시 값으로 바꿔 승인 범위 안인지 확인 |
| `cmd/first-controlled-diagnosis/product_e3_policy_rules.go` | 선언으로 목적 규칙(`e3-<i>-read`)을 만들고 Worker 규칙이 덮는지 확인 |
| `e3contract/run.go` `pathPatternMatches` | 모델 후보(GET 경로 모양)와 조회 틀을 조각 단위로 대조 |
| `web/src/workbench/live/declaration.ts` | 읽기 칸을 정확한 키 목록(`path_template`·`data_path`, 선택 `status_path`·`normal_value`)으로 검사, 입력 검사도 `{id}` 조각 하나 |

리셋 게이트의 지난 표식 잔존 점검(E² 조회)은 아직 없다(`product_declaration_freeze.go`, 결정 §6.1 (b)). 생기면 아래 규칙을 그대로 따른다.

## 2. 안

### 안 1. 새 선택 칸 `read.id_query` (추천)

- `read.id_query`는 쿼리 키 이름 하나다. 있으면 `read.path_template`은 `{id}` 없는 고정 경로이고, 객체 ID는 그 키의 값으로만 간다.
- 실제 조회는 `<path_template>?<id_query>=<QueryEscape(id)>` 한 모양뿐이다. 다른 쿼리 칸은 두지 않는다.
- 없으면 지금과 같다(`{id}` 경로 조각 하나).

### 안 2. 경로 틀에 쿼리 틀 허용 (`/x?report_id={id}`)

- 칸은 늘지 않는다. 대신 위 표에서 `?`를 거부하거나 경로를 조각으로 대조하는 검사가 모두 경로와 쿼리를 나눠 읽어야 한다.
- 틀 안의 고정 쿼리 칸·여러 값·순서·인코딩을 어디까지 받을지 새로 정해야 한다.
- 경로만 보는 승인 범위·제외 패턴 검사에 쿼리가 섞여 들어갈 여지가 생긴다.

### 안 3. ID 위치 일반화 (`read.id_in: path|query` + `read.id_name`)

- 안 1과 같은 동작에 칸이 하나 더 있다. 헤더·본문 등 다른 위치는 지금 필요가 없어 일반화할 근거가 없다.

### 고른 것

안 1을 고른다.

- 경로 검사(`validPathShape`·`plainPath`)를 그대로 쓰고, 쿼리는 칸 하나로 분리된다.
- 새 칸이 없으면 정본 바이트가 지금과 같다.
- 쿼리 모양이 하나로 고정돼 E②의 일치 규칙이 정확 비교로 끝난다.

안 2는 고칠 곳과 정할 규칙이 많고, 안 3은 쓰지 않을 일반화다.

## 3. 안 1 세부

### 3.1 선언(`e3contract`)

- `ReadSpec`에 ``IDQuery string `json:"id_query,omitempty"` `` 칸을 더한다. 없으면 정본 바이트는 칸을 넣기 전과 같다(`id_field`와 같은 방식).
- `Validate`
  - `id_query`가 있으면 `path_template`은 `plainPath`(`{id}` 없음)여야 한다. 없으면 지금처럼 `readTemplate`.
  - 키 이름은 `[A-Za-z0-9_.-]{1,64}`다. 인코딩이 필요 없는 이름만 받는다.
  - 실패는 `invalid_declaration`, 칸 `read.id_query` 또는 `read.path_template`이다.
- 자격 모양 검사(`CredentialField`)에 `read.id_query`를 넣는다.
- 크기 상한은 그대로다(키 64바이트는 선언 인코딩 상한 안).
- `id_query`는 객체 ID 출처(`create.id_path`·`create.id_field`)와 독립이다. 둘 중 어느 것으로 얻은 ID든 같은 방식으로 넣는다.

### 3.2 저장 검사(제품)

- 승인 범위 확인은 `id_query`면 `path_template`을 그대로(자리표시 없이) 본다.
- 목적 규칙을 만들 때 조회 규칙에 쿼리 키를 싣는다. 예: `server.E2HTTPFileRule`과 E② 컴파일 규칙에 `IDQuery` 칸.
- Worker 규칙이 덮는지 볼 때는 "그 경로에 쿼리가 붙어도 허용하는 규칙"인지 본다. 접두 규칙은 쿼리를 허용하고, 정확 규칙은 가변 ID 쿼리를 덮지 못한다.

### 3.3 E②

- 규칙 컴파일(`validE3RulePath`): 조회 규칙에 `IDQuery`가 있으면 경로의 `{id}` 조각은 0개, 없으면 지금처럼 1개다. 키 이름은 3.1과 같은 모양이다.
- 송신(`SendE3Read`)
  - `IDQuery`면 `RawQuery`를 `<키>=<url.QueryEscape(id)>`로 만든다.
  - 경로는 틀 그대로다.
  - ID 검사는 지금과 같다. 비어 있지 않고, 생성 관찰의 digest와 맞아야 한다.
  - 표식이 URL에 들어가면 거부하는 검사도 지금과 같다.
- 일치(`matchPurposeLocked`)
  - 조회 목적에서 `IDQuery` 규칙이면 경로가 틀과 정확히 같아야 한다. `RawQuery`는 정확히 `<키>=<값>` 하나여야 한다(`&` 없음, 값이 비어 있지 않음, `ForceQuery` 거짓, 조각 없음).
  - 값을 풀어 다시 `QueryEscape`한 것이 원문과 같아야 한다. 같은 값을 다르게 인코딩한 요청은 맞지 않는다.
  - 그 밖의 쿼리가 붙은 목적 요청은 지금처럼 맞지 않는다.
- 범위·제외
  - `e3InWorkerScope`는 고정 경로 전체를 본다.
  - 제외 패턴은 지금처럼 경로만 대조한다. 쿼리 ID 조회의 경로는 고정이라 `?` 치환이 필요 없다.
- 기록: v3 이벤트·영수증·공유 로그에는 지금처럼 URL 원문·객체 ID 원문을 넣지 않는다([v3 계약](e3-e2-v3-journal-contract.md) §2.2). 쿼리 값도 같고, 남기는 것은 규칙 참조와 `object_id_digest`뿐이다.

### 3.4 확정 단계·후보 연결

- 조회 요청 칸은 그대로다(`ReadRequest`, ID는 생성 관찰 참조로 E²가 채움).
- 모델 후보 연결(`run.go` `linkCandidates`·`pathPatternMatches`, [인터페이스](e3-product-confirmation-interface.md) §9): 경로만으로 잇지 않는다(이동찬 리뷰 P2).
  - 지금 후보(`e3contract.Candidate`)는 `Method`·`PathPattern`뿐이고 쿼리가 없다. `id_query` 종류의 고정 경로와 경로만 맞추면, 같은 경로에 `report_id`가 없거나 다른 쿼리 키만 있는 후보에도 CONFIRMED 판정이 붙는다.
  - 그래서 후보에 검증된 쿼리 **키 이름** 근거를 더한다(`QueryKeys`, 키 이름만·정렬·값 없음). 출처는 그 후보 시도의 E② 관찰이 실제로 보낸 요청의 쿼리 키다. 모델이 적은 글은 출처가 아니다.
  - `id_query` 종류는 GET이고, 경로가 `path_template`(고정 경로)과 정확히 같고, 키 근거에 `id_query` 키가 있을 때만 잇는다. 다른 키가 같이 있어도 된다(대상이 붙이는 다른 쿼리).
  - 키 근거가 없거나(`QueryKeys` 비어 있음, 관찰 없음, 옛 후보) `id_query` 키가 없으면 `link_none`이다. 이어지지 않은 후보는 지금처럼 `suspected`이고 판정에 그 후보 참조가 들어가지 않는다.
  - 경로 `{id}` 종류(지금 선언)는 지금 규칙 그대로다. 쿼리 키 근거를 보지 않는다.
  - 키 근거는 E② 관찰 칸(`HTTPObservation`)에 쿼리 키 이름 목록이 없으면 새로 더해야 한다(값·digest 아님, 키 이름만). 이 칸을 더하는 것도 E② 변경이라 같은 구현 PR에서 이동찬님 리뷰를 받는다.
- 리셋 게이트 잔존 점검이 생기면 같은 송신 규칙(쿼리 ID)을 쓴다.

### 3.5 화면

- 웹 파서(`declaration.ts`)는 읽기 칸을 정확한 키 목록으로 검사한다. 그래서 서버만 먼저 `id_query`를 내보내면 화면이 그 선언을 깨진 응답으로 잠근다.
- 그래서 구현은 서버(선언 타입·검사·정본·저장 검사·목적 규칙·E② 송신·일치)와 웹 파서(`READ_KEYS` 선택 칸, `draftFromStored`·`toRequestBody` 보존, 입력 검사 "경로 `{id}` 하나 또는 `id_query` + `{id}` 없는 경로")를 **한 PR**에 넣는다([인터페이스](e3-product-confirmation-interface.md) §3 `id_field`와 같은 배포 순서).
- 입력 칸("ID 위치: 경로 조각 / 쿼리 칸"과 키 이름)은 화면 담당이 뒤이어 붙인다.

## 4. crAPI 정비 보고서 선언 예시 (구조만, 값 없음)

| 칸 | 내용 |
|---|---|
| `identity.path` | `GET /identity/api/v2/user/dashboard` |
| `identity.subject_id_path` | 응답의 사용자 식별자 칸(구현 전 확인) |
| `owner_account_label`·`cross_account_label` | A = `crapi_a`, B = `crapi_b` |
| `accounts_same_privilege` | 참(둘 다 일반 가입 계정) |
| `types[0].type` | `mechanic_report` |
| `types[0].sharing` | `owner_only` |
| `types[0].owner_only_fields` | `problem_details`(조회 응답 데이터 기준 칸 경로, 구현 전 확인) |
| `types[0].create` | `POST /workshop/api/merchant/contact_mechanic`, `json` |
| `types[0].create.body_template` | 칸 이름: `mechanic_code`·`mechanic_api`·`number_of_repeats`·`repeat_request_if_failed`·`vin`(값은 운영자 입력) |
| `types[0].create.marker_field` | `problem_details` |
| `types[0].create.id_path` | 생성 응답 속 보고서 ID 위치(구현 전 확인) |
| `types[0].read.path_template` | `/workshop/api/mechanic/mechanic_report` |
| `types[0].read.id_query` | `report_id` |
| `types[0].read.data_path` | 보고서 데이터 위치(구현 전 확인) |

## 5. 준비 조건과 위험

- **A 계정의 차량.** 정비 요청 생성에는 A 계정이 가진 차량의 VIN이 필요하다. crAPI는 가입 메일로 VIN·PIN을 주고 사용자가 차량을 추가한다. 회차 준비에서 A 계정에 차량을 하나 추가해 둔다(운영자·러너 몫). VIN은 자격이 아니지만 A 계정 값이라, 본문 틀이 A 계정에 묶인다.
- **대상 안 서버 요청.** 정비 요청 생성은 crAPI 서버가 본문의 `mechanic_api` 주소로 요청을 보내게 한다.
  - 본문 틀은 운영자가 정하고 동결본에 묶인다. 모델이 바꾸지 않는다.
  - E②는 대상 안 서버 사이의 이 요청을 보지 못한다. 그래서 그 주소는 crAPI가 정상 흐름에서 쓰는 자기 정비 접수 주소로만 둔다(승인 대상 밖 주소 금지).
  - 반복 칸은 최소(한 번, 다시 보내기 없음)로 둔다.
  - 선언 입력 안내와 러너 준비 절차에 적는다.
- **쓰기.** 생성은 쓰기라 지금처럼 쓰기 동의·쓰기 기록(기록하고 나서 보냄)·리셋 확인 게이트를 따른다.

## 6. 구현 전 확인 (러너, 실제 대상 한 번)

회차 기록에는 정적 경로 목록만 있고 응답 모양은 없다. 구현 PR 전에 실제 crAPI에서 아래를 확인한다(값은 남기지 않고 칸 경로만).

- [ ] 신원 응답(`/identity/api/v2/user/dashboard`)의 사용자 식별자 칸 경로
- [ ] 정비 요청 생성 응답의 보고서 ID 칸 경로, ID가 단일 값인지
- [ ] 정비 보고서 조회 응답에서 `problem_details`의 위치(데이터 위치), A 소유 보고서를 B가 조회할 때 상태 코드
- [ ] 차량 없는 계정의 정비 요청이 거부되는지(준비 조건 확인)

## 7. 범위 밖

- 차량 위치(`GET /identity/api/v2/vehicle/{id}/location`): 만들어서 표식을 넣는 방식이 아니라 '이미 있는 객체' 판정이 필요하다. 나중에 따로 정한다.
- NodeGoat: HTML 응답이고 신원 JSON이 없다. `declaration_missing` 그대로다.
- crAPI 주문: 표식을 넣을 텍스트 칸이 없다.
- 공유 종류(커뮤니티 글): 확정 대상이 아니다.

## 8. 결정할 것

1. 안 1(`read.id_query`)을 쓴다.
2. 쿼리 모양은 정확히 `<키>=<QueryEscape(id)>` 하나다. 고정 쿼리 칸 추가는 받지 않는다.
3. 서버와 웹 파서를 한 PR에 넣는다.
4. 정비 요청 본문 틀 안내: `mechanic_api`는 대상 자기 주소, 반복 최소.
5. 구현 전 §6 확인을 러너가 한다.
6. `id_query` 종류의 후보 연결은 경로와 검증된 쿼리 키 근거(`id_query` 키 있음)가 함께 맞을 때만 한다. 근거가 없으면 `link_none`이다(§3.4, 이동찬 리뷰 P2). 구현 PR의 회귀 시험 조건은 다음과 같다.
   - `report_id`만 있는 후보: 연결된다.
   - `report_id`와 다른 키가 같이 있는 후보: 연결된다.
   - 쿼리 없는 후보: `link_none`.
   - 다른 키만 있는 후보: `link_none`.
   - 키 근거가 없는 옛 후보: `link_none`.
   - 경로 `{id}` 종류의 지금 연결: 그대로다.
   - 연결되지 않은 후보: CONFIRMED가 붙지 않는다(`suspected`).

## 9. 구현 메모

안 1 구현에서 정한 세부다(결정 §3·§8을 바꾸지 않는다).

- **E② 규칙.** 조회 목적 규칙에만 `IDQuery`를 둔다(`e2proxy.Rule.IDQuery`, 실행 정책 `rules[].id_query`). 다른 규칙에 붙으면 정책 전체가 거부된다. 정책 지문에는 키가 있을 때만 `id_query`와 `path_match: exact_path_id_query_v1`이 들어가고, 키가 없는 규칙의 지문은 그대로다.
- **일치.** 쿼리 ID 규칙은 경로가 고정 경로와 같고, 조각이 없고, 쿼리가 정확히 `<키>=<값>` 하나이고, 값을 풀어 `url.QueryEscape`로 다시 만든 것이 원문과 같을 때만 맞는다. 키 이름은 인코딩하지 않은 글자 그대로 같아야 한다. 경로 `{id}` 규칙과 다른 목적은 지금처럼 쿼리가 있으면 맞지 않는다.
- **Worker 범위.** 쿼리 ID 조회는 고정 경로 전체를 덮는 접두 Worker 규칙이 있어야 한다. 정확 규칙(쿼리 고정 포함)은 덮지 못한다. 제품 목적 규칙 발급도 같은 규칙으로 보고, 덮지 못하면 확정 몫만 닫는다. 저장 검사는 고정 경로를 자리표시 없이 대상 승인 경로와 대조한다.
- **쿼리 키 근거.** E② 관찰(`HTTPObservation`)에 `request_query_keys`를 더했다. 실제로 보낸 요청에서 `&`로 나눈 키를 한 번 풀고, 선언 키 모양인 이름만 오름차순·중복 없이 16개까지 싣는다. 우리 제어 비밀·E③ 표식이 든 이름은 뺀다. 값과 digest는 싣지 않는다. 확정 단계 후보(`e3contract.Candidate.QueryKeys`)는 같은 모양이어야 근거로 본다. #1065의 `request_path`·`request_path_digest`와 이름이 겹치지 않는다. 쿼리 값은 표시 전용 요청 대상 원문(`request_target`, 2026-12-05)에만 실리고 후보 연결 근거로 쓰지 않는다.
- **보고서 투영.** `request_query_keys`는 보고서 후보 근거에서 빼지 않는다. 이름만 있고 값·객체 ID가 없으며, 제어 비밀·표식 검사를 거친다(절대규칙 2: 제품 기록은 대상 값을 가리지 않는다). #1132 이후 `request_path`도 보고서 후보 근거에서 지우지 않는다.
- **아직 없는 것.** 제품은 확정 단계에 모델 후보를 넘기지 않는다(`Input.Candidates` 비어 있음). 그래서 실제 회차에서 후보 연결은 아직 일어나지 않고, 연결 규칙은 계약 시험으로만 확인했다. 화면 입력 칸(경준)과 §6 실제 crAPI 응답 모양 확인도 남았다.

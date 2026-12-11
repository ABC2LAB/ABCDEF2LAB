# 다중 시험 계정 탐색·접근통제 진단 계약 (v1, 초안)

상태: **초안(이동찬 작성, 최민준 리뷰 요청)**. 이 문서는 운영자가 등록한 시험 계정의 역할에 따라 탐색·진단 범위를 넓히는 경계만
정한다. E②(전송 통제) 실행 허용, E③ 수평 판정 조건, 로그인 시도 계약([모델 로그인 시도 기록](model-login-attempts.md))은
바꾸지 않는다. 역할은 새 전송 권한이 아니다.

## 1. 범위와 지금 구현

| 입력 계정 | 목표 범위 | 이 판(v1)에서 실제로 되는 것 |
|---|---|---|
| 없음 | 공개 화면·기능 | 그대로(지침 바이트 불변) |
| 일반 A·B(member) | + 회원 전용 + 수평(BOLA·IDOR) | 역할 진술·계정별 탐색 범위 기록, Worker 역할 안내, E③ 수평 확정(기존)과 역할 가드 |
| 관리자 + A·B | + 관리자 전용 + 수직(BFLA) | 관리자 역할 진술·탐색 안내, BFLA 순수 판정기(§5). **확정 단계 송신 연결은 사용자 선택형 후속 검토로 구현(§5-3)** |

구현 위치(요약): 역할 진술 `diagnosisprep.ValidAccountRole`·`productTargetRegistry.setAccountRole`, 결속
`server.E2HTTPFileAuthAccount.Role`, 지침 `agent.e2HTTPAccountRoles`·`agent.explorationAccountCoverage`, 탐색 경계 집계
`exploreboundary.Session.AccountCoverage`(제어 `account_coverage`), 요약 `login-summary.json` v2, E③ 가드
`e3contract.horizontalRolesConflict`, BFLA 판정 `oracle.EvaluateVertical`.

## 2. 계정 역할 (운영자 진술)

- 값은 `member`(대상 서비스 일반 회원)·`admin`(대상 서비스 관리자, 상위 권한) 둘이다. 진술이 없으면 역할을 모른다.
- **운영자 진술만 역할이 된다.** 라벨·아이디·화면 이름·응답 차이·모델 추정으로 역할을 정하지 않는다. `admin`이 든 라벨도 진술이
  없으면 역할이 없다.
- **칸 등록이 진술이다(사용자 결정 D2, 2026-12-01).** 화면의 일반 회원 A·B 칸에 자격을 저장하면 `member`, 관리자 칸(선택)에 저장하면
  `admin`이 그 자격 판에 진술된다. A·B는 같은 권한 등급의 일반 회원이라는 제품 입력 계약이며, 소속·직급·세부 역할은 묻지 않는다.
- 선언이 없으면 등록 순서로 A·B를 고르되, 관리자 진술 계정(재확인 대기 포함)은 C에 두고 A·B 자동 배치에서 뺀다. 선언의 소유·교차
  라벨이 바뀌면 남은 자격 입력을 비운다. 손대지 않은 계정은 역할을 자동 진술하지 않으며, 재확인 대기 계정도 자격을 해당 칸에 다시 넣는다.
- 같은 대상에서 `member`로 진술한 계정들은 운영자가 **같은 권한 수준의 일반 회원**라고 확인한 것이다. 수평 확정은 지금처럼
  E③ 선언의 `accounts_same_privilege`도 필요하다(둘 다 운영자 확인이고, 어긋나면 끈다 §4).
- API(기존 계정 경로 재사용, 새 입력 칸은 역할 하나):
  - `PUT /api/product/targets/{id}/accounts/{label}/role` `{"role":"member"|"admin"}`
  - `DELETE /api/product/targets/{id}/accounts/{label}/role`
  - 목록·변경 응답 `ProductAccount`에 `role`·`role_stated_by`·`role_stated_at`(진술이 없으면 칸 없음).
- 대상 계정 저널 줄 `role`·`role_clear`(주체·시각·대상 판). `role` 줄은 그 진술이 가리키는 자격 판(`credential_sha256`)을 같이
  남긴다. 재생은 역할 값이 그 줄에만 있고 진술할 수 있는 값이며, 가리키는 자격 판이 그 시점 저장 자격과 같을 때만 받는다.
- **결속**: 실행 시작 때 역할을 실행 정책(`auth.accounts[].role`, 운영자 승인 해시에 묶임)에 동결한다. 진행 중 회차는 동결한
  역할을 쓰고, 진술을 바꾸면 다음 회차부터다. 역할 진술은 자격·결속 사본을 바꾸지 않으므로 진행 중 실행을 멈추지 않는다. 다만
  확정 단계는 결속 뒤 그 계정의 역할 진술이 바뀌었으면(진술·변경·철회·재확인 필요) 결속 역할을 믿지 않고 재확인 필요로 본다(§2-1).
  진술이 없는 결속의 정책 JSON·결속 요약 digest는 이 판 전과 같다.

### 2-1. 역할과 자격 판(신원) 결속

역할은 라벨이 아니라 **진술 때 저장돼 있던 자격(그 아이디의 신원)**에 대한 진술이다. 같은 라벨에 다른 신원의 자격을 넣었을 때
예전 진술이 새 신원으로 넘어가면 일반 회원 자리에 관리자가 들어가도 `member`가 남아 수평 확정이 거짓 CONFIRMED를 낼 수 있다.

- 역할 진술은 저장 자격이 있을 때만 받는다(`409 account_credential_required`). 보호 파일이 저널 해시와 어긋나도 같다.
- 자격을 다시 쓰거나(`credential`) 철회하면(`credential_clear`, 예전 `unmark` 재생 포함) 그 계정의 진술은 **재확인 필요**가 된다:
  `role`은 비고, 응답에 `role_reconfirm_required: true`·`previous_role`(무효가 된 값, 다시 물을 때 보여 주는 용도)이 붙는다.
- **같은 아이디의 비밀번호만 바꿔도 재확인한다.** 보호 파일 해시는 쓸 때마다 새 난수가 섞여(흔한 아이디·비밀번호 대조 방지)
  저널로는 같은 신원의 비밀번호 변경과 다른 신원으로의 교체를 가릴 수 없고, 아이디가 같다는 이유로 역할을 이어 주는 것도
  추론이라 하지 않는다. 기존 결속 계약도 자격 해시가 바뀌면 결속이 바뀐 것으로 본다(진행 중 실행은 `account_binding_changed`로
  새 송신을 멈춤).
- 재확인 필요는 재진술(`PUT …/role`)이나 철회(`DELETE …/role`)로만 풀린다. 진술한 적이 없는 계정은 자격을 바꿔도 진술 없음 그대로다.
- 재확인 필요 계정은 결속에 `auth.accounts[].role_reconfirm_required: true`(역할 칸 없음)로 실린다. 확정 단계는 이 계정이 낀
  수평 비교를 진술 없음(선언의 `accounts_same_privilege`)으로 되돌리지 않고 `disabled / accounts_privilege_unconfirmed`로 끈다
  (`e3contract.AccountRoleReconfirm`). 거짓이면 칸이 없어 기존 결속 바이트가 그대로다. 모델 지침에는 역할 꼬리표가 붙지 않는다.
- 결속은 자격 해시·역할 상태를 같은 잠금 안에서 읽고, 결속 사본을 만들 때 자격 해시를 다시 대조하므로 "진술 → 자격 교체 →
  실행 시작" 경합에서 교체 전 자격에 교체 뒤 상태(또는 그 반대)가 섞인 결속은 나오지 않는다.
- 역할 진술이 있는 결속은 저널 재생으로 복원되는 역할 진술 판(`role_revision`)도 싣는다. 같은 역할 재진술이나
  A→B→A 변경도 현재 판과 결속 판이 다르면 확정 단계에서 재확인 필요로 본다. 진술이 없으면 이 칸을 싣지 않는다.
- 대상 판: 대상은 승인(`pending→approved`)과 철회에서만 판이 오르고 origin은 바뀌지 않는다. 승인으로 판이 올라도 같은 origin의 같은
  자격이라 진술은 유지한다. 철회된 대상은 진술·결속 모두 받지 않는다.
- 이미 끝난 회차의 동결 정책·판정은 바꾸지 않는다(저장 보고서는 그 회차 결속의 역할·재확인 표시를 그대로 다시 연다).
- 남는 한계 → 결정 D5(§10): E③ 선언의 `owner_account_label`·`cross_account_label`·`accounts_same_privilege`는 라벨에 대한 운영자
  확인이라 자격 교체 뒤에도 남는다. 이 판(#1055)까지는 역할 진술이 없는 계정이 선언의 같은 등급 확인을 따른다. 사용자 선택형 후속
  검토 PR에서 수평 확정은 지금 자격 판에 진술된 `member`·`member`만 같은 등급으로 인정하고(선언 확인만으로는 진행하지 않음), 신원은
  그 실행이 다시 확인한다.
- 역할은 **전송 권한을 늘리지 않는다**: 승인 origin·경로·메서드·쓰기 승인·요청 승인·예산은 그대로다. JinDo 제품 관리자와 상관없다.
  관리자(`admin`) 진술은 오히려 좁힌다: 그 계정 세션으로 보내는 모델 쓰기는 E②가 막는다(`write_admin_session`,
  [session-origin-writes](session-origin-writes.md)).

### 2-2. 검증 전용 계정 (운영자 진술, BFLA D1 2026-12-09)

D1 방향(민준 12/09): 관리자 계정은 모델 입력 밖에서 검증에만 쓴다. 역할(§2)과 따로, 운영자가 계정 하나를 **검증 전용**으로 진술할 수 있다.

- **뜻**: 그 계정 자격을 모델이 받는 실행에 싣지 않는다. 최초 회차의 탐색·진단(결속 `runAccounts`), 선택 후보 모델 검증(원본 관찰의 계정
  참조 되돌림 `candidateAccount` → `learned_login_credential_unavailable`)에서 빠진다. 모델 없는 프로그램 실행인 접근통제 후속 검토(§5-3,
  selected-access-review §4·§5)와 이행점검(remediation-followup)은 그 계정까지 결속한다(`programRunAccounts`, 모델 요청 예산 0).
- **API**(본문 없음 또는 `{}`): `PUT /api/product/targets/{id}/accounts/{label}/verification-only`, `DELETE …/verification-only`.
  목록·변경 응답 `ProductAccount`에 `verification_only`·`verification_only_stated_by`·`verification_only_stated_at`(진술이 없으면 칸 없음).
- 대상 계정 저널 줄 `verification_only`·`verification_only_clear`(주체·시각·대상 판만, 역할·자격 해시·진술 해시 없음). 재생은 없는 계정의
  진술과 진술 없는 철회를 받지 않는다. 같은 진술을 다시 남기면 주체·시각이 바뀐다. 철회된 대상에는 남기지 않는다.
- **신원이 아니라 쓰임새 진술이라 자격 판에 묶지 않는다**(§2-1과 다름). 자격을 바꾸거나 다시 넣어도 검증 전용은 남는다 — 남지 않으면 자격을
  바꾸는 순간 그 계정이 모델 실행에 들어간다. 자격이 없는 계정도 먼저 진술할 수 있다(자격을 넣기 전에 막아 두는 순서).
- **결속**: 진술 자체는 결속 요약에 넣지 않는다. 같은 계정 집합이면 결속 이름이 같고, 검증 전용 계정이 있으면 모델 실행과 프로그램 실행의
  결속이 다른 디렉터리가 된다. 저장 보고서는 지금처럼 원본 요약으로 그 실행의 결속을 다시 찾는다.
- **진행 중 실행**: 진술·철회는 자격·결속 사본을 바꾸지 않아 진행 중 실행을 멈추지 않는다(역할처럼 결속 때 동결, 다음 결속부터 반영).
  결속 유효 확인(`accountsCurrent`)은 검증 전용을 포함한 집합으로 자격 해시만 본다.
  예외로 llm/v1 학습 로그인 재현은 송신 직전에 `candidateLearnedLoginCurrent` → `candidateAccount`를 다시 보므로,
  결속 뒤 검증 전용 진술이 생기면 그 자격의 다음 재현 송신은 멈출 수 있다.
- **역할과 함께 쓴다**: 관리자 칸 계정은 보통 `admin` + 검증 전용이다. 기능 수준 후속 검토의 관리자·일반 회원 선택(`verticalAccountLabels`)은
  검증 전용 여부와 상관없이 지금 자격 판의 역할 진술로 고른다.
- **로그인**: 검증 전용 계정은 모델이 로그인한 적이 없어 배운 로그인 방법(model-login-attempts §6-1)이 없다. 그래서 프로그램 다시 로그인은
  같은 대상 다른 계정의 `verified` 방법 모양을 빌리고 값은 그 계정 자격에서 읽는다(model-login-attempts §6-2 '형제 검증 방법'). 빌릴 `verified`
  방법이 없으면 그 계정이 낀 후속 검토는 지금처럼 `test_accounts_unavailable`로 끝난다. 화면의 검증 전용 표시·관리자 칸 연결은 UI 담당 몫이다.
- 검증 전용은 **전송 권한을 늘리지 않는다**: 프로그램 실행의 송신 범위·목적 규칙·예산은 그대로다.

## 3. 계정별 로그인·탐색 범위

- 탐색 지침: 문맥 바꾸기 도구가 있는 계정 회차는 "로그인 없이 먼저, 그다음 계정마다 차례로 로그인해 그 계정에만 보이는 화면·API를
  탐색하고, 예산을 한 계정에 다 쓰지 말라"는 안내를 받는다. 역할 진술이 있으면 관리자 계정으로 관리자 전용 화면을 찾되 상태를
  바꾸는 관리자 기능은 쓰지 말라는 안내가 붙는다.
- **실제로 그 계정으로 탐색했는지는 모델 주장이 아니라 경계 관찰로 정한다.** 탐색 경계는 승인 대상으로 전달한 요청마다
  `loginattempt.Tracker.SessionOf`로 실은 계정 세션을 정해 계정별 `requests`·`confirmed_requests`(`AccountOf`가 그 계정으로
  귀속하는 요청: 성공 판정 세션을 확인한 방식으로 실었거나, 같은 모양 다시 로그인 세션을 그 방식으로 실음. 로그인 성공을 세운
  그 요청은 집계를 판정보다 먼저 해 확인 요청으로 세지 않는다 — 로그인 직후 한 건만으로 `explored`가 되지 않는다)·`paths`(서로 다른 정규
  경로 수, 상한 1024)·`denied`(401·403)를 센다. 두 계정 세션을 함께 실은 요청은 어느 계정에도 세지 않고 `mixed_sessions`로만
  센다. 여러 계정의 응답에 공통으로 나타난 쿠키·토큰과 세션 없는 응답이 여러 번 준 쿠키는 계정 귀속 근거로 쓰지 않는다. 값·경로
  원문은 없다.
- `login-summary.json` v2(회차 상태 디렉터리, 0600, 화면 API 아님): v1의 `exploration`(계정별 로그인 결과) 그대로 +
  `exploration_status`·`exploration_reason`·`coverage_known`·`anonymous`·`mixed_sessions`·`accounts{label:{role,auth,state,...}}`.
- 계정별 탐색 상태(`state`) — 로그인 결과(`auth`)와 따로 적는다:

| state | 뜻 |
|---|---|
| `explored` | 확인된 세션으로 요청을 보냈고 탐색이 정상 종료 |
| `partially_explored` | 확인된 세션으로 탐색했지만 상한·중지·장애로 일찍 끝남 |
| `explored_unconfirmed_session` | 그 계정 세션으로 보냈지만 로그인 성공이 확인되지 않은 세션뿐 |
| `not_explored` | 그 계정 세션으로 보낸 요청이 없음(로그인 성공만으로 탐색했다고 하지 않음) |
| `not_explored_budget` | 탐색 상한으로 끝나 그 계정 요청이 없음 |
| `exploration_not_run` | 탐색 경계가 열리지 않음 |
| `coverage_unknown` | 경계에서 범위를 읽지 못함 |

- `auth`는 [로그인 계약](model-login-attempts.md) §4 표의 값이고, 로그인 기록 인계가 확인되지 않으면 `history_unavailable`이다.
- 로그인 기록 인계 표지가 해제된 뒤에만 로그인 결과를 v2 요약에 넣는다. 인계 실패 때 남은 요약 파일의 인증 값은 재사용하지 않는다.
- 계정 3개가 입력됐는데 한 계정만 `explored`인 회차는 다중 계정 탐색 완료가 아니다. 로그인에 실패했거나 탐색하지 못한 계정의 영역은
  미검증이다(취약점 없음이 아니다).
- 진단 단계(E②)는 이미 요청마다 실제 송신 계정(`request_account_ref`)을 관찰에 남긴다. 진단 단계 계정별 집계·화면은 §3-1이다.

### 3-1. 진단 요청의 계정 귀속 기록과 계정별 현황·접근 행렬 (1단계)

- **시도 기록 귀속**: 제품 실행의 화면용 시도 기록(`attempt-patterns.jsonl` v3, 감사 기록 아님)에 `request_auth_context`(진단 관찰과 같은
  고정 값: none·authorization·cookie·authorization_and_cookie·custom·unknown)와 `request_account_ref`(보호 계정 판 참조
  `CandidateAccountRevision(label, credential_sha256)`)를 더한다. 값은 진단 관찰(`HTTPObservation`)을 만들 때 같은 계산으로 정한 것이고
  (`e2proxy.AttemptObserver`), 전달을 시도하지 않은 시도에는 없다. 알 수 없는 자격 헤더·섞인 세션은 한 계정으로 귀속하지 않는다.
  표준 전송·조건·Fetch Metadata 헤더(`Content-Length`·`Origin`·`Referer`·`If-*`·`Sec-Fetch-*`·`X-Requested-With` 등)는 known이다.
  그 밖의 `X-*`(예: `X-CSRF-Token`·`X-XSRF-TOKEN`)를 함께 보낸 요청은 `unknown`이 되어 귀속하지 않는다. 그런 헤더를 쓰는 대상에서는
  계정에 귀속된 관찰이 줄어, 선택 후보 검증이 계정 결속 원본으로 쓸 수 있는 후보도 줄 수 있다(귀속 오류보다 미귀속을 고른 결과).
  모델 로그인 회차의 귀속은 판정기(`SessionOf`)가 정한다. 섞인 세션이나 미확인 세션만 실은 요청은 보호 세션 저장소 대조로도
  넘기지 않는다(`resolveSentAccountRef`).
  **미확인 세션 요청의 늦은 귀속(사용자 2026-12-09)**: 등록 계정 한 곳의 미확인 로그인 세션만 실은 진단 요청
  (`pendingSentAccountRef`)은 그 요청의 값 기억(`object_values.go`)을 미룬다. 같은 세션의 로그인 성공이 판정기 대조로 뒤에
  확인되면 그 계정으로, 실패하거나 호출 상한 시간(`Limits.CallTimeout`) 안에 확인되지 않거나 실행이 끝나면 지금처럼 귀속 없이
  원래 순번 자리에 넣는다. 그 요청이 받은 응답(5xx·세션 없이도 열리는 공개 응답)만으로는 확인되지 않는다(대조는 세션 없는 같은
  요청이 막혀야 선다). 기다리는 동안 그 순번 뒤 기록은 굳지 않고, 확인되면 뒤 기록의 다른 계정 값 판정이 다시 계산된다. 호출이
  아직 열려 있으면 그 관찰의 `RequestAccountRef`도 고치고, 닫힌 호출 결과(Worker 도구 결과·러너·저장 관찰)와 화면 시도 기록은
  바꾸지 않는다. 확인 판정을 응답 종류로 넓히던 접근(#1154, 거부가 아니면 귀속)은 쓰지 않는다.
  평가 회차의 경로 투영 훅(`AttemptPathObserver`)과 행 모양은 그대로다.
- **조회** `GET /api/tasks/{id}/account-coverage`(관리 중계 허용 경로, 조회 조건 없음, 형식 `jindo.workbench-account-coverage/v1`).
  실행 결속 디렉터리의 기록만 읽는다(결속 계정·역할·재확인, 탐색 요약 v2, 검증된 E② 저널, 시도 기록). 새 송신·모델 호출·판정이 없다.
  - 계정별: 역할(결속 값), 탐색(`auth`·`state`·요청·확인 요청·경로·거부, 요약이 없으면 `null` = 모름), 진단(`account_auth` 값,
    그 계정 세션 하나로 귀속된 Worker 요청·응답·401/403·결과 불명·서로 다른 (메서드, 실제 경로) 수), 미검증 사유
    (`role_not_stated`·`role_reconfirm_required`·`login_not_authenticated`·`not_explored`·`coverage_unknown`·`not_diagnosed`·
    `diagnosis_record_unavailable`). 사유가 있는 계정이 낀 비교는 확정 근거가 아니고, 미검증은 '취약점 없음'이 아니다.
  - 요약: 결속 계정 수·인증 확인·탐색·진단 계정 수, `all_accounts_covered`(결속 계정 모두 그 계정 세션으로 탐색과 진단을 했는가). 세 계정을
    넣고 하나만 썼으면 거짓이다.
  - 접근 행렬: 행 = (메서드, 실제 요청 경로 원문) — 경로 틀이 같아도 객체 ID가 다르면 다른 행, 열 = 자격 헤더 없음·결속 계정 라벨(·E②가 보내지
    않은 시도가 있으면 `(not_sent)`). 칸 = 상태별 시도 수(`response_observed` 2xx·`denied_observed` 401/403·`other_status`·
    `result_unknown`·`blocked`)와 마지막 응답 코드. 칸이 없으면 '요청 안 함'이다. **칸은 관찰이고 판정이 아니다**: HTTP 200은 응답 관찰일
    뿐 접근 성공이 아니고, 접근 성공·정책 위반은 E③(정책·신원·데이터 근거)만 정한다. '비로그인'은 URL 쿼리·본문에 자격이
    없다는 뜻이 아니므로 익명 접근 확인으로 읽지 않는다.
  - 행렬에 넣지 않는 것: 프로그램 호출(인증 준비·로그인 대조·E③), 인증 문맥은 있는데 한 계정에 묶지 못한 요청(`diagnosis.unattributed` —
    세션 섞임·미확인 세션·알 수 없는 헤더), 귀속 기록이 없는 요청(`attribution_unknown`), 경로를 원문으로 표시할 수 없는 시도
    (`path_unavailable`, 귀속 불명 시도도 포함). 행 상한 256(`rows_omitted`). 검증된 E② 저널이 무효라면 진단 수·행렬은 모름으로 표시한다.
  - 탐색 단계는 계정별 수(경계 집계)만 있고 경로별 관찰은 없다. 행렬은 진단 단계 요청으로 만든다.
- 화면: 계정 관리의 시험 계정 칸(계정 A·B — '일반 회원' 꼬리표, 선택 칸 계정 C — '관리자' 꼬리표)을 그대로 쓰고, 역할 선택 상자는
  두지 않는다(D2: 칸이 곧 역할). [저장]은 이번에 자격을 넣은 칸에 한해 자격 저장 뒤 역할을 진술한다. 이전에 자격만 등록한 계정이나
  재확인 대기 계정도 자격을 해당 칸에 다시 넣어야 역할을 진술한다. 칸과 다른 역할로 이미 진술된 계정은 자격을 새로 넣을 때만
  칸의 역할로 바뀌고 그 전에는 '저장된 역할이 이 자리와 다름'
  꼬리표로 알린다. 이전 역할이 칸과 다른 재확인 대기 계정도 자격을 새로 넣어야 한다. 접근통제 지도 화면 아래에 '계정별 진단 현황'
  구획(제품 지도와 같은 표 모양)을 둔다. 기존 배치는 그대로다.

## 4. 수평 접근통제(BOLA·IDOR) — E③ 재사용

- 기존 E③ 수평 판정([E③ 오라클](e3-oracle.md), [제품 확정 인터페이스](e3-product-confirmation-interface.md))을 그대로 쓴다.
- 추가 가드: 결속한 역할 진술이 소유(A)·교차(B) 가운데 하나라도 `admin`이거나, 둘 다 진술했는데 다르면 확정 단계를 요청 없이
  `disabled / accounts_privilege_unconfirmed`로 끈다(관리자를 B로 써서 정상 권한 조회를 거짓 CONFIRMED로 내지 않게). 사유 어휘는
  늘리지 않았다(화면 사유 목록이 닫혀 있음). 진술이 없거나 둘 다 `member`면 지금과 같다.
- 결속 외 입력에 알 수 없는 역할 값이 들어와도 같은 사유로 요청 없이 끈다.
- 분류: 객체 수준 위반은 BOLA가 기본 분류이고, 직접 객체 식별자로 접근한 경우 IDOR를 세부 표시로 붙인다. 같은 사건을 BOLA 1건·
  IDOR 1건으로 따로 세지 않는다. 저장 칸·분류 코드는 D4로 정했다(`bola`·`bfla` + IDOR 세부 표시, [selected-access-review](selected-access-review.md) §6-1).

## 5. 수직 접근통제(BFLA) — 별도 판정 계약 `bfla-oracle/v1`

### 5-1. 판정 입력(순수 판정기 `oracle.EvaluateVertical`)

수평 판정에 관리자를 끼워 넣지 않고 따로 판정한다. 세 검사가 모두 확인돼야 `confirmed`다. 기본값은 `undecidable`이다.

- (a) 기능 정책: 등록 정책이 이 기능을 일반 회원에게 명시적으로 금지(`member_access: deny`)하고, 위임·기능 플래그 예외가 없음으로
  해소됐고, 정책이 회차·유효기간에 결속됐고, **읽기 전용 기능으로 선언**됐다. 상태를 바꾸는 기능은 이 판에서 확정하지 않는다.
- (b) 역할·신원: 관리자·일반 회원 계정 모두 신원 확인(서로 다른 주체), 운영자 역할 진술(`admin`·`member`), 일반 회원 요청이 그
  계정 세션 하나만 실었다는 E② 귀속. 관리자 세션이 섞이면 `session_mixed`로 판정하지 않는다.
- (c) 기능 근거: 같은 기능(메서드·정확한 경로·질의), 관리자 응답 정상(선언한 데이터 위치에 비지 않은 관리자 전용 데이터), 일반
  회원 응답 열림, **일반 회원 응답의 같은 위치 값이 관리자 값과 같음(E② 안 digest 비교)**, 세션 없는 대조 거부(공개 배제),
  공통 HTML 틀·오류 응답 아님, 판정 요청 모두 E② 감사 완료.

### 5-2. 결정표

| 정책 | (b)(c) | 결과 | 비고 |
|---|---|---|---|
| deny·예외 없음·읽기 전용 | 모두 yes | `confirmed` | BFLA |
| allow 또는 예외 허용 | 일반 회원 신원 확인 | `allowed` | 정상 허용 접근 |
| deny 여부·예외 unknown | 모두 yes | `suspected` | 확정 아님 |
| 그 밖 | — | `undecidable` | 사유로 구분 |

주요 사유: `function_access_denied`(접근 거부 관찰, 취약점 아님), `function_denied_with_admin_data`(모순), `function_template_response`,
`function_error_response`, `function_public_response`, `function_data_no_match`, `function_admin_not_normal`, `function_audit_incomplete`,
`function_evidence_unverifiable`(HTTP 200만·잘린 응답 포함), `function_not_read_only`, `session_mixed`, `role_not_stated`.

HTTP 상태만으로 확정하지 않는다. 일반 회원가 관리자 화면과 같은 HTML 틀을 받은 것도 확정 근거가 아니다.

### 5-3. 확정 단계 연결 — 사용자 선택형 후속 검토(구현)

D1 결정에 따라 [selected-access-review](selected-access-review.md) §5로 구현했다. 판정기에 넣을 (c)의 사실은 후속 검토가 (1) 고른 기능의 정확한
GET 하나를 새 E② 프로그램 목적 `e3_function_read`로 관리자·일반 회원·세션 없음 문맥에 보내고 (2) E② 안에서 데이터 위치 값의 실행별 키 digest를
v3 감사 칸(`function_ref`·`data_digest`·`data_present`)에 남겨 비교해서 만든다. 처음 제안한 선언 `functions[]` 칸 대신, 기능 정책은 정책 확인
저널의 `function` 답(`admin_only` → `member_access: deny`, `exception: resolved_none`)과 운영자의 조회 전용 진술(`read_only`)로 받고, 관리자·일반
회원 계정은 지금 자격 판의 역할 진술 계정에서 고른다(선언 정본 바이트는 바뀌지 않음). 관리자 계정은 검증 전용(§2-2)으로 두면 모델 실행에 싣지 않고 이 후속 검토에만 결속한다. 데이터 위치는 기본 본문 전체(`.`)이고, R4부터 운영자가
원본 응답 구조에서 고른 관리자 전용 데이터 위치를 정책 답 `data_path`로 동결할 수 있다(selected-access-review §5). 최초 진단에서는
여전히 수직 비교를 확정하지 않는다(모델 단계 후보 = 의심).

## 6. Planner·Worker

- Worker(진단): 자격 줄에 역할 꼬리표 `(operator-stated role: …)`와 역할 안내가 붙는다(진술이 있을 때만). 안내는 역할이 프로그램
  확인 값이 아니라는 것, member끼리 객체 비교(BOLA·IDOR), admin 대 member·세션 없음 기능 비교(BFLA, 읽기 요청만), 요청마다 한
  계정 세션만, 관리자 세션 재사용 금지, 역할 없는 계정에 기댄 권한 위반 주장 금지, 관리자 상태 변경 기능 금지를 담는다.
- Planner(1단계): 결속 계정이 있는 진단 회차만 계획 라운드마다 상황 입력에 계정 요약을 붙인다 — 라벨, 역할 진술(또는 재확인 필요·미지정),
  지금 인증 상태, 이번 회차 E②가 그 계정 세션으로 귀속한 진단 요청 수·401/403 수(모델 주장 아님)와 계획 안내(공개·회원 영역·member 간
  객체 비교·admin 대 member/세션 없음 기능 비교로 의도를 나누고 의도마다 쓸 계정 라벨을 적을 것, 한 계정에만 쓰지 말 것, 로그인 미성공·역할
  모름 계정에 기댄 비교는 미검증으로 둘 것, 역할은 전송 권한을 늘리지 않음, 관리자 상태 변경 기능 금지). 아이디·비밀번호는 없다(Worker만
  받는다). 결속 계정이 없으면 입력 바이트가 바뀌지 않는다(공식 측정 회차 불변).
- `not_attempted`는 로그인 실패가 아니다. Planner는 그 계정의 Worker 로그인을 먼저 계획하고, 세션 확인 뒤 비교한다. 실패·미확인
  세션은 인증 복구가 가능한지 살피되 성공 전 비교를 확정 근거로 쓰지 않는다.
- `authenticated`·`not_attempted`가 아닌 상태(`login_failed`·`session_not_found`·`unconfirmed`·`result_unknown`·`not_sent`·모름)는 계정 줄에
  '이 계정은 확인된 세션 없음'을 붙이고, 안내에 목표 문장이 "host가 로그인해 세션을 준다"고 해도 그 계정은 세션이 없다고 적는다. 프로그램
  로그인 회차에서 host 로그인이 실패하면 목표 문장(원본 B와 같은 공통 문장이라 회차 중 바꾸지 않음)과 계정 상태가 어긋나기 때문이다.
- 후보: Worker 후보는 지금처럼 의심 후보이고, 후보 연결은 확정이 아니다. 모델 판정과 프로그램 확정은 분리된다.

## 7. 예산

- 로그인 요청은 기존처럼 탐색·진단 요청 예산에 든다. 연속 실패 상한(아이디별 3)은 그대로다.
- 이 판은 계정별 탐색 예산을 프로그램이 나누지 않는다(지침 안내 + 계정별 집계로 쏠림을 보이게만 한다). 강제 분할은 탐색 성능을
  깎을 수 있어 측정 뒤 결정(D3)이다.

### 7-1. 계정별 요청 편중 측정(D3, 측정만)

계정별 현황 조회(§3-1)의 `split` 칸이다(`cmd/first-controlled-diagnosis/url_account_split.go`). 실행 결속 디렉터리 기록과 작업 상태만
읽고, 계정별 한도·균등 분할·편중 판정은 두지 않는다. 기존 탐색·진단·확정 요청 예산과 모델 예산도 그대로다. 모르는 수는 `null`
(로그인은 `login_known: false`)이고 0으로 바꾸지 않는다.

| 지시 항목 | 칸 | 출처 |
|---|---|---|
| 익명·계정별 탐색 요청 수, 계정별 발견 경로 수, 미탐색·일부 탐색 | `anonymous.exploration`·`accounts[].exploration`(`requests`·`paths`·`state`) | 탐색 요약 v2(기존 칸, 다시 세지 않음) |
| 계정별 진단 요청 수·경로 수 | `anonymous.diagnosis`·`accounts[].diagnosis` | 검증한 E② 저널 + 시도 기록(기존 칸) |
| 계정별 로그인 요청 수와 대조 시도 수 | `split.login.{라벨}`(`exploration`·`diagnosis`·`confirmation`·`contrast_probes`, 빌린 방법이 있으면 `confirmation_borrowed`), `split.login_unmatched` | 로그인 시도 기록 `login-attempts.jsonl`(시도마다 마지막 행, 본 요청은 `sent`·`result_unknown`만, 대조 시도는 별도 표시) |
| 전체 예산 대비 사용 | `split.requests`(`run_requests`·`confirmation_cap`·`exploration_cap`·`exploration_requests`·`diagnosis_requests`·`confirmation_requests`) | 진단 로그 `run_summary` `request_split`과 같은 계산(`requestSplitOf`) |
| 예산 부족으로 확인하지 못한 영역 | `split.budget_blocked`(E②가 `budget_exhausted`로 보내지 않은 시도, 프로그램 호출 포함), 탐색 `exploration.reason=cap_exhausted`, 계정 `state=not_explored_budget` | 검증한 E② 저널, 탐색 요약 |
| 모델 호출 수·토큰 | `split.model`(`requests`·`input_tokens`·`output_tokens`·`usage_known`·`unknown_usage_calls`·`budget_*`) | 작업 상태 `model_usage`·범위 예산. 한 호출이 여러 계정을 다루므로 계정별로 나누지 않는다 |

- `contrast_probes`는 판정기가 대조 요청을 꺼낸 시도 수다. 경계가 보낸 실제 요청 수와 다를 수 있으므로 화면에서 본 로그인 요청 수와
  분리해 '대조 시도'로 적는다. 회차 요청 사용량은 검증한 E② 저널·탐색 기록의 실제 요청 수를 따른다.
- `confirmation_borrowed`는 `confirmation` 가운데 형제 검증 방법을 빌려 보낸 확정 단계 로그인 수다(시도 행 `method_from`,
  model-login-attempts §6-2). 0이면 칸을 싣지 않는다. 화면은 로그인 수 옆에 '빌린 방법 N'으로 따로 적는다(민준 #1270 조건 3, 문구는
  재상·경준 확인 대상).
- 로그인 수는 로그인 시도 판정기가 아이디로 정한 계정이다. 진단 칸의 계정 귀속(그 계정 세션을 실은 요청)과 기준이 달라, 세션 없이
  보낸 로그인 요청은 진단 칸에서는 '비로그인'에 들어가고 로그인 수에서는 그 계정에 들어간다.
- 탐색 로그인 기록 인계 실패 표지(`login-attempts.unavailable`)가 남았거나, 읽지 못한 줄·모르는 칸·모르는 단계 행이 있거나, 파일이 상한을
  넘으면 로그인 수를 모른다.
- 화면은 '계정별 진단 현황' 구획의 계정 표 아래 안내 문단 세 줄(요청 몫 · 계정별 요청 · 예산·모델)로만 싣는다. 새 표·배치는 없다.
- 실제 회차의 편중 수치는 실LLM 회차를 돌려야 나온다. 측정하지 않은 계정별 배분 효과를 입증했다고 주장하지 않는다.

## 8. 남은 일 (이 판에서 안 함)

- 탐색 단계의 경로별 계정 귀속(탐색 경계는 계정별 수만 센다). 접근 행렬은 진단 단계 요청 기준이다(§3-1).
- 보고서의 계정별 진단 현황 연결(화면 구획은 §3-1).
- BFLA 확정 단계 연결(§5-3) — 사용자 선택형 후속 검토로 구현. 데이터 위치 좁히기·가변 경로는 남은 일.
- 후보별 정책 확인·모델 후보 → E③ 입력 연결은 [후보별 접근통제 정책 확인 계약](access-policy-confirmation.md)(§6·§8), 사용자 선택형 후속
  확정 검토(e3/v1)는 [선택형 접근통제 후속 검토 계약](selected-access-review.md)으로 옮겼다. 읽기 기반 수평 확정(R1)은 그 계약 §4-1, 보고서 통합(D4)은 §6.

## 9. #1002와의 관계

#1002(선택 후보 학습 로그인 재현)는 진단이 끝난 뒤 운영자가 고른 후보 하나를 학습 로그인으로 재현한다. 이 계약은 일반 진단 중 여러
계정을 쓰는 것이다. 겹치는 공통 기능은 로그인 시도 기록·학습 방법(`learnedlogin`)·세션 귀속(`AccountOf`)이고, 이 판은 그것을 읽기만
하고 바꾸지 않는다(`SessionOf`는 집계 전용 새 함수).

## 10. 결정 (2026-12-01 사용자 확정, 지시서 "최종 UX" §6)

이전 판의 D1~D5 번호와 뜻이 바뀌었다. 아래가 지금 결정이다.

| 결정 | 내용 | 이 계약에서 |
|---|---|---|
| D1 | 사용자가 고른 BFLA 후보의 승인된 읽기 전용 비교와 감사 기록 허용(모든 관리자 기능·상태 변경의 포괄 승인 아님) | §5-3 송신 연결을 후속 검토로 구현 |
| D2 | 등록한 역할을 쓴다. 일반 회원 A·B는 같은 권한 등급이며 소속·직급·역할을 반복해 묻지 않는다 | §2 칸 등록 = 진술 |
| D3 | 실제 계정별 요청 편중을 측정한 뒤 강제 한도를 정한다 | §7-1 측정 칸 구현(한도 없음), 강제 한도는 실측 뒤 후속 결정 |
| D4 | 보고서 단계에서 BOLA·IDOR·BFLA 저장 칸과 분류 코드를 정한다 | selected-access-review §6-1로 구현 |
| D5 | 계정 교체 때 이전 계정의 신원·소유·권한 확인 결과를 승계하지 않는다. 기존 서비스 정책은 유지 | §2-1(역할 재확인), E③ 선언 라벨·같은 등급 확인도 지금 자격의 역할 진술로만 인정(후속 검토 PR) |

이전 판의 열린 항목 가운데 "수평 역할 가드 사유 분리"는 사유를 늘리지 않는 것으로 둔다(화면 사유 목록 닫힘).

## 11. 시험

- 단위: 역할 요청·응답 검증, 역할 HTTP 경로, 저널 재생 위조 거부(다른 자격 판·자격 없는 진술 포함), 역할↔자격 판 결속(아이디
  교체 양방향·철회 뒤 재등록·비밀번호 변경·재생·재진술·철회·진술 경합·결속 뒤 역할 변경의 확정 단계 입력), 결속 digest 불변(진술 없음), 지침 바이트 불변(계정·진술 없음),
  `SessionOf` 귀속(미확인·확인·섞임·실패 세션), 경계 계정별 집계·제어 응답, 요약 v2 상태, E③ 역할 가드, BFLA 결정표·반례.
- 제품 종단(세 계정 브라우저·API, 실제 LLM)은 이 판에서 실행하지 않았다(NOT_RUN). 실제 모델·외부 전송은 별도 승인이 필요하다.

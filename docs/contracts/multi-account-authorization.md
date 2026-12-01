# 다중 시험 계정 탐색·접근통제 진단 계약 (v1, 초안)

상태: **초안(이동찬 작성, 최민준 리뷰 요청)**. 이 문서는 운영자가 등록한 시험 계정의 역할에 따라 탐색·진단 범위를 넓히는 경계만
정한다. E②(전송 통제) 실행 허용, E③ 수평 판정 조건, 로그인 시도 계약([모델 로그인 시도 기록](model-login-attempts.md))은
바꾸지 않는다. 역할은 새 전송 권한이 아니다.

## 1. 범위와 지금 구현

| 입력 계정 | 목표 범위 | 이 판(v1)에서 실제로 되는 것 |
|---|---|---|
| 없음 | 공개 화면·기능 | 그대로(지침 바이트 불변) |
| 일반 A·B(member) | + 회원 전용 + 수평(BOLA·IDOR) | 역할 진술·계정별 탐색 범위 기록, Worker 역할 안내, E③ 수평 확정(기존)과 역할 가드 |
| 관리자 + A·B | + 관리자 전용 + 수직(BFLA) | 관리자 역할 진술·탐색 안내, BFLA 순수 판정기(§5). **확정 단계 송신 연결은 별도 결정 대기(§5-3)** |

구현 위치(요약): 역할 진술 `diagnosisprep.ValidAccountRole`·`productTargetRegistry.setAccountRole`, 결속
`server.E2HTTPFileAuthAccount.Role`, 지침 `agent.e2HTTPAccountRoles`·`agent.explorationAccountCoverage`, 탐색 경계 집계
`exploreboundary.Session.AccountCoverage`(제어 `account_coverage`), 요약 `login-summary.json` v2, E③ 가드
`e3contract.horizontalRolesConflict`, BFLA 판정 `oracle.EvaluateVertical`.

## 2. 계정 역할 (운영자 진술)

- 값은 `member`(대상 서비스 일반 사용자)·`admin`(대상 서비스 관리자, 상위 권한) 둘이다. 진술이 없으면 역할을 모른다.
- **운영자 진술만 역할이 된다.** 라벨·아이디·화면 이름·응답 차이·모델 추정으로 역할을 정하지 않는다. `admin`이 든 라벨도 진술이
  없으면 역할이 없다.
- 같은 대상에서 `member`로 진술한 계정들은 운영자가 **같은 권한 수준의 일반 사용자**라고 확인한 것이다. 수평 확정은 지금처럼
  E③ 선언의 `accounts_same_privilege`도 필요하다(둘 다 운영자 확인이고, 어긋나면 끈다 §4).
- API(기존 계정 경로 재사용, 새 입력 칸은 역할 하나):
  - `PUT /api/product/targets/{id}/accounts/{label}/role` `{"role":"member"|"admin"}`
  - `DELETE /api/product/targets/{id}/accounts/{label}/role`
  - 목록·변경 응답 `ProductAccount`에 `role`·`role_stated_by`·`role_stated_at`(진술이 없으면 칸 없음).
- 대상 계정 저널 줄 `role`·`role_clear`(주체·시각·대상 판). 재생은 역할 값이 그 줄에만 있고 진술할 수 있는 값일 때만 받는다.
- **결속**: 실행 시작 때 역할을 실행 정책(`auth.accounts[].role`, 운영자 승인 해시에 묶임)에 동결한다. 진행 중 회차는 동결한
  역할을 쓰고, 진술을 바꾸면 다음 회차부터다. 역할 진술은 자격·결속 사본을 바꾸지 않으므로 진행 중 실행을 멈추지 않는다.
  진술이 없는 결속의 정책 JSON·결속 요약 digest는 이 판 전과 같다.
- 역할은 **전송 권한을 늘리지 않는다**: 승인 origin·경로·메서드·쓰기 승인·요청 승인·예산은 그대로다. JinDo 제품 관리자와 상관없다.

## 3. 계정별 로그인·탐색 범위

- 탐색 지침: 문맥 바꾸기 도구가 있는 계정 회차는 "로그인 없이 먼저, 그다음 계정마다 차례로 로그인해 그 계정에만 보이는 화면·API를
  탐색하고, 예산을 한 계정에 다 쓰지 말라"는 안내를 받는다. 역할 진술이 있으면 관리자 계정으로 관리자 전용 화면을 찾되 상태를
  바꾸는 관리자 기능은 쓰지 말라는 안내가 붙는다.
- **실제로 그 계정으로 탐색했는지는 모델 주장이 아니라 경계 관찰로 정한다.** 탐색 경계는 승인 대상으로 전달한 요청마다
  `loginattempt.Tracker.SessionOf`로 실은 계정 세션을 정해 계정별 `requests`·`confirmed_requests`(성공 판정 세션을 확인한 방식으로
  실음)·`paths`(서로 다른 정규 경로 수, 상한 1024)·`denied`(401·403)를 센다. 두 계정 세션을 함께 실은 요청은 어느 계정에도 세지
  않고 `mixed_sessions`로만 센다. 여러 계정의 응답에 공통으로 나타난 쿠키·토큰은 계정 귀속 근거로 쓰지 않는다. 값·경로 원문은 없다.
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
- 진단 단계(E②)는 이미 요청마다 실제 송신 계정(`request_account_ref`)을 관찰에 남긴다. 진단 단계 계정별 집계·보고는 후속(§8)이다.

## 4. 수평 접근통제(BOLA·IDOR) — E③ 재사용

- 기존 E③ 수평 판정([E③ 오라클](e3-oracle.md), [제품 확정 인터페이스](e3-product-confirmation-interface.md))을 그대로 쓴다.
- 추가 가드: 결속한 역할 진술이 소유(A)·교차(B) 가운데 하나라도 `admin`이거나, 둘 다 진술했는데 다르면 확정 단계를 요청 없이
  `disabled / accounts_privilege_unconfirmed`로 끈다(관리자를 B로 써서 정상 권한 조회를 거짓 CONFIRMED로 내지 않게). 사유 어휘는
  늘리지 않았다(화면 사유 목록이 닫혀 있음). 진술이 없거나 둘 다 `member`면 지금과 같다.
- 결속 외 입력에 알 수 없는 역할 값이 들어와도 같은 사유로 요청 없이 끈다.
- 분류: 객체 수준 위반은 BOLA가 기본 분류이고, 직접 객체 식별자로 접근한 경우 IDOR를 세부 표시로 붙인다. 같은 사건을 BOLA 1건·
  IDOR 1건으로 따로 세지 않는다. 저장 칸(`vulnclass`·CWE 표시)은 분류 표준화 결정 뒤에 정한다(열린 결정 D4).

## 5. 수직 접근통제(BFLA) — 별도 판정 계약 `bfla-oracle/v1`

### 5-1. 판정 입력(순수 판정기 `oracle.EvaluateVertical`)

수평 판정에 관리자를 끼워 넣지 않고 따로 판정한다. 세 검사가 모두 확인돼야 `confirmed`다. 기본값은 `undecidable`이다.

- (a) 기능 정책: 등록 정책이 이 기능을 일반 사용자에게 명시적으로 금지(`member_access: deny`)하고, 위임·기능 플래그 예외가 없음으로
  해소됐고, 정책이 회차·유효기간에 결속됐고, **읽기 전용 기능으로 선언**됐다. 상태를 바꾸는 기능은 이 판에서 확정하지 않는다.
- (b) 역할·신원: 관리자·일반 사용자 계정 모두 신원 확인(서로 다른 주체), 운영자 역할 진술(`admin`·`member`), 일반 사용자 요청이 그
  계정 세션 하나만 실었다는 E② 귀속. 관리자 세션이 섞이면 `session_mixed`로 판정하지 않는다.
- (c) 기능 근거: 같은 기능(메서드·정확한 경로·질의), 관리자 응답 정상(선언한 데이터 위치에 비지 않은 관리자 전용 데이터), 일반
  사용자 응답 열림, **일반 사용자 응답의 같은 위치 값이 관리자 값과 같음(E② 안 digest 비교)**, 세션 없는 대조 거부(공개 배제),
  공통 HTML 틀·오류 응답 아님, 판정 요청 모두 E② 감사 완료.

### 5-2. 결정표

| 정책 | (b)(c) | 결과 | 비고 |
|---|---|---|---|
| deny·예외 없음·읽기 전용 | 모두 yes | `confirmed` | BFLA |
| allow 또는 예외 허용 | 일반 사용자 신원 확인 | `allowed` | 정상 허용 접근 |
| deny 여부·예외 unknown | 모두 yes | `suspected` | 확정 아님 |
| 그 밖 | — | `undecidable` | 사유로 구분 |

주요 사유: `function_access_denied`(접근 거부 관찰, 취약점 아님), `function_denied_with_admin_data`(모순), `function_template_response`,
`function_error_response`, `function_public_response`, `function_data_no_match`, `function_admin_not_normal`, `function_audit_incomplete`,
`function_evidence_unverifiable`(HTTP 200만·잘린 응답 포함), `function_not_read_only`, `session_mixed`, `role_not_stated`.

HTTP 상태만으로 확정하지 않는다. 일반 사용자가 관리자 화면과 같은 HTML 틀을 받은 것도 확정 근거가 아니다.

### 5-3. 확정 단계 연결 — 별도 결정 대기

판정기에 넣을 (c)의 사실을 만들려면 확정 단계가 (1) 운영자 선언의 기능(메서드·정확한 경로·데이터 위치)으로 관리자·일반 사용자·세션
없는 GET을 프로그램 요청으로 보내고 (2) E② 안에서 데이터 위치 값의 digest를 만들어 비교해야 한다. (1)은 **새 E② 프로그램 목적**
(일반 사용자 세션으로 관리자 기능에 보내는 프로그램 요청)이고 (2)는 서명 저널 E③ 관찰 칸 추가다. 둘 다 전송 권한·감사 형식을
바꾸므로 이 판에 넣지 않고 팀 결정(D1)으로 둔다. 결정 전까지 수직 비교는 모델 단계 후보(의심)와 미검증으로만 남는다.

선언 모양 제안(D1 결정 때 확정): 선언에 `privileged_account_label`, `unprivileged_account_labels`, `functions[]{name, method: GET,
path(정확), data_path, read_only: true, member_access: deny|allow|unknown, exception: resolved_none|resolved_allow|unknown}`.
비어 있으면 정본 바이트가 지금과 같다(수평 역할 칸을 넣을 때와 같은 방식).

## 6. Planner·Worker

- Worker(진단): 자격 줄에 역할 꼬리표 `(operator-stated role: …)`와 역할 안내가 붙는다(진술이 있을 때만). 안내는 역할이 프로그램
  확인 값이 아니라는 것, member끼리 객체 비교(BOLA·IDOR), admin 대 member·세션 없음 기능 비교(BFLA, 읽기 요청만), 요청마다 한
  계정 세션만, 관리자 세션 재사용 금지, 역할 없는 계정에 기댄 권한 위반 주장 금지, 관리자 상태 변경 기능 금지를 담는다.
- Planner: 이 판은 바꾸지 않았다. 계정별 발견(접근 행렬)이 아직 그래프에 없어서다(§8).
- 후보: Worker 후보는 지금처럼 의심 후보이고, 후보 연결은 확정이 아니다. 모델 판정과 프로그램 확정은 분리된다.

## 7. 예산

- 로그인 요청은 기존처럼 탐색·진단 요청 예산에 든다. 연속 실패 상한(아이디별 3)은 그대로다.
- 이 판은 계정별 탐색 예산을 프로그램이 나누지 않는다(지침 안내 + 계정별 집계로 쏠림을 보이게만 한다). 강제 분할은 탐색 성능을
  깎을 수 있어 측정 뒤 결정(D3)이다.

## 8. 남은 일 (이 판에서 안 함)

- 계정별 발견 귀속: 탐색 경계 private 관찰·발견 저장에 계정 라벨을 붙여 접근 행렬(익명·A·B·관리자 × 기능)을 만든다.
- Planner에 계정 라벨·역할·계정별 발견 요약 전달.
- 진단 단계 계정별 집계(`request_account_ref` 기준)와 보고서·화면 표시(계정별 진단 현황·접근 비교표·미검증 사유). 화면은 이경준·윤재상.
- BFLA 확정 단계 연결(§5-3, D1).
- 모델 후보 → E③ 입력 연결(개발 계획 '측정 뒤 다음 단계').

## 9. #1002와의 관계

#1002(선택 후보 학습 로그인 재현)는 진단이 끝난 뒤 운영자가 고른 후보 하나를 학습 로그인으로 재현한다. 이 계약은 일반 진단 중 여러
계정을 쓰는 것이다. 겹치는 공통 기능은 로그인 시도 기록·학습 방법(`learnedlogin`)·세션 귀속(`AccountOf`)이고, 이 판은 그것을 읽기만
하고 바꾸지 않는다(`SessionOf`는 집계 전용 새 함수).

## 10. 열린 결정

- D1: BFLA 확정 단계 송신(새 E② 프로그램 목적 + E② 안 데이터 digest) 도입 여부와 선언 모양(§5-3).
- D2: 수평 역할 가드 사유를 별도 값(`account_roles_conflict`)으로 나눌지(화면 사유 목록 변경 필요).
- D3: 계정별 탐색 예산 강제 분할 여부(§7).
- D4: BOLA·IDOR·BFLA 저장 분류 칸(취약점 분류 표준화 연구와 같이).

## 11. 시험

- 단위: 역할 요청·응답 검증, 역할 HTTP 경로, 저널 재생 위조 거부, 결속 digest 불변(진술 없음), 지침 바이트 불변(계정·진술 없음),
  `SessionOf` 귀속(미확인·확인·섞임·실패 세션), 경계 계정별 집계·제어 응답, 요약 v2 상태, E③ 역할 가드, BFLA 결정표·반례.
- 제품 종단(세 계정 브라우저·API, 실제 LLM)은 이 판에서 실행하지 않았다(NOT_RUN). 실제 모델·외부 전송은 별도 승인이 필요하다.

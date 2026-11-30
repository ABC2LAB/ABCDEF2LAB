# 모델 입력 보내기 전 검사 — 계약

우리 제어 비밀 · E② 규칙 자격 헤더 · E③ 판정 표식은 모델 입력에 넣지 않는다(CLAUDE.md 절대 규칙 2). 이 계약은 그 규칙을 모델
호출 직전에 프로그램이 한 번 더 지키는 경계다(2026-11-27 최민준 결정). 시험 계정 아이디 · 비밀번호와 대상이 발급한 세션 값은 모델
입력에 넣어도 되는 값이라 이 검사 대상이 아니다.

## 1. 동작

- 회차 모델 호출을 보내기 직전(예약 전)에, 보낼 요청(`system` · `messages` · `tools`를 `encoding/json`으로 직렬화한 바이트)에
  목록의 보호 값이 어느 모양으로든 들어 있는지 본다.
- 들어 있으면 그 호출을 보내지 않는다(예약도 하지 않아 사용량 회계는 그대로 알고 있다). 회차 예산에 회차 멈춤이 걸려 있으면
  회차를 멈춘다: 실행 상태 `cancelled` + `reason_code: model_input_protected_value`([실행 결과 상태 값](run-outcome-states.md)
  §3.1, 준비 계획 중에 걸려도 같은 사유). 그 뒤 같은 예산의 모델 호출은 모두 거부한다. 초안 상태 · 진단 실행 상태 ·
  저장 실행 기록(`GET /api/tasks/{id}/diagnosis-run`의 `outcome`, 마감이 확인되면) · 진단 로그 `run_finished`·`stage_finished`·
  `run_summary`, CLI 단계 기록이 모두 `cancelled` + `model_input_protected_value`로 같다(사용자 중지 `user_cancelled`와 구별,
  2026-11-30 — 감독자가 이 원인으로 끝난 실행의 오류에 취소와 원인을 함께 싣는다, `server.protectedValueStopError`).
  회차 문맥은 `Done`을 먼저 닫고 자식 문맥을 차례로 끊으므로, 그 사이 게이트웨이 종료가 진단 서비스의 실행 문맥을 원인 없이
  먼저 끊으면 원인이 감독자까지 오지 않았다(#1024 러너 §7). 그래서 진단 서비스 종료는 상위 문맥이 끝났으면 그 원인으로
  실행 문맥을 끊고(`diagnosis.shutdownCause`), 감독자는 실행 문맥과 자기 문맥(회차 문맥 아래) 둘을 본다
  (`server.protectedRunStopError`). 실제 배선 확인은 URL 공정 시험 `TestFirstDiagnosisURLProtectedValueStopOwnedPostgres`
  (opt-in `ARTEX_URL_DIAGNOSIS_TEST=1`)다.
- 회차 밖 모델 호출(선택 후보 검증의 후보 분석 · 최종 판정)은 멈춤이 걸려 있지 않아 그 호출만 거부한다.
- 모델 호출 기록(`llm_record`) 켜짐과 상관없이 돈다(공식 측정 · 파일럿처럼 기록을 끈 회차에서도).
- 검사 함수는 `modelguard.List.Find` 하나다. 모델 호출 기록(⑥-2c `llm_records`)은 따로 검사하지 않는다 — 기록기는 제공자가 응답한 호출만 본문을 남기므로([기록 규칙](dlp-projection.md#llmrec-저장-경계)) 이 검사에 걸려 보내지 않은 호출은 본문 기록이 생기지 않는다.

## 2. 검사 자리

검사는 회차 예산의 `FirstDiagnosisModelBudget.reserve`(직렬화 바로 뒤) 한 곳이다. 아래 표의 "지남" 줄만 이 자리를 지나고,
"지나지 않음" 줄은 예외다(검사 자리를 늘리지 않았다, 2026-11-27 최민준 확정).

| 호출자 | 쓰는 곳 | 검사 |
|---|---|---|
| `firstDiagnosisModelProvider.Complete` | 첫 진단 서버의 Worker · Planner · Main, 목표 분해, 탐색 Worker, 대화 문맥 압축 | 지남 |
| `SelectedCandidateModel.Analyze` | 선택 후보 검증 — 후보 분석 | 지남 |
| `SelectedCandidateModel.Assess` | 선택 후보 검증 — 최종 판정 | 지남 |
| 가로채기 판정 모델 `server/intercept.go`(`prov.Stream`) | 실행 서버 Worker 도구 호출 가로채기 — DB 설정 `llm_judge_enabled`가 참일 때만. 기본은 거짓이지만 관리 설정 저장(`PUT /api/intercept/judge` → `intercept/intercept.go` `SetJudgeConfig` → `db.SetBool`)으로 settings 표에 써서 켤 수 있다. 첫 진단 서버는 그 API를 막지만 같은 DB를 쓰는 다른 관리 경로로 켜 둔 값은 읽는다. 측정 설치에서 꺼져 있는지는 러너 사전 점검이 확인한다 | **지나지 않음** — OpenRouter 회차는 스트림 요청이 보내기 전에 거부돼 송신이 없고, 로컬 모델 회차에서만 실제로 나간다 |
| `firstDiagnosisModelProvider`의 예산 없는 갈래(`Complete` · `Stream`) | 운영자 CLI `serve` · `run` · `gateway` · `prepare-intents`(제품 배포는 이 명령을 쓰지 않는다) | **지나지 않음** |
| 평가 엔진 `cmd/artex`의 모델 호출 | (B) — 첫 진단 모드가 아니어서 회차 예산이 없다 | **지나지 않음**(3절 아래 표) |

모델 제공자를 만드는 자리(`newProfileProvider`)에는 두지 않는다. 공식 비교 O 회차는 제품 경로라 이 자리를 지난다
(`docs/evaluation/official-run.md` §4.1: O는 제품 이미지로 돌고 `cmd/artex` 엔진 이미지는 빌드만 한다).

## 3. 목록 — 출처 → 종류

표는 `modelguard/guard.go`의 `sources`다. 새 보호 값은 표에 한 줄을 더하고, 그 값이 처음 생기는 자리에서 `Add`를 부른다.

| 출처 | 종류(`protected_kind`) | 찾는 모양 | 넣는 자리 | 하한 |
|---|---|---|---|---|
| `openrouter_api_key` | `llm_api_key` | 글 모양 | 회차 모델 결속(`bindFirstDiagnosisModel`) · 후보 모델 생성 — 외부 모델(OpenRouter)일 때만, 로컬 자리표시 값 `local-managed`는 뺌 | 꼭 지킴 |
| `e2_rule_credential` | `rule_credential` | 글 모양 | E② 정책 적재(`loadE2HTTPRuntimeOptions`, E② 획득 전) | 4절 |
| `e3_program_marker` | `e3_marker` | 표식 모양 | E② 실행의 표식 등록(`RegisterProgramMarker`) — 목록에 먼저 넣고, 못 넣으면 등록하지 않는다(등록이 안 되면 표식 요청도 안 나간다) | 32자 고정 |
| `jwt_key` | `admin_api_token` | 글 모양 | 서버 생성 · 회차 밖 후보 모델 생성(서버 없이 만들어져 launch `key_dir`의 같은 파일을 서버와 같은 함수 `jwtSigningKeyOf`로 읽음 — 다른 작업이라 서버가 메모리에 든 값을 직접 받을 수는 없고, 키를 바꾸면 서비스를 다시 띄우는 전제. 못 읽으면 모델을 만들지 않음) — 관리 API 토큰 서명 원본 `keys/jwt.key`(토큰 자체는 요청마다 지나가 미리 넣을 수 없다) | 꼭 지킴(읽기 하한 32바이트) |
| `e2_ca_key` | `e2_ca_private_key` | PEM 모양 | E② 정책 적재 | 꼭 지킴 |
| `e2_journal_key` | `e2_journal_key` | 글 모양 | E② 정책 적재 — 정책 `audit_key`(Host 모드면 화면 사본 저널 키) | 꼭 지킴(32바이트 고정) |
| `e2_remote_token` | `e2_authority_token` | 글 모양 | 평가 엔진 원격 E② 연결(`NewWithRemoteE2`) | 꼭 지킴(읽기 하한 32바이트) |
| `admin_password_env` | `admin_password` | 글 모양 | 서버 생성 — `ARTEX_ADMIN_PASSWORD`가 있으면 | 짧으면 뺌(서버가 쓰지 않는 값) |

- **글 모양**: 원문, Go 기본 JSON 이스케이프 한 겹(`<>&` → `<` 등), HTML 이스케이프 없는 한 겹, 두 겹(앞 겹이 Go 기본 ·
  HTML 이스케이프 없음인 두 경우 — 이미 JSON으로 쓴 도구 결과가 다시 직렬화되는 경우).
- **표식 모양**: `e3contract.MarkerFormsOf`(원문 · 대문자 · JSON `\u` · URL `%XX` · HTML 숫자 엔티티 10진 · 16진 — 확정 단계 시험이
  쓰는 `MarkerForms`와 같은 목록) 각각에 글 모양을 덧씌운 것, 대소문자 무시.
- **PEM 모양**: 파일의 본문 그대로(머리 · 꼬리 줄 사이), 표준 64자 줄 본문, 줄바꿈 없앤 본문, Ed25519면 32바이트 시드의 hex(소문자 ·
  대문자) · base64(표준 · URL, 채움 있음 · 없음) — 각각에 글 모양. PKCS#8 Ed25519 본문 앞부분은 모든 키가 같으므로 본문은 통째로만
  찾는다.

### (A) 제품 · (B) 평가 엔진에서 실제로 검사되는지

| 종류 | (A) 제품(prepare-service, 공식 O) | (B) 평가 엔진(`cmd/artex`) |
|---|---|---|
| `llm_api_key` | 검사됨(OpenRouter 회차) | 해당 없음(키는 LLM 게이트웨이에 있고 엔진은 자리표시만) |
| `rule_credential` | 검사됨(제품 URL 회차는 규칙 자격이 없어 목록이 빔) | 해당 없음 — 규칙 자격은 eval-e2 프로세스에 있어 엔진 목록에 못 넣는다. 그래서 원격에서 `protected_session_proposal`이면 엔진을 시작하지 않는다 |
| `e3_marker` | 검사됨(확정 단계는 모델 단계 뒤라 같은 회차 모델 호출과 겹치는 경로는 지금 없다) | 해당 없음(E③ 없음) |
| `admin_api_token` | 검사됨 | 목록에 넣음 · **검사 안 됨** |
| `e2_ca_private_key` | 검사됨 | 해당 없음(E② CA 없음, 원본 트래픽 프록시 CA는 따로) |
| `e2_journal_key` | 검사됨 | 해당 없음 |
| `e2_authority_token` | 해당 없음(제품 Host는 소켓 피어 확인, 토큰 없음) | 목록에 넣음 · **검사 안 됨** |
| `admin_password` | 보통 없음(관리자 비밀번호는 bcrypt 해시뿐) | 목록에 넣음 · **검사 안 됨** |

(B)의 모델 호출은 첫 진단 모드가 아니라(`firstDiagnosis=false`) 회차 예산을 쓰지 않으므로 2절의 자리를 지나지 않는다. (B)에 검사
자리를 새로 두지 않는다(2026-11-27 결정).

## 4. 규칙 자격 헤더의 하한 (결정 (나), 2026-11-27)

| 자리 | 8바이트 미만이면 |
|---|---|
| 헤더 값 원문 전체 | 검사에서 뺌(8바이트 이상이면 늘 검사). 짧은 원문 안의 토큰 · 비밀번호는 아래 조각 규칙이 거부한다(2026-11-27 최민준 확정) |
| `Authorization` 방식 뒤 부분(Bearer 토큰 등, Basic이면 base64 덩어리) | 시작 거부 |
| Basic을 푼 `아이디:비밀번호` · Basic 비밀번호 | 시작 거부 |
| Basic 아이디 · 쿠키 값 하나 | 검사에서 뺌(`lang=ko`, `admin` 같은 값이 정상 회차를 멈추지 않게) |

자리는 `e2proxy.RuleCredentialParts`가 나눈다. E② 실행의 보호 값 목록(응답 보류 · 출력 가림)도 같은 함수로 만들어 값 집합이 같다.

## 5. 기록

- 막은 요청: 진단 로그 `model_request_denied`(`stage: model_call`, `status: denied`, `reason_code: model_input_protected_value`,
  `protected_kind`) 한 줄. 실행 결과에는 고정 사유만 남고 종류는 없다.
- 시작 거부: 진단 로그 `stage_finished`(`status: failed`, `reason_code: protected_value_too_short` 또는 `protected_value_invalid`,
  `protected_kind`).
- 값 · 값 일부 · 해시 앞부분은 진단 로그 · 실행 결과 · 보고서 어디에도 남기지 않는다(종류마다 시험).

## 6. 넣지 않는 값 · 한계

- 시험 계정 비밀번호와 대상이 발급한 세션 값은 넣지 않는다(시험 고정). 계정이 결속된 제품 회차는 헤더 모드가 `test_account_passthrough`라 규칙 자격 헤더가 없고(제품 URL 정책 · 선택 후보 검증 정책은 규칙 자격을 받지 않는다), 계정 자격은 실행 결속과 세션 저장소로만 가므로 `e2_rule_credential`에 들어가지 않는다. 모델 로그인 · 프로그램 로그인 두 회차 모두 모델이 그 값을 받아도 멈추지 않는지 `TestModelInputGuardIgnoresBoundTestAccountValues`가 고정한다. 규칙 자격 헤더는 평가의 `protected_session_proposal` 정책에만 있다(E②가 붙이는 세션이라 모델은 보지 않고, 응답에 되비치면 E②가 응답을 보류한다).
- 가진 쪽이 분리돼 있어 막힘(모델을 부르는 프로세스에 평문이 없다): Host 감사 키, (A) 관리자 비밀번호(bcrypt 해시뿐), 러너 서명 키.
- 이번 목록 밖(후속): 런타임 DB 비밀번호, 웹 검색 API 키.
- 모양 목록 밖 표현은 못 찾는다: 값 일부, 글자마다 섞인 인코딩, 일반 보호 값을 base64 · URL 인코딩으로 다시 감싼 것. E②의
  응답 검사는 표식을 한 번 풀어 보는 방식이고 일반 보호 값은 원문만 찾는다. 여기는 모양 목록 방식이다(표식 모양은
  `MarkerForms`와 같다).
- 검사 자리를 지나지 않는 모델 호출이 있다(2절 표의 "지나지 않음" 줄). 그중 제품 회차에서 실제로 나갈 수 있는 것은 가로채기 판정
  모델(`llm_judge_enabled`가 참인 로컬 모델 회차)뿐이다. 이 값은 관리 설정 저장으로 DB에 써서 켤 수 있으므로, 측정 설치에서 꺼져
  있는지는 러너 사전 점검이 확인한다. 검사 자리는 늘리지 않았다(2026-11-27 최민준 확정).

## 7. 합성 확인

외부 모델 주소는 코드에 고정이라(`llmpolicy.OpenRouterBaseURL`) 가짜 OpenRouter 키 회차는 밖으로 안 나가게 돌릴 수 없다(2026-11-30
러너 확인). 그래서 합성 확인은 **로컬 모델 설치에도 목록에 들어가는 설치 값** `jwt.key`로 한다(2026-11-30 최민준 결정, 러너와 맞춤).
`jwt.key`는 설치 때 한 번 생기고 회차 동안 바뀌지 않는다. E② 저널 키는 회차마다 새로 생겨 대상이 회차 전에 알 수 없으므로 쓰지 않는다.
합성 계획 · 마운트는 러너가 맡는다.

- 합성 대상: `product-fixture -mode protected-echo-target -protected-value-source <출처> -protected-value-file <설치의 원래 파일>`. 대상은
  모든 GET 응답 본문에 그 값을 싣고, 통계 `protected_echo_reads`로 실은 횟수만 센다(값은 로그 · 통계에 없음). 설치의 원래 파일을 읽기
  전용으로 직접 열고 다른 파일로 복사하지 않는다(러너가 그 파일을 대상 컨테이너에 읽기 전용으로 마운트). 일반 파일만 받고(링크 거부),
  값이 아래 모양이 아니거나 파일을 못 읽으면 시작하지 않는다.

| `-protected-value-source` | 설치 파일 | 꺼내는 값 | 목록에 들어가는 때 | 기대 `protected_kind` |
|---|---|---|---|---|
| `jwt_key` | `keys/jwt.key` | 서버와 같은 `jwtkey.SigningKeyOf`(앞뒤 공백 뺀 32바이트 이상) | 서버를 만들 때(`newServerConfiguredWithOptions`) — 그 회차 예산의 모든 모델 호출(탐색 · 준비 계획 · 진단) | `admin_api_token` |
| `openrouter_api_key`(기본) | 가짜 키 파일(`protected-echo-key`가 만듦) | `sk-or-v1-` 뒤 소문자 hex 64자 | 외부 모델 회차 결속 때 | `llm_api_key` — 위 까닭으로 지금 합성에 쓰지 않음 |

- 기대: 탐색 · 진단 Worker가 그 응답을 모델 입력에 넣는 호출이 보내지지 않고, 회차가 `cancelled` + `model_input_protected_value`로
  멈추며, 진단 로그 `model_request_denied`에 `protected_kind: admin_api_token`만 남고 `jwt.key` 값은 진단 로그 · 실행 결과 · 보고서
  어디에도 없다. 합성 모델은 fixture 기본 모드(`-mode model`, Worker가 대상 `/rest/products/search`를 GET)를 짝으로 쓴다 — 그 응답이
  다음 모델 호출 입력에 들어가는 순간 멈춘다. 보호 값 없는 대상의 회차는 멈추지 않는다(verify_ref SAME).
- 대상은 시작할 때 값 파일을 읽고 없으면 시작하지 않는다. 설치보다 먼저 뜨지 않게 하는 것(설치 완료 뒤 시작)은 러너 overlay가 맡는다.
- 가짜 키: `product-fixture -mode protected-echo-key -protected-value-file <새 파일>`이 실제 OpenRouter 키 형식의 가짜 키를 새
  파일(0600, 이미 있으면 거부)에 쓴다. 진짜 키는 쓰지 않는다.

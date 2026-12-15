# 작업대 실데이터 연결 계약 (화면 ↔ 서버)

상태: 결정안(최민준, 2026-11-13). 이동찬 몫이던 계약을 11/13 팀 합의로 최민준이 맡아 정한다. 리뷰는 이동찬, 화면 쪽 확인은 이경준.

작업대 화면 중 예시(mock)로만 도는 것이 서버 계약이 없어 막혀 있었다. 이 문서는 막힌 다섯 가지를 정한다. 이미 서버에 있는 것은 그 경로를 적고, 없는 것은 서버가 낼 응답 모양을 정한다. 화면은 이 모양만 믿고, 모르는 값은 지금처럼 fail-closed(모름·실계정 취급·불명)로 보인다.

| 화면 | 상태 | 이 문서 |
|---|---|---|
| 계정 분류 | **서버 있음** — 지금 연결 가능 | 1절 |
| 접근통제 지도 | **서버 있음** — 지금 연결 가능 | 2절 |
| 전송 통제 정책(읽기) | 새 API(최민준 구현) | 3절 |
| 전송 통제 흐름 | 새 API(최민준 구현), 사유 enum 정렬 | 4절 |
| 커버리지 | 기존 워크플로 snapshot으로 1단계 | 5절 |
| 전송 통제 정책 저장 | 결정: 화면에서 실행 정책을 직접 고치지 않는다 | 6절 |
| 진입 버튼 자리 | 결정 | 7절 |

공통: 3/4절의 새 API는 `GET /api/tasks/{id}/access-map`과 같은 task 경로다. 제품은 이 경로를 작업 결속(`AuthorizeTask`)을 확인한 뒤 그 task의 실행/저장 보고서 서버로 넘기므로(`urlPreparationRuntime.ServeHTTP`), 새 API도 같은 서버(`first_diagnosis_report.go`의 mux)에 둔다. 모든 응답에 명령 원문/URL query/헤더 값/본문/쿠키/토큰/비밀번호/제어 비밀(감사 키/CA 키/권한 토큰)을 넣지 않는다(CLAUDE.md 규칙 2). 예외: §4.1 요청 상세의 헤더/본문 칸은 모델 진단 요청이 대상과 실제로 주고받은 헤더 값/본문(대상 응답, 시험 계정 자격과 세션 값 포함)을 싣는다(2026-11-26 DLP 폐기, 2026-12-14). 제어 비밀과 E③ 표식은 거기에도 넣지 않는다. 승인된 origin/경로/메서드는 비밀이 아니라 운영자가 봐야 하는 승인 범위라 그대로 보인다.

## 1. 계정 분류 — 지금 연결 가능

`web/src/workbench/live/accounts.ts`가 기다리던 "저장 위치·승인 주체(탐색 경계 계약 §9-7)"는 [계정 결정안](../account-login-decision.md) 결정 1·2로 정해졌고 dev에 구현돼 있다(#514·#515).

- **저장 위치**: 대상 등록에 붙은 보호 계정 저널(`accounts/`). 계정은 대상(origin) 단위다.
- **승인 주체**: 그 대상을 승인한 운영자(대상 승인자)만 시험 계정으로 표시한다. 표시는 그 대상 판(revision)에 묶이고, 재승인하면 실계정으로 돌아간다.
- **기본값**: 실계정(`real`). 판단할 수 없으면 실계정이다.

| 요청 | 뜻 |
|---|---|
| `GET /api/product/targets/{id}/accounts` | 목록 `{"accounts": ProductAccount[]}`(계정이 없으면 `accounts` 칸 없음, 라벨 오름차순). 시험 계정 표시 진술(`account_statement`)은 계정 분류 폐지로 싣지 않는다. 외부 전송 동의 문장도 이 목록에 싣지 않는다(설치 단위 동의, 아래 `external-transfer-consent`) |
| `GET /api/product/external-transfer-consent` | 설치 단위 외부 전송 동의 상태(관리자) `{"external_consent": {"required", "statement"?, "consented", "source"?, "consented_by"?, "consented_at"?}}`. `required`가 거짓이면(외부 모델 없음) 나머지 칸 없음. 동의했으면 `source`는 `install`(설치 입력)·`admin`(관리자 화면). 화면 파서 `lib/diagnosis/external-transfer-consent.ts`는 서버 `validProductExternalConsent`와 같은 규칙으로 닫는다. 외부 모델 점검은 동의가 있어야 시작한다(없으면 검토 사유 `external_transfer_consent_required`) |
| `POST /api/product/external-transfer-consent` `{"statement_confirmed": true, "statement_sha256": "…"}` | 관리자 동의를 한 번 남긴다(이미 있으면 먼저 남긴 동의 그대로). `statement_sha256`은 화면이 보인 문장의 SHA-256(소문자 16진수) — 지금 문장과 다르면 409 `statement_changed`(화면은 새 문장을 다시 읽음). 거짓·빈 본문은 409 `statement_required`, 해시 형식 밖은 400, 외부 모델이 없는 설치는 409 `external_transfer_not_installed`. 설치 프로필을 읽지 못하면 조회 · 동의 모두 오류(외부 모델 없음으로 보이지 않음) |
| `POST /api/product/targets/{id}/accounts` `{"label": "..."}` | 등록. 라벨은 소문자·숫자·`_`·`-`만(사용자명·이메일 원문 금지) |
| ~~`POST …/accounts/{label}/mark-test`~~ · ~~`POST …/accounts/{label}/unmark`~~ | 계정 분류 폐지로 없앴다(404). 예전 저널의 표시 · 해제 줄은 서버가 그대로 다시 읽는다(해제 줄은 그때처럼 그 계정 자격을 지운 상태로 남는다) |
| `GET`·`PUT /api/product/targets/{id}/login` | 대상 로그인 방식(경로·형식·필드 이름·세션 위치). 자격 값 없음. **9칸-2a부터 화면은 부르지 않는다**(입력 숨김, API는 9칸-2b까지 남음) |
| `PUT …/accounts/{label}/credential` `{"username","password"}` | 자격 등록(서버 보호 파일, 응답·목록에 값·해시 없음). 사용자명 앞뒤에 공백이 있으면 `invalid_account_credential`(400). 화면도 등록 전에 같은 규칙을 확인한다. 자격은 점검 단위다(아래 "점검 단위 시험 계정 자격"). |
| `DELETE …/accounts/{label}/credential`(본문 없음 또는 `{}`) | **그 계정만 자격 철회**(#982 — 예전 표시 해제가 하던 일). 감사 저널에 `credential_clear` 줄을 남기고 자격 파일과 실행 · 결속 디렉터리의 그 계정 사본을 지운다. 그 계정을 결속한 실행은 다음 확인에서 멈추고(새 송신 정지), 다음 회차에는 결속하지 않는다. 응답 `{"account": ProductAccount}`(`credential_configured` 없음). 자격이 없으면 기록 없이 그대로, 철회된 대상에도 받는다(더 안전한 쪽). 화면은 '자격 지우기' 버튼(계정 A · B 상자와 다른 계정 줄) |

**점검 단위 시험 계정 자격(사용자 결정 2026-12-15 "점검이 끝나면 자격을 자동으로 지우고, 매번 새로 넣게 하기", 같은 날 "이행 점검까지는 그 저장된 계정으로 하고 새 점검에는 새로운 계정을 등록").** 점검 하나는 최초 회차(탐색 · 진단)와 그 뒤 운영자가 고르는 재현 · 검증(선택 후보 검증 · 접근통제 후속 검토 · 이행점검)이다. 최초 회차가 시작될 때 준비 서비스가 그 회차가 결속을 고를 때 본 대상의 저장 자격(검증 전용 포함, 라벨 · 자격 해시만 — 값 없음)을 그 점검의 자격으로 보호 상태 디렉터리(`credential-rounds.json`)에 적는다(고른 뒤 다시 넣은 자격은 적지 않는다). 회차가 끝나도 지우지 않는다 — 재현 · 검증은 같은 자격으로 모델이 다시 로그인한다. 같은 대상에 새 점검을 만들 때(`POST …/drafts`, 멱등 재요청 제외) 그 자격이 아직 그대로면 서버가 지운다. 지우는 일은 위 `DELETE`와 같다: 감사 저널에 `credential_clear` 줄(행위자 `system`, `stage` `new_inspection`, `run_ref` `run-<그 자격을 쓴 최초 회차 작업>`, 지운 자격 판 해시 — 값 없음)을 남기고 자격 파일과 결속 · 실행 디렉터리 사본을 지우며, 역할 진술은 재확인 필요가 된다([다계정 인가 계약](multi-account-authorization.md) §2-1). 그 사이 운영자가 다시 넣은 자격(자격 판이 다름)은 새 점검 자격이라 지우지 않는다. 같은 대상에 아직 묶인 실행(이전 점검의 재현 · 검증 등)이 있으면 그 실행을 `account_binding_changed`로 멈추지 않게 바로 지우지 않고 물린 자격으로 둔다 — 새 점검을 포함한 어떤 새 결속도 그 자격을 고르지 않고, 대상의 마지막 실행이 풀릴 때(그 전에 준비 서비스가 재시작되면 다음 시작 때) 지운다. 저널을 쓰지 못하면 점검을 만들지 않는다(`unavailable`). 점검 자격 기록 파일을 쓰거나 읽지 못하면 로그만 남긴다(그 자격은 다음 점검에 한 번 더 쓰인 뒤 그다음 점검 때 지워진다). 계정 목록은 이미 점검에 쓴 자격에 `credential_used_by_inspection: true`를 싣는다(자격이 있을 때만). 새 점검 화면은 그 자격을 저장된 시험 계정으로 세지 않아 "저장된 시험 계정이 없습니다"로 새로 넣게 하거나 '로그인 없이 점검'을 고르게 한다. 새 점검 계정 줄은 자격이 없는 계정에 '역할 다시 확인' 딱지를 달지 않는다(넣어 저장하면 칸의 역할이 진술된다).

화면(`TargetAccountsLive` '시험 계정', 2026-11-21 · 11-26 분류 폐지): 대상을 고르면 계정마다 자격을 입력한다. 대상 로그인 방식(9칸) 입력 상자는 9칸-2a(#1027)에서 시험 계정 화면 · 새 점검 계정 칸 둘 다에서 숨겼다 — 모델이 직접 로그인하고(11/26 결정) 계정 붙은 #950 후보는 9칸이 있어도 검증하지 않는다. 상자 코드(`TargetLoginForm`)와 `login_method_missing`을 읽는 코드는 9칸-2b에서 걷는다. 자격 칸은 React 상태에 두지 않는 비제어 입력이고 보낼 때 한 번 읽고 바로 비운다(실패·형식 밖도). URL·브라우저 저장소·로그에 넣지 않는다. 브라우저 비밀번호 관리자에 들어가지 않게 form 제출을 쓰지 않고 `autoComplete="off"`·관리자 무시 표시를 단다(모든 브라우저가 저장 제안을 안 한다고 보장하지는 않는다). 비밀번호가 E② 보호 값 하한(6바이트)보다 짧으면 서버는 저장하지만 실행 때 그 계정으로 로그인하지 않으므로, 등록 뒤 라벨과 함께 따로 알린다(값 없음). 등록 여부는 목록의 `credential_configured`가 참일 때만 '자격 등록됨'이다. 쓰기 실패는 서버 사유 코드를 한국어 문구로 보인다.

`ProductAccount`: `label`, `registered_by`, `registered_at`(등록 시각 — 목록은 라벨순이라 등록 순서는 이 값으로 본다), `credential_configured`(bool, 값 없음), `login_method_missing`(아래, 9칸-1부터 서버가 내지 않음). 예전 분류 칸(`classification`·`reason`·`classified_by`·`classified_at`·`marked_revision`)은 싣지 않는다.

계정마다 배운 로그인 방법 `login_method`(`state` `none`·`learned`·`verified`, 언제·근거·값 없는 방법)를 싣는다. 칸 이름·값·모양은 [모델 로그인 시도 기록 계약](model-login-attempts.md) §6-1-3이다(모델 로그인 PR에서 서버·웹 파서를 같이 고침). 화면은 자격이 등록된 계정 줄(새 점검 시험 계정 A · B, 다른 계정 목록)에 꼬리표 하나만 붙인다: `verified`='로그인 방법 검증됨', `learned`='로그인 방법 배움', `none`='로그인 방법 아직 없음', 형식 밖='로그인 방법 확인 못 함', 칸 없음=꼬리표 없음. 배운 단계 · 시각 · 방법 칸 이름(메서드 · 경로 · 형식 · 세션 이름)과 검증 시각 · `cleared_reason` 설명은 마우스를 올렸을 때만 보인다(seam `loginMethodBadge`).

9칸-1부터 서버는 `login_method_missing`을 내지 않는다(계정 목록 · 계정 변경 응답 둘 다). 자격이 있으면 대상 로그인 방식이 없어도 결속하고 모델이 직접 로그인한다. 실제 결과는 회차 `account_auth`다. 이 칸을 읽는 화면 정리는 9칸-2b다(9칸-2a는 입력 숨김 · 사유 문구만).

계정 분류 폐지(사용자 결정 2026-11-26, [모델 로그인 시도 기록 계약](model-login-attempts.md) §0): 프로그램은 계정을 시험 · 실계정으로 나누지 않고, 서버는 자격이 저장된 등록 계정을 회차에 결속한다(#967). 화면은 `label`·`registered_at`·`credential_configured`·`login_method_missing`만 읽는다. 새 점검 · 진행 화면의 '시험 계정 있음'(`lib/diagnosis/target-account-presence.ts`)도 `credential_configured`가 참인 계정 수로 센다. 서버도 표시 · 해제 API와 분류 칸 · 표시 진술을 걷었다(#972 뒤 서버 PR). 실행에서 계정별 로그인 결과는 실행 결과 `account_auth` 칸이다([실행 결과 계약](run-outcome-states.md) 3.4).

## 2. 접근통제 지도 — 지금 연결 가능

`GET /api/tasks/{id}/access-map`([읽기 계약](access-map-read.md))이 있다. 웹 `getAccessMap(taskId)`도 이미 이 경로를 읽고 `mapApiAccessMap`으로 바꾼다. 화면(`UrlAccessMapLive`)이 지금 `null`(예시)을 넘기는 자리에 현재 점검의 task id(워크플로 snapshot의 `task_id`)를 넘기면 켜진다. 서버가 범위를 하나로 확인하지 못하면 409이고, 화면은 가짜 지도 대신 오류를 보인다.

## 3. 전송 통제 정책 읽기 — 새 API

`GET /api/tasks/{id}/control-policy`

그 task 실행에 결속된 전송 통제(E②) 정책의 표시용 투영이다. 정책은 실행마다 서버가 대상 승인 판과 설치 상한에서 만들고 지문으로 결속한 것이고, 이 응답은 그것을 읽기만 한다. 실행이 아직 결속되지 않았으면 404, 정책 파일이 결속 지문과 다르면 409이다.

```json
{
  "format": "abc2lab.control-policy-view/v1",
  "policy_ref": "scope-target-…",
  "policy_revision": "…",
  "policy_fingerprint_sha256": "…",
  "approval_mode": "preauthorized_scope",
  "header_mode": "preserve",
  "valid_from": "2026-11-13T00:00:00Z",
  "valid_until": "2026-11-13T04:00:00Z",
  "rules": [
    {"ref": "target-path-a", "purpose": "", "origin": "https://shop.example", "connect_ip": "10.0.0.5",
     "path_prefix": "/api", "path_scope_ref": "readonly-path-a", "methods": ["GET", "HEAD", "POST"], "tls_pinned": true}
  ],
  "limits": {"max_requests": 64, "max_attempts": 200, "max_concurrent": 1, "max_body_bytes": 65536,
             "max_response_body_bytes": 16777216, "request_timeout_ms": 5000},
  "accounts": ["tester-a"],
  "audit_bound": true
}
```

- `approval_mode`는 Go 값 그대로다: `preauthorized_scope`(자동·일반), `workbench_selective_v1`(사용자 승인 모드), `confirm_every_request`. 웹 `control-policy.ts`의 `confirm_every`·`workbench_v1` 키는 이 값으로 바꾼다.
- `header_mode`: `preserve`(모델 자격 헤더 거부), `test_account_passthrough`(시험 계정 실행). 인증된 계정이 하나도 없어 실행이 preserve로 묶였는지는 `account_auth`를 본다.
- `rules[].purpose`가 `auth_prep`이면 인증 준비(로그인) 전용 규칙이고 모델 요청은 쓰지 못한다. 화면은 따로 표시한다.
- `tls_pinned`: https 대상은 true(SPKI 고정), http 대상은 false.
- `accounts`: 이 실행에 결속된 시험 계정 라벨만. 자격·세션 값은 없다.
- `audit_bound`: 감사 키가 결속됐는지 여부만. 키 경로·해시는 없다.
- `limits.e3_confirmation_requests`·`limits.e3_confirmation_timeout_ms`(선택, 둘이 같이): E③ 확정 단계 몫. 모델 단계와 따로 떼어 둔 대상 요청 수와 시간이다. 제품 실행 정책은 늘 둘 다 싣고, 확정 단계가 꺼진 회차(선언·시험 계정 없음)는 둘 다 0이다. 칸이 없으면 몫을 정하지 않은 이전 회차이고, 0과 섞지 않는다. 0이 아니면 둘 다 양수이고, 요청 몫은 `max_requests`의 1/4 이하다.
- 넣지 않는 것: 자격 파일 pin·CA·helper·상태 디렉터리 경로, 감사 키 pin, 평가 문맥.

규칙의 선택 칸 `path_match: "exact"`는 query 없는 단일 `path_prefix` 경로만 승인한다. 생략은 기존 경로 조각 접두다. `null`·빈 값·미지원 모드는 거부한다. 대상 등록/준비 scope의 `=/` 표현과 정책·내용 지문·감사 `rule_ref` 결속은 [정확 경로 승인 계약](exact-path-approval.md)을 따른다. 화면 파서는 이 칸과 정확/접두 구분을 먼저 지원한 뒤 exact 등록을 연다. 기존 prefix 응답에는 이 칸이 추가되지 않는다.

## 4. 전송 통제 흐름 — 새 API와 사유 enum

`GET /api/tasks/{id}/e2-flow` · `GET /api/tasks/{id}/e2-flow?after=<index>`

제품 화면의 누계는 검증된 화면용 v2 저널(화면 사본) 전체를 기준으로 한다. Host 모드에서는 호스트 v3 저널의 E③ 확정 단계 사건도 이 사본에 화면 투영으로 실린다(2026-11-25, 그 전 회차의 사본에는 없다). 투영은 호출·시도 식별자, 프로그램 종류(`e3_identity`·`e3_create`·`e3_read`), 결정, 송신 단계 칸(`request_written`과, 사본 검증이 정합을 보는 `forward_attempted`·`response_received`·`response_complete`·`not_sent`), 상태 코드와 모든 행이 가지는 범위·정책 판·규칙 참조·순번·사유·시각만 담는다. E③ 감사 칸(`E3Audit`)·메서드·명령 참조는 싣지 않으므로 확정 줄의 `method`는 빈 값이다. 순번은 사본 자체 순번이다. 판정·근거 검증은 계속 Host v3 저널만 쓰고, 확정 투영 행은 화면 사본 검증(`e2proxy.VerifyScreenJournalEvents`)만 받는다(일반 v2·v3·평가 검증은 거부). 저장된 `diagnosis-run`의 실행 누계에도 포함된다. 호출 목록의 페이지 제한은 화면 누계에 영향이 없다. 시도는 고유 시도 ID의 결과 사건을 세므로 호출 마감이나 제어 사건이 시도 수를 더하지 않는다.

`X-Jindo-E2-Model-Writes: 1` 헤더를 보낸 클라이언트에는 검증된 응답에 `model_writes`를 추가한다. 운영자가 다음 점검 전 대상을 확인할 때 쓰는 읽기 전용 요약으로, 모델 단계 POST·PUT·PATCH·DELETE만 시도 ID로 센다. `responded_2xx`는 2xx 응답을 받은 수이며 객체 생성 여부는 알 수 없다. `unverified`는 송신했을 수 있으나 2xx 응답이 확인되지 않은 수다. 송신 전 거부, 송신하지 못한 연결 실패, 인증 준비·갱신, E③ 쓰기는 포함하지 않는다. 기존 E③ 리셋 기록이나 운영자 확인의 효력을 이 요약으로 바꾸지 않는다.

검증된 응답에는 `target_requests`가 늘 붙는다(2026-11-25 사용자 지시). 작업대 '보낸 요청' 총계와 마우스 올림 내역에 쓰는 대상 요청 수다. 기존 `counts`·화면의 진단 흐름 `counts.sent`는 그대로 둔다.

| 칸 | 뜻 | 출처 |
|---|---|---|
| `model` | 모델이 진단 단계에서 보낸 요청 | 검증한 E② 저널의 결과 행 중 `request_written`이고 프로그램 호출이 아닌 시도 수 |
| `login` | 프로그램 로그인(인증 준비 `auth_prep` + 세션 다시 받기 `refresh_session`) + 모델 로그인의 프로그램 대조 요청 `login_contrast`(사용자 결정 2026-11-26) | 같은 저널, 같은 기준 |
| `confirmation` | 확정 단계(E③) 요청 | 같은 저널, 같은 기준. Host 모드 화면 사본의 확정 투영 행(E③ 프로그램 호출)을 센다. 그 전 회차의 사본에는 확정 행이 없어 0이다 |
| `unclassified` | 이 판이 모르는 프로그램 호출 종류가 보낸 요청 | 같은 저널. 0이 아니면 `total`은 `null`이다(모르는 종류를 다른 내역에 넣지 않는다) |
| `exploration` | 탐색 단계에서 탐색 경계를 지난 대상 요청 | 회차 상태 디렉터리의 `exploration-requests.json`(탐색 경계가 세션 마감 때 확정한 `target_requests`, 진단 E② 예산에서 빼는 그 몫). 탐색 중이면 경계가 지금 보고하는 수 |
| `exploration_state` | `none`(탐색 단계 없음을 기록함, 0) · `running`(탐색 중) · `closed`(경계 확정) · `not_run`(열지 않음, 0) · `unknown`(경계가 확정하지 못함, 기록이 없거나 못 읽음) | 탐색 단계가 없는 회차도 `none`을 기록한다. 기록이 없으면 탐색 시작 전·쓰기 실패·이 칸 이전 회차라 `unknown`이다 |
| `total` | `model + login + confirmation + exploration` | 탐색 수를 모르거나 `unclassified`가 0이 아니면 `null` |

- 세 갈래는 이 응답 하나에서 같은 시점에 읽는다(저널 검증·탐색 기록·경계 조회를 한 요청 안에서). 시도마다 결과 행 하나만 센다(`counts`와 같은 규칙).
- 모르는 수는 0으로 바꾸지 않는다: `running`인데 경계가 이 회차 세션을 보고하지 않거나, `unknown`이면 `exploration`·`total`은 `null`이다.
- `exploration-requests.json`은 감사 기록이 아니라 표시용이다. 기록을 쓰지 못해도 진단은 멈추지 않고 화면 총계만 모름으로 보인다. 바뀔 수 있는 기록(`running`)에는 수를 담지 않는다. 끝 기록을 쓰지도 지우지도 못해 `running`이 남아도 확정 수로 읽히지 않는다(시험 `TestExplorationStageWriteFailureNeverReadsKnownCount`).
- 시험: `TestE2FlowTargetRequestsMatchJournalAndExplorationRecord`(내역이 저널에서 따로 센 수·탐색 기록과 같고 합이 맞음), `TestE2FlowTargetRequestsExplorationStates`.

그 task의 전송 통제 감사 기록(실행 결속 디렉터리의 저널, HMAC 체인 검증 뒤)을 호출(call) 단위로 묶은 투영이다. 저널 검증이 실패하면 사건을 하나도 보이지 않고 `journal: "invalid"`로 답한다(일부만 보이고 "정상"으로 보이게 하지 않는다).

**저널 없음(`journal: "none"`, 2026-11-27 사용자 결정)**: 실행은 결속됐지만 E② 저널이 아직 없으면(저널은 첫 진단 작업이 E②를 잡을 때 만든다 — 탐색·계획 중이거나, E②를 한 번도 잡지 않고 끝난 회차: 탐색 실패·의도 0·범위 선택 대기 중 시간 상한 등) 404가 아니라 200으로 `journal: "none"`을 준다. 호출은 빈 목록, `counts`는 모두 0, `last_index` 0, `more` 거짓, `omitted_calls` 0이고, `target_requests`는 진단 갈래(`model`·`login`·`confirmation`·`unclassified`)가 0이고 탐색 수는 탐색 기록 그대로다(`exploration_state` 규칙 같음). 헤더로 모델 쓰기 요약을 청하면 `model_writes`도 0으로 싣는다. 그래서 E②를 거치지 않고 끝난 회차의 '보낸 요청'도 탐색 요청 수로 보인다(이전에는 404라 '읽기 실패'). 실행 결속 전(실행 디렉터리·정책이 없음)은 지금처럼 404다. 화면은 `none`을 '진단 요청 전·아직 전송 통제 기록이 없음'으로 보이고 10초마다 다시 읽는다(문구는 이경준). 끝난 회차(`completed`·`cancelled`·`failed`)는 저널이 더 생기지 않으므로 '진단 요청 없이 끝나 전송 통제 기록이 없음 — 진단을 하지 않았다는 뜻이고 취약점이 없다는 뜻은 아님'으로 보이고 탐색 수를 알면(`exploration_state: closed`) 탐색 요청 수를 덧붙이며 다시 읽지 않는다. 끝난 회차의 404(결속 전에 끝남)도 다시 읽지 않는다. 끝난 회차의 `verified` 저널도 끝 페이지까지 읽으면 다시 읽지 않는다. 보는 중에 회차가 끝나면 한 번 더 읽고 멈춘다. 요청 전체 기록·요청 상세(아래)의 `not_journaled` 404는 그대로다(아래 '취득 기록'이 있는데 저널이 없으면 `journal_invalid` 409).

**취득 기록으로 `none`과 무효를 가른다(2026-11-27 결정, #983 리뷰 P1)**: 실행은 E②를 잡을 때 화면용 저널(`state/events.jsonl`)을 만들기 **전에** 취득 기록 `state/e2-acquire.json`(`version: "e2-acquire/v1"`, 실행 `scope`, `policy_revision`)을 배타 생성·fsync한다. 남기지 못하면 저널을 만들지 않고 E②를 잡지 않는다([실행 준비](../../server/e2_http_factory.go)). E②를 잡는 곳은 첫 진단 작업 준비(`PrepareWork`) 하나뿐이고, 탐색이 회차 요청 예산을 다 써 예산 한도로 마감한 실행과 마감·확정 단계는 E②를 따로 잡지 않는다. 그래서 `none`은 **저널도 취득 기록도 없을 때만** 준다. 취득 기록은 있는데 저널이 없으면(지워졌거나 만들지 못함) 사건·`target_requests` 없이 `journal: "invalid"`로 답한다(감사 기록 누락을 '진단 요청 전'으로 보이지 않는다). 취득 기록이 없다고 확인하지 못한 경우도 `none`으로 답하지 않는다. 취득 기록은 감사 기록이 아니고(HMAC 없음) 허용 판단·송신·계수에 쓰지 않는다. **한계**: 이 기록이 생기기 전 판으로 돈 실행은 취득 기록이 없어, 저널이 없어진 경우를 `none`과 구분하지 못한다. 저널과 취득 기록이 함께 없어진 경우도 같다(독립 저장소 대조는 아래 '신뢰 체크포인트 연결' 후속의 몫).

현재 [제품 조회](../../cmd/first-controlled-diagnosis/url_live_views.go)는 감사 키 pin과 읽은 저널의 HMAC 체인을 검증한다. `VerifyJournalEvents`에 신뢰 체크포인트를 전달하지 않아 끝 행이 삭제된 유효 접두부도 `journal: "verified"`로 표시될 수 있다.

**후속 PR — 제품 `e2-flow`에 신뢰 체크포인트 연결.** 회차별 최종 체크포인트는 저널과 쓰기 권한·보존이 분리된 [내구 감사 체크포인트 저장소](e2-audit-journal.md)에 보관하는 방향으로 연결한다. 서버가 해당 회차 `Scope`와 `JournalID`의 현재 epoch·head·마감 상태를 인증된 경로로 읽고, 같은 저널 사본을 `VerifyJournalEvents(..., checkpoint)`에 전달한다. 완료 회차는 `sealed` 최종 head를 기준으로 대조한다. 체크포인트 조회 실패·불일치·끝 행 삭제 시 사건을 반환하지 않는지를 후속 PR에서 검증한다. 실행 디렉터리에 저널과 함께 놓인 체크포인트와 `e2export`의 `checkpoint.json`은 오프라인 검증 자료로 다룬다. 기존 회차와 진행 중 조회의 표시 방식은 연결 PR에서 정한다.

**커서**: 기준은 감사 저널 사건 번호 `Event.Index`다(사건마다 1씩 오른다. 시도 번호 `sequence`가 아니다 — 한 시도의 `intent`·`result` 사건은 같은 `sequence`를 쓰고 `control`·`call_closed`에는 시도 번호가 없다).

- `after` 없음(처음 조회): 가장 최근 호출 200개를 그 호출의 모든 사건으로 묶어 준다. 더 오래된 호출이 있으면 `omitted_calls`에 그 수를 적는다(이 오래된 호출은 다시 받을 방법이 없다 — 화면은 "이전 호출 n개 생략"으로 보인다). `last_index`는 검증한 마지막 사건 번호다.
- `after=N`: 번호가 N보다 큰 사건만 오래된 것부터 최대 1000개 준다. 이미 받은 호출의 이어지는 사건이면 같은 `call_ref`로 온다. `last_index`는 이번 응답에 넣은 마지막 사건 번호이고, `more: true`면 남은 사건이 있으니 바로 `after=last_index`로 다시 부른다. 넣은 사건이 없으면 `last_index`는 N 그대로다.
- 화면은 `call_ref`로 호출을 합치고, 같은 `attempt_id`의 시도 행은 더 큰 `index`의 행으로 바꾼다. 다음 조회는 늘 직전 응답의 `last_index`로 한다.

```json
{
  "format": "abc2lab.e2-flow-view/v1",
  "journal": "verified",
  "last_index": 41,
  "more": false,
  "omitted_calls": 0,
  "counts": {"attempts": 12, "allowed": 9, "denied": 2, "unsupported": 1, "forward_attempted": 9,
             "responses": 8, "unknown": 1, "transient": 0, "withheld": 0, "calls": 3},
  "calls": [
    {"call_ref": "call-…", "intent_id": 4, "closed": true, "closed_index": 41,
     "attempts": [
       {"attempt_id": "…", "index": 40, "sequence": 7, "stage": "result", "method": "POST", "rule_ref": "target-path-a",
        "path_pattern": "/api/orders/789", "decision": "allowed", "reason": "unknown",
        "forward_attempted": true, "request_written": true, "response_received": false, "response_complete": false,
        "status_code": 0, "response_truncated": false, "at": "2026-11-13T01:02:03Z"}
     ]}
  ]
}
```

- `index`는 그 시도 행을 만든 마지막 사건 번호다(`intent`만 있으면 그 사건, `result`가 오면 `result` 사건). `closed_index`는 호출 마감 사건 번호다(아직 열려 있으면 칸 없음).
- `status_code`가 0이면 응답을 받지 못한 것이다(화면 "응답 없음").
- `path_pattern`은 그 시도에서 E②가 본 실제 요청 경로 원문(정규화한 요청의 `url.URL.EscapedPath()`, 예: `/api/orders/789`)이다(2026-11-30 사용자 결정: 운영자 화면은 실제 관찰 경로를 `{id}` 등으로 가리지 않는다). 숫자·UUID·이름·인코딩 조각을 그대로 두고 디코드·재정규화하지 않는다. query·fragment·헤더·본문은 싣지 않는다. 거부된 시도도 관찰 경로가 있으면 싣되 보낸 요청으로 표시하지 않는다(`decision`·`forward_attempted`·`request_written` 그대로). 요청 URL을 만들지 못한 시도는 비운다(경로를 지어내지 않는다). 우리 보호 값(제어 비밀·E③ 표식: 회차 모델 입력 보호 목록과 실행 기록 가림 값)이 경로 원문이나 percent 디코드를 반복한 모양에 있으면 원문 전체를 싣지 않고 `/{protected}`를, 2048바이트를 넘으면 `/{too_long}`을 자리 표시로 둔다(EscapedPath는 `{`를 `%7B`로 내므로 실제 경로와 겹치지 않는다). 16회 뒤에도 디코드되면 원문을 싣지 않는다. 시험 계정 사용자명·비밀번호·발급 세션은 보호 값이 아니다(2026-11-26 DLP 폐기). E② 경계가 시도 ID와 함께 실행 상태 디렉터리의 0600 표시용 파일(`attempt-patterns.jsonl`)에 기록한다. 원문 행은 새 표시 버전 `display_version: 3`과 새 칸 `observed_path`(원문) 또는 `path_withheld`(`protected`·`too_long`·`invalid`, 원문을 싣지 않은 사유) 중 하나로 쓴다. 이전 버전(`display_version: 2`의 승인 틀 표시·버전 없는 행)의 `path_pattern`은 원문이 아니므로 v3으로 다시 해석하지 않는다: v2는 검증된 틀 그대로, 그 이전은 슬래시 구조만 남겨 이전 기록의 가린 틀로 보인다. 과거 회차는 다른 기록으로 원문을 추정해 채우지 않는다. 기록이 없거나 형식이 맞지 않거나 같은 시도 ID가 중복되면(두 칸이 함께 있음·모르는 사유·모르는 버전·원문 모양 아님) 비운다. 이 값은 승인 범위 판정이나 감사 검증에 쓰지 않는다. 흐름 응답은 기존 엄격 파서를 위해 칸을 늘리지 않으며, 상세 수준은 아래 요청 목록·상세의 `path_detail_state`가 같은 판독 경계(`attemptPathOf`)로 준다.
- R1 객체 결속을 위해 위 0600 **내부 시도 기록** v3에는 쿼리 원문 `observed_query` 또는 원문을 싣지 않은 사유 `query_withheld`를 추가한다. 쿼리가 없는 새 행에는 `query_absent: true`를 남긴다. 비어 있는 `?`는 `query_withheld: invalid`다. 경로를 싣지 못한 행에는 쿼리 칸도 싣지 않는다. 원문은 2048바이트·UTF-8·형식·보호 값 검사를 거친다(보호 값은 원문과 반복 디코드 모양 모두 검사). 이전 v3 행의 쿼리 부재는 확인할 수 없어 경로 ID 읽기 비교에 쓰지 않는다. `path_pattern`·요청 목록·상세·흐름 API에는 쿼리 원문을 출력하지 않고, E② 승인·감사·계수에도 쓰지 않는다.
- `stage`: `intent`(보내기 전 판정) · `result`(송신 결과) · `control`(실행 통제 사건) · `call_closed`(호출 마감).
- `decision`: `allowed` · `denied` · `unsupported`.
- `reason`: 아래 16개 중 하나. 웹 `e2flow.ts`의 옛 enum(#183 제안 값)은 이것으로 바꾼다.

| reason | 화면 분류 | 화면 문구 |
|---|---|---|
| `complete` | 허용 | 응답 받음 |
| `withheld` | 허용(응답 보류) | 응답 보류·잘림 |
| `policy_denied` | 차단 | 정책 밖(범위·메서드·위험 요청) |
| `workflow_paused` | 차단 | 진단 흐름 일시정지로 대기 중 요청이 만료되거나 취소됨 |
| `unsupported` | 차단 | 지원 안 하는 요청 |
| `invalid` | 차단 | 잘못된 요청 |
| `budget_exhausted` | 차단 | 예산 소진 |
| `attempt_limit` · `denial_limit` · `transient_limit` · `unknown_limit` | 차단 | 호출 상한 |
| `closed` | 차단 | 실행 닫힘 |
| `expired` | 차단 | 승인 만료 |
| `revoked` | 차단 | 승인 철회 |
| `transport_failed` | 송신 실패 | 대상 연결 실패(보내지 않음) |
| `audit_failed` | 불명 | 감사 기록 실패 |
| `unknown` | 불명 | 결과 불명(대상이 받았을 수 있음) |

intent 행의 `complete`는 송신 전 감사의 초기 값이며 응답 성공이 아니다. 결과 사건이 없으면 송신·쓰기·응답 여부를 미확인으로 표시하고, 응답 받음/송신 없음으로 단정하지 않는다.

분류 규칙(fail-closed): "차단"은 `forward_attempted`가 false일 때만이다. 송신을 시도한 뒤의 거부·실패는 불명으로 보인다. 모르는 `reason`·`stage` 값은 불명이다. `transport_failed`는 대상에 닿지 않은 송신 실패이고 결과 불명과 따로 보인다(C02). 이 사유의 `forward_attempted=true`는 연결 시도를 포함하며 요청 송신의 증거가 아니다. `request_written=false && response_received=false`이면 연결 시도 여부와 관계없이 송신 실패로 표시한다. 연결 뒤 끊김은 서버가 `unknown`으로 남긴다.

### 4.1 요청 전체 기록과 요청 상세 (2026-11-25)

e2-flow와 같은 결속/정책 확인을 지나, 검증한 E② 저널만 읽는 두 경로다. 끝난 점검도 회차 디렉터리가 남아 있는 동안 읽힌다(작업 권한 확인은 점검 상태와 무관하다). 그 운영자/그 작업만 받는다(브리지 작업 권한 → 실행 쪽 작업 결속 확인). 저널 형식은 바꾸지 않는다(합성 확인의 저널 대조 기준선/동결, 사용자 결정). 헤더/본문은 저널이 아니라 시도별 화면용 요청/응답 기록에서 읽는다(아래, 2026-12-14).

**전체 기록** `GET /api/tasks/{id}/e2-flow/requests?cursor=&limit=` (형식 `abc2lab.e2-flow-requests/v1`)

- 줄: 대상에 요청을 보낸 시도(결과 행이 `request_written`)만, 시도마다 마지막 결과 행 하나, 저널 순서. 모양은 흐름 이벤트 줄과 같다: `at`·`kind`·`method`·`path`(시도별 화면용 경로: 실제 요청 경로 원문, 이전 회차는 가린 틀)·`status`·`call_ref`·`attempt_id`, 그리고 쪽 넘김용 `index`.
- `kind`: `request`(모델 진단 요청) · `auth_prep` · `refresh_session`(프로그램 로그인) · `login_contrast`(프로그램 대조 요청, 모델 로그인 성공 확인용 세션 없는 GET) · `confirmation`(E③ 확정) · `unclassified`(이 판이 모르는 프로그램 호출 종류).
- `total`: 보낸 시도 전체 수다. e2-flow `target_requests`의 `model + login + confirmation + unclassified`와 같다(시험 `TestE2RequestsPagesMatchFlowTargetRequests`). 탐색 요청은 E② 저널에 없어 여기 없다.
- `limit` 기본 100·최대 200, `cursor`는 앞 쪽 마지막 줄의 `index`다. 다음 쪽이 있으면 `next_cursor`가 붙는다. 그 밖의 조회 조건·중복·형식이 틀린 값은 400이다.

**요청 상세** `GET /api/tasks/{id}/e2-flow/requests/{call_ref}/{attempt_id}` (형식 `abc2lab.e2-flow-request/v1`, 조회 조건 없음)

- 칸: `kind`·`index`·`at`·`method`·`path_pattern`·`path_detail_state`·`rule_ref`·`decision`·`reason`·`status_code`·`forward_attempted`·`request_written`·`response_received`·`response_complete`·`response_truncated`. 그 시도의 마지막 결과 행(없으면 의도 행)이다. 보내지 않은 시도도 저널에 있으면 열린다.
- `path_detail_state`는 전체 요청 기록의 각 줄과 요청 상세에서 같은 기준으로 실린다. v3 원문 행이면 `"exact"`, 이전 버전 가린 틀이면 `"pattern_only"`, 기록이 없거나 손상·형식 불일치·파일 상한 초과이거나 원문을 싣지 않은 행(`/{protected}`·`/{too_long}`)이면 `"unavailable"`이다. 세 조회(흐름 시도 행·목록·상세)는 같은 시도에 같은 경로를 보인다. 목록의 `path`와 상세의 `path_pattern`은 2048바이트 이하다. 값을 조회 시 계산하며 과거 기록의 원문은 복원하지 않는다. 화면은 상태 필드가 없는 이전 서버 응답도 받는다. 흐름 `GET …/e2-flow`는 기존 엄격 파서를 위해 응답 칸을 유지한다. 화면용 경로는 승인 권한이나 감사 증명의 근거가 아니며, 공식 평가용 경로 가림(`pathmask.Mask`, `E2AttemptPathsFile`, `scripts/eval/path_mask.py`)은 바뀌지 않는다.
- `request_headers`/`request_body`/`response_headers`/`response_body`(2026-12-14): E② 저널은 헤더/본문을 저장하지 않는다. 대신 모델 진단 요청(`kind: request`)이 대상에 실제로 쓰이면(`request_written`) E② 경계가 결과 영수증을 감사 기록한 뒤 실행 상태 디렉터리의 표시용 디렉터리 `attempt-exchanges/`(0700)에 시도마다 0600 파일 `<attempt_id>.json`을 새로 만든다(링크를 따라가지 않고, 같은 시도 파일을 덮지 않는다. 형식 `server.E2AttemptExchangeRow` version 1). 요청은 실제로 보낸 헤더(E②가 붙인 시험 계정 세션, 규칙 자격 헤더, `X-ABC2LAB-E2-Attempt` 포함)와 본문, 응답은 도구(모델)에 돌려준 표현(보호 값 가림, 본문 상한 자름 뒤)이다. 대상 응답과 시험 계정 자격/세션 값은 가리지 않는다(2026-11-26 DLP 폐기). 우리 보호 값은 남기지 않는다: 먼저 실행 기록 가림 값(제어 비밀/E③ 표식)을 `[REDACTED]`로 바꾸고, 그래도 회차 모델 입력 보호 목록이나 가림 값에 걸리는 헤더 값은 `[REDACTED]`, 본문은 싣지 않고 `withheld`(`protected`)다. 본문은 앞 32KiB, 헤더는 이름과 값 길이 합 16KiB까지만 싣고 넘으면 `truncated`다. 이 기록은 허용 판단/송신/감사/계수/평가 회차에 쓰지 않고 평가 회차에는 만들지 않는다. 프로그램 요청(인증 준비/갱신/대조/학습 로그인/E③ 확정/후속 읽기)은 남기지 않는다.
  - 기록이 있는 보낸 시도: 헤더 칸 `{"state":"stored","headers":[{"name","value"}…],"truncated"?}`(이름순, 같은 이름은 보낸 순서), 본문 칸 `{"state":"stored","text":"…","size":n,"truncated"?}`(빈 본문은 `text: ""`/`size: 0`) 또는 `{"state":"withheld","reason":"protected"|"binary","size":n}`(UTF-8 글이 아닌 본문은 `binary`). 응답을 도구에 돌려주지 않은 시도(보류/끊김)는 응답 두 칸이 `not_stored`다. 상세에 `request_host`/`request_target`(경로 + 질의, 2048바이트 이하, 보호 값이 있으면 빠짐)도 붙는다.
  - 기록이 없는 시도(이전 회차, 프로그램 요청, 보내지 않은 시도, 쓰지 못한 기록)와 다른 시도 ID/모르는 버전/칸이 서로 안 맞는 기록은 네 칸 모두 `{"state":"not_stored"}`다. 화면은 모르는 `state`를 지어내지 않는다.

**못 읽는 경우의 이유 코드** (JSON `{"reason": ...}`)

| 상태 | `reason` | 뜻 |
|---|---|---|
| 404 | `not_found` | 이 회차 저널에 그 호출·시도가 없다 |
| 404 | `not_journaled` | 이 회차에 E② 저널이 아직 없다(실행 전이거나 전송 통제를 거치지 않은 회차) |
| 409 | `journal_invalid` | 저널이 있지만 실행 감사 키로 검증하지 못했다(내용을 보이지 않는다) |
| 403 | (브리지·실행 쪽 권한 응답) | 권한 없음: 다른 운영자·결속되지 않은 작업 |

탐색 단계 줄(탐색 경계를 지난 요청)은 E② 저널에 없다. 화면은 그 줄을 '탐색 단계 · 탐색 경계 통과 · 요청 원문 기록 없음'으로 보인다(상세를 열지 않는다).

### 4.2 로그인 거절 상세 사유 (2026-11-27, `login_refusal`)

모델 직접 로그인 회차의 진단 단계에서 로그인 시도 판정기([모델 로그인 시도 기록 계약](model-login-attempts.md) §5)가 보내기 전에 막은 로그인은 E② 사유 어휘를 늘리지 않고 `reason: "policy_denied"`로 남는다. 화면이 그 까닭을 구분하도록 e2-flow 시도 행(`calls[].attempts[]`)과 요청 상세에 선택 칸 `login_refusal`을 더한다. `reason`·`decision`과 집계는 바뀌지 않는다.

| `login_refusal` | 뜻 |
|---|---|
| `login_attempts_exhausted` | 같은 아이디 연속 로그인 실패가 회차 상한(3번)에 닿음 |
| `login_history_unavailable` | 앞 단계(탐색)의 로그인 기록 인계를 확인하지 못해 연속 실패 수를 알 수 없음 |
| `login_verification_pending` | 쓰기 승인 없이 받는 로그인 예외에서, 같은 계정의 앞선 로그인 성공 여부를 아직 확인 중 |
| `browser_account_in_use` | 같은 브라우저 문맥에 다른 등록 계정이 이미 로그인해 있음 |
| `login_password_unregistered` | 등록 계정 아이디에 등록된 비밀번호가 아닌 값으로 로그인하려 함(보내지 않음, 연속 실패에 안 셈) |
| `login_endpoint_rejections_exhausted` | 같은 계정(등록 비밀번호)·같은 아이디(등록 안 된 아이디)의 로그인이 404·405를 회차 상한(10번)만큼 받음(보내지 않음, 연속 실패에 안 셈) |

- 결속: 회차 상태 디렉터리의 `login-attempts.jsonl` 행 중 `stage: diagnosis`·`actor: model`·`method: POST`·이 회차 `run_ref`·`transport: not_sent`·`outcome: not_sent`이고 `transport_ref`가 그 시도의 `call_ref/attempt_id`와 **정확히 같은** 행이 하나일 때만 붙인다. 경로·시각으로 잇지 않는다. 같은 참조의 행이 둘 이상이면 붙이지 않는다.
- E② 쪽도 다시 본다: 그 시도의 결과 행이 모델 호출(`program` 없음)의 `POST`이고 `decision: denied`·`reason: policy_denied`·`forward_attempted: false`일 때만이다. 서버는 검증된 E② 사건의 호출 종류까지 확인하고, 웹 파서는 응답에 있는 메서드·결정·사유·송신 여부를 다시 확인한다.
- 기록 파일이 없거나 못 읽거나 맞는 행이 없으면 칸이 없다(사유를 만들지 않음). 화면은 기존 `policy_denied` 표시를 쓴다. 이전 회차·이전 서버 응답도 칸이 없다.
- 판정기 밖의 거부(범위·메서드·예산 등 다른 경계가 막아 판정기가 not_sent로 남긴 행)는 여기 없다. 아이디·경로·비밀번호·세션 값은 싣지 않는다(고정 코드만).
- 탐색 단계 로그인은 E②를 지나지 않아 e2-flow에 없다. 탐색 경계는 자기 기록에 고정 사유(`login_attempts_exhausted` 등)를 직접 남긴다(탐색 경계 계약).
- 웹: `E2_LOGIN_REFUSALS`·`e2LoginRefusal()`, `E2Attempt.login_refusal`, `E2RequestDetail.login_refusal`. 목록 밖 값은 버린다. 문구는 화면이 정한다.

## 5. 커버리지 — 1단계는 기존 워크플로 snapshot

`GET /api/product/workflows/{job}`의 snapshot `endpoints`(방문 `visited`·선택 `selected`·상태 `status`·관찰 오류 `observation_error`·발견 출처)와 `counts`로 그린다. 새 집계 API는 snapshot으로 그릴 수 없는 칸이 생기면 그때 이 문서에 더한다.

## 6. 전송 통제 정책 저장 — 화면에서 실행 정책을 직접 고치지 않는다

결정: 통제 정책 화면은 **읽기 전용**이다. "범위 바꾸기"는 대상 등록 화면으로 보낸다.

- 실행 정책은 회차마다 서버가 **대상 승인 판**(DNS 소유 증명·본인 진술로 승인한 origin·경로·메서드·쓰기 동의·요청 수·유효 시간)과 **설치 상한**에서 만들고 지문으로 결속한다. 화면이 실행 정책을 따로 고쳐 저장하면 대상 승인을 거치지 않은 범위가 생긴다(CLAUDE.md 기조: 권한 결속이 기반, 규칙 1: 승인한 대상만).
- 바꿀 수 있는 것과 길:

| 바꾸려는 것 | 길 |
|---|---|
| 경로·메서드·쓰기 동의·요청 수·유효 시간 | 대상을 새로 등록하고 소유 확인·승인을 다시 받는다(`POST /api/product/targets` → `…/approve`) |
| 제외 경로 | 점검마다 입력(`excluded_paths`) |
| 시험 계정 | 1절 계정 API(로그인 방식 입력은 9칸-2a에서 숨김) |
| 설치 상한(실행 상한 `runtime_limits`, 허용 포트, 사설망 대역, 되돌릴 수 있는 쓰기 허용, 탐색 설정) | 설치 입력에서만(새 설치. `update.sh`는 기존 설치를 재사용해 반영하지 않음). 화면 저장 없음 |

`control-policy.ts`의 편집·저장 칸은 두지 않는다. 대상 등록 패널(`TargetApprovalPanel`)이 그 역할이다.

## 7. 진입 버튼 자리

- 결과 읽기 화면 4개(접근통제 지도·커버리지·발견 상세·전송 통제 흐름)는 지금 자산 탐색 헤더의 **'진단 결과' 묶음 버튼**을 최종 자리로 한다(헤더 과밀 해소, #507 이후 그대로).
- 전송 통제 정책(승인 범위)은 결과가 아니라 범위라 묶음에 넣지 않는다. 두 곳에서 연다. (1) 점검 화면 오른쪽 '안전 장치' 칸 제목 옆 "정책 전체 보기", (2) 전송 통제 흐름 화면 헤더의 "전송 통제 정책"(지금 자리).
- 계정 분류(`#classify`)·정책 선언(`#declaration`)은 점검 전 입력이라 묶음에 넣지 않는다. 두 곳에서 연다(#874, 2026-11-23). (1) 새 점검 화면의 '계정 · 정책 선언' 상자(승인된 대상일 때만)의 [계정 분류]·[정책 선언] 버튼. 그 대상을 미리 고른 채 연다(store `focusTargetOn`). (2) 두 화면의 [새 점검으로]로 돌아온다. 말로만 가리키는 안내(안전 장치 칸 "정책 선언 화면에서 확인"·계정 조회 실패)에 같은 버튼을 붙이는 것은 후속이다(#874 리뷰 비차단 제안). 계정 메뉴·레일에는 넣지 않는다(대상을 미리 여러 개 설정하는 흐름이 생기면 다시 본다). 11/23 VAmPI 실측에서 주소를 직접 쳐야 했던 문제(#875 발견 8)를 이것으로 닫는다.
- 실데이터가 없는 화면(예시)은 지금처럼 예시 배너를 유지한다.

## 순서

1. 화면(이경준): 1절 계정 분류와 2절 접근통제 지도는 지금 연결한다. 4절 enum·문구와 3절 `approval_mode` 키는 서버 API 전에 바꿔 둘 수 있다.
2. 서버(최민준): 3절 `control-policy`, 4절 `e2-flow` 읽기 API를 낸다. 응답이 이 문서와 다르면 이 문서를 먼저 고친다. 구현(2026-11-13): 제품 task 경로(`urlPreparationRuntime.ServeHTTP`)가 작업 결속을 확인한 뒤 그 작업의 실행 결속 디렉터리(`runs/<job>`)에서 직접 읽는다. 정책은 승인(`authority.json`) 해시와 같고 실행에 쓴 검증기를 통과해야 하고, 흐름은 감사 키 pin을 대조한 뒤 기록 전체를 검증해야 사건을 보인다(`e2proxy.VerifyJournalEvents`). `path_pattern`은 E② 시도 관찰 훅이 제품 실행(평가 문맥 없음)에서 남긴 표시용 경로(2026-11-30부터 원문)를 시도 ID로 붙인다.
3. 수용시험 U01(쓰기 승인 때 어떤 쓰기가 나갈지 미리 보이는지): C21(#525) 뒤 범위 확인 화면이 쓰기 메서드를 보이므로 화면 담당이 돌릴 수 있다.


## 8. 새 세션의 진행·보존 진단 재발견

`GET /api/diagnoses/v2/runs`는 기존 URL v2 Bearer 인증으로 보호 준비 Job 저널에서 자기 회차만 조회한다. 멱등 키 없이 현재 task를 다시 찾을 수 있다. 개수·바이트·snapshot cursor·상태/승인 표시와 이경준·윤재상 UI 인계는 [제품 진단 목록 계약](product-run-list.md)을 따른다. 기존 일반 `/api/tasks`나 브라우저 저장소를 원천으로 대체하지 않는다. 목록은 실행·재개 권위가 아니다.


## 9. 회차 상태의 남은 시간 · 확정 단계 · 시작 거절 (화면, 2026-11-30)

서버 칸은 #991([작업대 서버 응답 추가](workbench-backend-additions-2026-11-27.md))이고, 여기는 화면이 어떻게 보이는지다. 세 칸 모두 선택 칸이라 없으면 추정하지 않는다.

- **읽기**: 화면 스토어는 회차 상태를 `readURLStatusDetail`로 읽어 회차 · `confirmation` · `server_time`을 한 응답에서 같이 받는다(`readURLStatus`는 회차만 돌려주는 같은 요청). 받은 순간 `server_time − 브라우저 지금`을 시계 차로 두고, 초안 · 명령 응답처럼 이 칸들이 없는 응답을 받으면 같은 회차의 앞 값을 그대로 둔다. 회차가 바뀌면 비운다.
- **남은 시간**: 실행 중(`running` · `stopping`)이고 `time_limit`과 시계 차가 있을 때만, 오른쪽 '점검 정보'에 '7분 · 모델 호출 3분 남음'(모델 호출 마감 뒤는 '모델 호출 마감됨')으로 10초마다 다시 센다. 서버 지금 = 브라우저 지금 + 시계 차, 지난 값은 0이다. 진행 요약(점검 진행 화면)은 상한이 없는 회차에 줄을 두지 않고, 요약 패널(대시보드 · 목록 상세)은 '연결 전'과 이유(시작 전 · 상한 없는 회차 · 서버 시각 대기 · 결과 불명)를 보인다. 일시정지해도 상한은 흐른다는 설명은 마우스를 올리면 보인다. seam `runTimeLeft` · `runTimeLeftText` · `runTimeLeftMissingWhy`(`live/runTiming.ts`).
- **확정 단계**: `confirmation`이 있을 때만 '점검 정보'에 '확정 단계' 줄. 문구는 판정 목록과 같은 `CONFIRMATION_TEXT`에 사유(`verdictReasonText`)를 붙인다. `absent`는 실행 중 '확정 단계 아직 기록 전', 끝나면 '확정 단계 결과 없음'이고 '꺼짐'으로 보이지 않는다. `unreadable`은 '확정 단계 결과 파일을 읽지 못함'. 확정 단계 '마침'은 취약점 확정이 아니라고 마우스 설명에 적는다. seam `runConfirmationView`(`live/runConfirmation.ts`).
- **시작 거절**: 409 `busy`의 `busy_reason`이 목록 안이면 오류 안내를 사유별 문구(`urlBusyReasonLabels`)로 보인다. 칸이 없거나 목록 밖이면 기존 409 안내 그대로다. 문구는 무엇이 막는지와 다음에 할 일만 말하고, 시작을 허용하거나 잠금을 푼다고 하지 않는다.

## 진단 후보 예상 심각도

내부 remediation 응답의 선택 필드 `severity_source=worker_estimate`, `severity_rationale`는 저장 후보의 예상 등급 근거다. 등급은 기존 `severity`를 사용하며 판정과 분리한다. 후보 예상 등급을 확정 집계에 넣지 않는다. 공유 응답에서는 새 평가 필드를 내보내지 않는다. 상세 수용·호환·지문 규칙은 [진단 후보 예상 심각도 계약](diagnostic-candidate-severity.md)을 따른다.

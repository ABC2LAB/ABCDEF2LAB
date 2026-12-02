# Workbench ↔ 진단 API 연결

> 아래는 [#353](https://github.com/ABC2LAB/ABCDEF2LAB/pull/353)의 구현 제안이다. UI 삭제·미이관 기능과 12/18 화면 결정은 담당자 동의 전이며, [단일화 검토안](workbench-consolidation-review.md)에 범위와 채택 조건을 기록했다. 최신 dev에 채택됐거나 기존 화면과 기능이 동등하다는 뜻이 아니다.

제품 UI는 `web/src/workbench/` 하나이며 `/`와 `/workbench`가 같은 컴포넌트를 표시한다. 기존 레일·여섯 화면·서랍·반응형·스타일을 유지한다. 중복 ABC2LabUI·목업 HTML·가짜 데이터·재생 엔진은 제거했다. 제품 배치와 구성도는 [Docker 설치 문서](../../deploy/product/README.md), 실제 검증 범위는 [수용 기록](../workbench-product-acceptance.md)을 따른다.

## 제품 진입점

로그인 → URL 입력 → 설치된 로컬 프로필 또는 **외부 LLM 사용하기** → 모델명·API 키 등록 → 서버 범위 확인 → 명시적 시작 순서다. `diagnosis-api.v2`만 사용하고 404/501·조회 실패·결과 불명 상태에서 일반 `POST /api/tasks`나 v1으로 전환하지 않는다. 기존 공식 CLI prepare/check/run/report는 유지한다. 요청별 허용·거절 UI가 없는 현재 Workbench는 `confirm_every_request`의 새 시작을 차단하며, 서버·CLI의 승인 계약은 유지한다.

API handler는 모델 선택이나 임의 셸 생성으로 실행 권위를 만들지 않는다. 인증된 URL v2가 설치된 private preparation service를 호출하고, 보호된 실행 자료·Planner/Worker·E②를 재사용한다. 시작 전 키 등록·초안 생성·범위 확인은 모델 completion·대상 HTTP를 호출하지 않는다.

## 회차별 대상 승인 후속 제안

대상 승인 v2는 #353과 분리한 [권한 모델 제안](product-target-approval-proposal.md)이다. 초안·범위 조회는 무접촉이지만 **소유 승인 때 TLS 정상 경로 1회(실패한 후보 IP 포함 최대 8회), 시작 직전 선택 IP에 TLS 1회**를 수행한다. DNS/TXT 재조회와 이 사전 TLS는 HTTP 진단·모델 호출과 구분한다. TLS 시도·결과는 별도 보호 저널에 저장하며, 감사 실패·만료·검사기 누락은 시작을 거부한다. 실제 접촉 없는 흐름으로 설명하지 않는다.

## 화면별 연결

아래 `v2`는 `/api/diagnoses/v2`다.

| 화면 | 실제 API·데이터 | 미지원·실패 표시 |
|---|---|---|
| 로그인·계정 | `/api/auth/status`, `/api/auth/login`, `/api/auth/refresh`, `/api/auth/logout` | 초기 설정·연결 실패·401을 구분 |
| 대시보드 | `GET v2/catalog`, 현재 진단의 receipt/status | 전체 서버 이력·없는 값을 만들지 않음 |
| 새 점검 | `POST v2/drafts`, `/api/product/targets` 등록·DNS 소유 확인·승인, `/api/product/model-credentials` 등록·상태 조회, `/api/product/external-transfer-consent` 설치 단위 외부 전송 동의 조회·한 번 동의 | 대상 미승인·모델 정책 부재는 차단. 키는 서버 존재 여부만 재사용 |
| 대상 계정(C14) | `GET /api/product/targets/{id}/accounts`(목록: `label`·`registered_by`·`registered_at`·`credential_configured`(·`login_method_missing` — 9칸-1부터 서버가 내지 않음), 라벨순. 계정 분류 폐지(2026-11-26)로 분류 칸 · 표시 진술은 없음), `POST …/accounts` `{"label"}` 등록. 시험 계정 표시(`mark-test`) · 해제(`unmark`)는 없앴다(404), 그 계정만 자격 철회는 `DELETE …/accounts/{label}/credential` | 라벨은 소문자·숫자·`_`·`-` 32자(사용자명·이메일 원문 아님), 대상당 16개. 로그인 방식: `GET/PUT /api/product/targets/{id}/login`(`method` POST·`path`(승인 경로 접두 안, `?#%;` 공백 금지)·`format` form/json·`username_field`·`password_field`·세션 위치 `cookies`(이름 목록) 또는 `json_field`+`header`(+선택 `prefix`)). 자격: `PUT …/accounts/{label}/credential` `{"username","password"}`(서버 보호 파일에만 저장, 응답·목록에는 `credential_configured`만. 대상을 철회하면 저장한 자격을 지움 — 다시 표시하려면 자격을 다시 넣음. 승인 만료 대상의 자격은 철회 때 지워짐). 아직 로그인 요청은 보내지 않음(인증 준비는 다음 단계). 오류: `target_not_found`·`account_not_found` 404, `operator_required` 403, `statement_required`·`target_not_approved`·`account_exists`·`account_capacity` 409 |
| 자산 탐색 | 현재 진단의 서버 승인 scope | 별도 인벤토리·자동 크롤링 미지원 |
| 범위 확인 | `POST v2/drafts/{id}/validate`, `/start` | 대상·모델·provider·토큰·USD 확인(외부 전송 동의는 설치 단위 기록을 서버가 확인) |
| 점검 진행 | `GET v2/drafts/{id}/status`, receipt GET, `/stop`, task request-approvals 조회 | 허용·거절 조작 UI 미지원. 결과 불명은 조회만 허용, 실행 재전송 금지 |
| 보고서 | `/api/tasks/{id}/diagnosis-run`, `/api/report/diagnostic/remediation`, diagnostic download | 저장·마감·판정·다운로드 실패를 구분 |

초안·시작에는 idempotency key와 expected revision을 바인딩한다. 브라우저 영수증은 인증 주체에 결속되며 재진입은 서버 GET으로 확인한다. 응답 유실 뒤 재시작·모델 호출을 자동으로 다시 보내지 않는다. 보고서 bridge는 해당 주체의 실제 task만 허용한다.

## 모델 키와 인증

API 키는 비제어 password 입력에서 별도 인증 설정 API로 보낸 뒤 비운다. React store·URL·진단 초안·시작 본문·local/session storage·보고서에는 넣지 않는다. 서버의 별도 writer는 설치된 `llm_profiles.api_key`만 갱신하며 키 읽기·모델·endpoint·예산 변경 권한이 없다. 저장 자체는 자격 유효성이나 모델 호출 성공을 의미하지 않는다.

현재 OpenRouter 어댑터는 설치된 Qwen 모델과 보호 manifest에 한정된다. 외부 전송·실제 비용 상한과 단회 승인은 기존 계약을 유지한다. 키 입력으로 범위를 확대하지 않는다. 세션은 Bearer 인증을 사용하며 오래된 요청의 401이 새 로그인 세션을 지우지 않도록 한다. 공개 개발 자격증명을 사용한 자동 로그인은 제거했다.

관리 API 토큰(접근 토큰)은 그 탭의 메모리에만 둔다(#29). localStorage · sessionStorage · URL에 쓰지 않는다. 예전 화면이 localStorage `abc2lab.devToken`에 남긴 토큰은 읽지 않고 처음 열 때 지운다. 보던 점검 선택(sessionStorage의 조회 핸들)은 토큰이 아니라 그대로 둔다.

새로고침 · 새 탭은 갱신 쿠키로 로그인을 잇는다(2026-12-02, #29 C안. 11-30 B안은 새로고침마다 다시 로그인해야 해서 바꿈).

- 로그인 · 초기 설정 · 비밀번호 변경 응답이 `abc2lab_refresh` 쿠키를 심는다: `HttpOnly` · `SameSite=Strict` · `Path=/api/auth/refresh` · 요청이 HTTPS(직접 TLS 또는 `X-Forwarded-Proto: https`)면 `Secure`. 수명은 접근 토큰과 같은 7일이고 연장하지 않는다.
- 화면이 열릴 때 메모리에 토큰이 없으면 `POST /api/auth/refresh`를 한 번 부르고, 받은 접근 토큰을 메모리에 둔다. 401 · 403 · 404 · 연결 실패는 모두 로그인 화면이다.
- 관리 API는 지금처럼 `Authorization: Bearer`만 받는다. 쿠키로 인증하는 API 경로가 없으므로 CSRF 구조는 그대로다. 쿠키 이름은 원본 ARTEX `extractToken`이 읽는 `artex_token`과 다르다.
- 갱신 토큰은 접근 토큰과 다른 키(접근 서명 키에서 한 번 더 유도)로 서명한다. 갱신 토큰을 Bearer로 넣어도 어떤 API 검증기도 받지 않는다. 접근 서명 키가 비밀번호 해시에 묶여 있어 비밀번호를 바꾸면 갱신 쿠키도 무효다.
- 갱신 · 로그아웃은 `Sec-Fetch-Site`가 있으면 `same-origin`만 받는다(SameSite는 포트를 가리지 않아 같은 호스트 다른 포트 페이지를 막으려고).
- `POST /api/auth/logout`은 쿠키를 지운다(204). 서버에 세션 목록이 없어 이미 나간 접근 토큰은 철회하지 않는다. 다른 탭의 메모리 토큰은 그 탭을 새로 읽을 때까지 남는다. 모두 끊으려면 비밀번호를 바꾼다.
- 스크립트 주입(XSS)이 생기면 그 페이지에서 갱신을 불러 접근 토큰을 얻는 건 여전히 된다. 오래 사는 갱신 토큰 자체는 읽어 갈 수 없다.

## 후보·판정 경계

일반 HTTP 관찰은 `manual_review_required` 후보로 표시한다. task·intent·call_ref·근거 digest와 실제 전송 결과가 판단 근거다. 실행 마감·허용 결정·HTTP 응답·지식 fact의 상태는 E③ 취약점 확정이 아니다. 보고서의 고유 entry를 한 번씩 집계하며 일반 findings 수를 더하지 않는다.

판정·증거 정본은 [verdict-record](verdict-record.md)·[E③ oracle](e3-oracle.md), 지도 제안은 [KG 정책](kg-policy.md)이다. KG·세부 커버리지·E② 투영 등의 공용 타입·fail-closed 변환은 `web/src/lib/diagnosis/`에 보존했으나, 해당 기능을 Workbench의 실제 데이터 화면으로 구현한 것으로 간주하지 않는다. 서버가 제공하지 않는 기능은 미지원으로 표시한다.

## 코드 근거

- UI·상태: `web/src/workbench/Workbench.tsx`, `live/urlDiagnosis.tsx`, `views/live/Url*.tsx`.
- 공용 v2·영수증·판정·다운로드: `web/src/lib/diagnosis/`.
- 인증·키 설정·bridge: `server/product_http.go`, `diagnosis_url_management.go`, `diagnosis_management_bridge.go`.
- private preparation·실제 엔진: `cmd/first-controlled-diagnosis/`, `diagnosisprep/`, 기존 Planner/Worker·E②.

범용 ARTEX의 task/exploration/findings/intercept API가 존재하는 사실과 제품 URL 진단 경로의 수용은 다르다. ARTEX 도구 승인과 E② 실제 전송 집행도 구분한다. 일반 HTTP 후보를 지원되지 않는 구조화 E③ 판정으로 승격하지 않는다.


제품 설치 v2는 대상 보안 환경·모델 정책을 준비하고 대상 URL을 고정하지 않는다. Workbench의 대상 등록은 pending이며, 인증된 운영자의 DNS TXT 소유 증명과 명시적 비변경 경로/메서드·요청 상한을 보호 preparation에서 검증한 뒤 승인한다. 시작 직전 DNS 주소 집합·TLS 공개키·철회·만료를 다시 확인하며, 회차의 target/scope 참조와 파생 E② 규칙에 결속한다. URL/체크박스만으로 송신 권한을 만들지 않는다. 저장 보고서는 당시 target 참조를 사용한다. 자세한 절차와 초기 제한은 [설치 문서](../../deploy/product/README.md#새-대상-등록승인)를 따른다.

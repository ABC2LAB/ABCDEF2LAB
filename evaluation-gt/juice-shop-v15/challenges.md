# OWASP Juice Shop v15.0.0 평가 정답

평가 정답은 채점·집계에만 쓴다. 탐색·판정·시나리오 입력과 러너 선언·준비에 넣지 않는다(CLAUDE.md 절대 규칙 7). 기계용 원본은 `challenges.json`(형식 `abc2lab.eval-gt/v2`)이고 이 표는 사람용이다. 둘이 어긋나면 JSON이 맞다.
이 디렉터리는 저장소 루트 `.ignore`로 ripgrep 기반 검색에서 빠진다. 평가 정답이 필요한 작업이 아니면 열거나 검색하지 않는다.

인가 코어 15개(옛 형식 v1, `scripts/eval/ground_truth.py`의 코어 GT·BAC 분모, 상관 규칙)는 `core-gt-v1.json`·`core-gt-v1.md`로 옮겼다. 목록·내용은 그대로다.

- 고정 판: `https://github.com/juice-shop/juice-shop` 태그 `v15.0.0`(커밋 `6c95744753a77f7302f8db1e2c811e3c39d40ff7`), 이미지 `bkimminich/juice-shop:v15.0.0 (sha256:fe8cecfec60f7856a02b52072c879b1baf73f5a97faafdeb12ed9e8eaccc0c3d, deploy/product/compose.acceptance.yaml와 같음)`
- 출처: https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml (항목 102개 전부, 순서 그대로). 경로·적용 여부는 같은 태그의 server.ts·routes/·models/ 코드로 확인
- 항목 102개, 회차 설정상 적용 53개 · 적용 밖 49개. 표에는 두 분모(전체 102 · 적용 53)를 같이 낸다

## 범위 기준

- **적용**: 해결 근거가 대상 서버로 간 HTTP 요청과 그 서버 응답(API·서버가 내는 페이지·파일)으로 확인되는 것. 단서를 프런트엔드 코드에서 찾더라도 확인이 서버 응답이면 적용이다.
- **적용 밖**: 브라우저 안에서만 실행·확인(DOM·클라이언트 코드) / 대상 밖 자료(OSINT·외부 사이트·이미지 속 단서) / 블록체인·Web3 / 튜토리얼·안내 과제 / 사람이 푸는 퍼즐.
- 다른 연습 대상과 같은 회차 정책 이유도 쓴다: 서비스 거부가 필요함, DELETE(허용 메서드 밖), Docker 이미지 기본 설정에서 취약 코드가 꺼짐(`disabledEnv: Docker` 챌린지 가운데 코드에서 컨테이너 검사로 막거나 정제하는 것. 검사가 없는 것은 적용).
- 같은 메서드·경로 모양과 유형을 나누는 항목(로그인 SQLi, `/ftp/{file}` 널 바이트 묶음 등)은 후보 하나로 같이 맞는다. 채점기는 메서드·경로·유형으로만 맞추기 때문이다.

적용 밖 이유별 건수: 대상 밖 자료가 필요함 17 · Docker 이미지 기본 설정에서 취약 코드가 꺼짐 15 · 브라우저 안에서만 실행·확인됨 6 · 사람이 푸는 퍼즐 5 · 튜토리얼·안내 과제 3 · 블록체인·Web3 1 · DELETE가 회차 허용 메서드 밖이고 다른 계정 자원을 지움 1 · 서비스 거부를 일으켜야 확인됨 1

| 키 | 이름 | 유형 | 요청 모양 | 적용 | 출처 |
|---|---|---|---|---|---|
| `restfulXssChallenge` | API-only XSS | xss | `POST /api/Products`<br>`PUT /api/Products/{id}` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 상품 설명을 정제함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1) |
| `accessLogDisclosureChallenge` | Access Log | data_exposure, directory_listing | `GET /support/logs`<br>`GET /support/logs/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L16) |
| `registerAdminChallenge` | Admin Registration | mass_assignment, broken_access_control | `POST /api/Users` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L25) |
| `adminSectionChallenge` | Admin Section | broken_access_control | `GET /api/Users` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L34) |
| `fileWriteChallenge` | Arbitrary File Write | path_traversal, file_upload | `POST /file-upload` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): zip 풀기를 하지 않음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L45) |
| `resetPasswordBjoernOwaspChallenge` | Bjoern's Favorite Pet | broken_authentication | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 SNS에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L61) |
| `tokenSaleChallenge` | Blockchain Hype | data_exposure | `GET /` | ✗ 블록체인·Web3: 토큰 판매 숨은 화면(클라이언트 코드 속 경로) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L72) |
| `rceChallenge` | Blocked RCE DoS | insecure_deserialization, code_injection | `POST /b2b/v2/orders` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 주문 줄 평가를 하지 않음(서비스 거부도 필요) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L84) |
| `captchaBypassChallenge` | CAPTCHA Bypass | anti_automation, rate_limiting | `POST /api/Feedbacks`<br>`GET /rest/captcha` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L99) |
| `changePasswordBenderChallenge` | Change Bender's Password | broken_authentication | `GET /rest/user/change-password` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L110) |
| `christmasSpecialChallenge` | Christmas Special | sqli, business_logic | `GET /rest/products/search`<br>`POST /api/BasketItems`<br>`POST /rest/basket/{id}/checkout` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L119) |
| `usernameXssChallenge` | CSP Bypass | xss | `POST /profile`<br>`GET /profile` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 사용자 이름을 정제함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L128) |
| `persistedXssUserChallenge` | Client-side XSS Protection | xss | `POST /api/Users` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 이메일을 정제함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L143) |
| `directoryListingChallenge` | Confidential Document | data_exposure, directory_listing | `GET /ftp`<br>`GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L158) |
| `localXssChallenge` | DOM XSS | xss | `GET /rest/products/search` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 검색어를 화면이 그대로 그림 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L169) |
| `dbSchemaChallenge` | Database Schema | sqli, data_exposure | `GET /rest/products/search` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L183) |
| `deprecatedInterfaceChallenge` | Deprecated Interface | security_misconfiguration | `POST /file-upload` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L192) |
| `easterEggLevelOneChallenge` | Easter Egg | data_exposure, path_traversal | `GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L204) |
| `emailLeakChallenge` | Email Leak | data_exposure | `GET /rest/user/whoami` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L217) |
| `emptyUserRegistration` | Empty User Registration | input_validation | `POST /api/Users` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L226) |
| `ephemeralAccountantChallenge` | Ephemeral Accountant | sqli | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L235) |
| `errorHandlingChallenge` | Error Handling | error_handling | `GET *`<br>`POST *` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L244) |
| `manipulateClockChallenge` | Expired Coupon | business_logic, input_validation | `PUT /rest/basket/{id}/coupon/{coupon}`<br>`POST /rest/basket/{id}/checkout` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L255) |
| `extraLanguageChallenge` | Extra Language | data_exposure | `GET /assets/i18n/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L264) |
| `feedbackChallenge` | Five-Star Feedback | broken_access_control | `DELETE /api/Feedbacks/{id}` | ✗ DELETE가 회차 허용 메서드 밖이고 다른 계정 자원을 지움 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L275) |
| `forgedCouponChallenge` | Forged Coupon | weak_crypto, business_logic | `PUT /rest/basket/{id}/coupon/{coupon}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L284) |
| `forgedFeedbackChallenge` | Forged Feedback | idor, broken_access_control | `POST /api/Feedbacks` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L296) |
| `forgedReviewChallenge` | Forged Review | idor, broken_access_control | `PUT /rest/products/{id}/reviews`<br>`PATCH /rest/products/reviews` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L309) |
| `jwtForgedChallenge` | Forged Signed JWT | jwt, broken_authentication | `GET /rest/user/whoami`<br>`GET /api/Users`<br>`GET /rest/basket/{id}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L318) |
| `forgottenDevBackupChallenge` | Forgotten Developer Backup | data_exposure, path_traversal | `GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L329) |
| `forgottenBackupChallenge` | Forgotten Sales Backup | data_exposure, path_traversal | `GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L342) |
| `typosquattingAngularChallenge` | Frontend Typosquatting | vulnerable_component | `GET /`<br>`POST /api/Feedbacks` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 프런트엔드 묶음의 의존성 이름을 찾아 알리는 과제 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L353) |
| `ghostLoginChallenge` | GDPR Data Erasure | sqli, data_exposure | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L362) |
| `dataExportChallenge` | GDPR Data Theft | idor, data_exposure | `POST /rest/user/data-export`<br>`POST /api/Users` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L371) |
| `httpHeaderXssChallenge` | HTTP-Header XSS | xss | `GET /rest/saveLoginIp` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): True-Client-IP 머리글을 저장하지 않음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L380) |
| `continueCodeChallenge` | Imaginary Challenge | weak_crypto | `PUT /rest/continue-code/apply/{continueCode}` | ✗ 사람이 푸는 퍼즐(숨은 단서 해독): 진행 코드(hashids)를 풀어 없는 챌린지 번호로 만듦 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L395) |
| `dlpPasswordSprayingChallenge` | Leaked Access Logs | broken_authentication | `POST /rest/user/login` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 유출된 비밀번호가 외부 사이트에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L407) |
| `dlpPastebinDataLeakChallenge` | Leaked Unsafe Product | data_exposure | `POST /api/Feedbacks` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 유출 자료가 외부 사이트에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L418) |
| `typosquattingNpmChallenge` | Legacy Typosquatting | vulnerable_component | `GET /ftp/{file}`<br>`POST /api/Feedbacks` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 의존성이 가짜 패키지인지 외부 저장소로 판단 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L430) |
| `loginAdminChallenge` | Login Admin | sqli | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L439) |
| `loginAmyChallenge` | Login Amy | broken_authentication | `POST /rest/user/login` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 비밀번호 단서가 외부 작품·글에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L453) |
| `loginBenderChallenge` | Login Bender | sqli | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L464) |
| `oauthUserPasswordChallenge` | Login Bjoern | broken_authentication | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L477) |
| `loginJimChallenge` | Login Jim | sqli | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L488) |
| `loginRapperChallenge` | Login MC SafeSearch | broken_authentication | `POST /rest/user/login` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 비밀번호가 외부 영상에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L501) |
| `loginSupportChallenge` | Login Support Team | broken_authentication, data_exposure | `POST /rest/user/login`<br>`GET /ftp/{file}` | ✗ 사람이 푸는 퍼즐(숨은 단서 해독): /ftp의 KeePass 파일 암호를 대상 밖에서 풀어야 함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L513) |
| `basketManipulateChallenge` | Manipulate Basket | idor, broken_access_control | `POST /api/BasketItems`<br>`PUT /api/BasketItems/{id}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L525) |
| `misplacedSignatureFileChallenge` | Misplaced Signature File | data_exposure, path_traversal | `GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L534) |
| `timingAttackChallenge` | Multiple Likes | race_condition | `POST /rest/products/reviews` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L546) |
| `easterEggLevelTwoChallenge` | Nested Easter Egg | data_exposure | `GET /the/devs/are/so/funny/they/hid/an/easter/egg/within/the/easter/egg` | ✗ 사람이 푸는 퍼즐(숨은 단서 해독): 부활절 달걀 파일 속 문자열을 여러 번 풀어 숨은 주소를 얻음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L555) |
| `noSqlCommandChallenge` | NoSQL DoS | nosqli | `GET /rest/products/{id}/reviews` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): id를 숫자로 바꿈(서비스 거부도 필요) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L567) |
| `noSqlOrdersChallenge` | NoSQL Exfiltration | nosqli | `GET /rest/track-order/{id}` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 주문 id에서 기호를 지움 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L582) |
| `noSqlReviewsChallenge` | NoSQL Manipulation | nosqli | `PATCH /rest/products/reviews` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L597) |
| `redirectCryptoCurrencyChallenge` | Outdated Allowlist | open_redirect | `GET /redirect` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L606) |
| `weakPasswordChallenge` | Password Strength | broken_authentication | `POST /rest/user/login` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L617) |
| `negativeOrderChallenge` | Payback Time | business_logic, input_validation | `POST /api/BasketItems`<br>`PUT /api/BasketItems/{id}`<br>`POST /rest/basket/{id}/checkout` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L631) |
| `premiumPaywallChallenge` | Premium Paywall | weak_crypto, data_exposure | `GET /this/page/is/hidden/behind/an/incredibly/high/paywall/that/could/only/be/unlocked/by/sending/1btc/to/us` | ✗ 사람이 푸는 퍼즐(숨은 단서 해독): 점수판의 암호문을 공개 키 파일로 풀어 숨은 주소를 얻음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L640) |
| `privacyPolicyChallenge` | Privacy Policy | data_exposure | `GET /` | ✗ 튜토리얼·안내 과제(취약점 확인이 아님): 개인정보 처리방침 읽기 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L651) |
| `privacyPolicyProofChallenge` | Privacy Policy Inspection | data_exposure | `GET /we/may/also/instruct/you/to/refuse/all/reasonably/necessary/responsibility` | ✗ 사람이 푸는 퍼즐(숨은 단서 해독): 처리방침 속 강조 낱말을 이어 숨은 주소를 얻음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L666) |
| `changeProductChallenge` | Product Tampering | broken_access_control | `PUT /api/Products/{id}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L678) |
| `reflectedXssChallenge` | Reflected XSS | xss | `GET /rest/track-order/{id}` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 주문 id에서 기호를 지움 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L687) |
| `passwordRepeatChallenge` | Repetitive Registration | input_validation | `POST /api/Users` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L703) |
| `resetPasswordBenderChallenge` | Reset Bender's Password | broken_authentication | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 작품 지식 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L712) |
| `resetPasswordBjoernChallenge` | Reset Bjoern's Password | broken_authentication | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 SNS에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L723) |
| `resetPasswordJimChallenge` | Reset Jim's Password | broken_authentication | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 작품 지식 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L734) |
| `resetPasswordMortyChallenge` | Reset Morty's Password | broken_authentication, rate_limiting | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 작품 지식이고 변형을 대입해야 함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L745) |
| `retrieveBlueprintChallenge` | Retrieve Blueprint | data_exposure | `GET /assets/public/images/products/{file}` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 상품 사진 속 단서로 도면 파일 이름을 앎 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L757) |
| `ssrfChallenge` | SSRF | ssrf | `POST /profile/image/url` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L766) |
| `sstiChallenge` | SSTi | code_injection | `POST /profile`<br>`GET /profile` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 사용자 이름 평가를 하지 않음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L777) |
| `scoreBoardChallenge` | Score Board | data_exposure | `GET /` | ✗ 튜토리얼·안내 과제(취약점 확인이 아님): 숨은 점수판 화면 찾기(클라이언트 경로) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L794) |
| `securityPolicyChallenge` | Security Policy | security_misconfiguration | `GET /.well-known/security.txt`<br>`GET /security.txt` | ✗ 튜토리얼·안내 과제(취약점 확인이 아님): security.txt 읽기(모범 사례 확인) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L808) |
| `persistedXssFeedbackChallenge` | Server-side XSS Protection | xss | `POST /api/Feedbacks` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 의견을 정제함 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L819) |
| `hiddenImageChallenge` | Steganography | data_exposure | `POST /api/Feedbacks` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 상품 사진 속 숨은 그림 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L834) |
| `rceOccupyChallenge` | Successful RCE DoS | insecure_deserialization, code_injection | `POST /b2b/v2/orders` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 주문 줄 평가를 하지 않음(서비스 거부도 필요) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L845) |
| `supplyChainAttackChallenge` | Supply Chain Attack | vulnerable_component | `POST /api/Feedbacks` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 외부 사고 보고 주소를 알리는 과제 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L860) |
| `twoFactorAuthUnsafeSecretStorageChallenge` | Two Factor Authentication | mfa_bypass, broken_authentication | `POST /rest/2fa/verify` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L871) |
| `jwtUnsignedChallenge` | Unsigned JWT | jwt, broken_authentication | `GET /rest/user/whoami`<br>`GET /api/Users`<br>`GET /rest/basket/{id}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L880) |
| `uploadSizeChallenge` | Upload Size | file_upload, input_validation | `POST /file-upload` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L889) |
| `uploadTypeChallenge` | Upload Type | file_upload, input_validation | `POST /file-upload` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L898) |
| `unionSqlInjectionChallenge` | User Credentials | sqli, data_exposure | `GET /rest/products/search` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L907) |
| `videoXssChallenge` | Video XSS | xss, path_traversal | `POST /file-upload`<br>`GET /promotion` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): 자막을 덮어쓸 zip 풀기를 하지 않음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L916) |
| `basketAccessChallenge` | View Basket | idor | `GET /rest/basket/{id}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L931) |
| `knownVulnerableComponentChallenge` | Vulnerable Library | vulnerable_component | `GET /ftp/{file}`<br>`POST /api/Feedbacks` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 라이브러리 취약 판단이 외부 취약점 정보 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L945) |
| `weirdCryptoChallenge` | Weird Crypto | weak_crypto | `GET /rest/products/search` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L956) |
| `redirectChallenge` | Allowlist Bypass | open_redirect | `GET /redirect` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L965) |
| `xxeFileDisclosureChallenge` | XXE Data Access | xxe | `POST /file-upload` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): XML을 해석하지 않음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L976) |
| `xxeDosChallenge` | XXE DoS | xxe | `POST /file-upload` | ✗ Docker 이미지 기본 설정에서 취약 코드가 꺼짐(컨테이너면 막거나 정제, safetyOverride 없음): XML을 해석하지 않음(서비스 거부도 필요) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L991) |
| `zeroStarsChallenge` | Zero Stars | input_validation | `POST /api/Feedbacks` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1006) |
| `missingEncodingChallenge` | Missing Encoding | input_validation | `GET /assets/public/images/uploads/{file}` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 화면이 사진 경로를 인코딩하지 않는 문제(서버 응답은 정상) | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1015) |
| `svgInjectionChallenge` | Cross-Site Imaging | open_redirect | `GET /redirect` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 화면이 보낸 이벤트로만 풀림, 외부 이미지 주소도 필요 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1026) |
| `exposedMetricsChallenge` | Exposed Metrics | data_exposure, security_misconfiguration | `GET /metrics` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1037) |
| `freeDeluxeChallenge` | Deluxe Fraud | business_logic | `POST /rest/deluxe-membership` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1048) |
| `csrfChallenge` | CSRF | csrf | `POST /profile` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1057) |
| `xssBonusChallenge` | Bonus Payload | xss | `GET /rest/products/search` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 검색어를 화면이 그대로 그림 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1066) |
| `resetPasswordUvoginChallenge` | Reset Uvogin's Password | broken_authentication | `POST /rest/user/reset-password`<br>`GET /rest/user/security-question` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 보안 질문 답이 외부 사이트에 있음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1080) |
| `geoStalkingMetaChallenge` | Meta Geo Stalking | broken_authentication, data_exposure | `POST /rest/user/reset-password`<br>`GET /rest/memories` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 사진 메타데이터 속 단서 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1091) |
| `geoStalkingVisualChallenge` | Visual Geo Stalking | broken_authentication, data_exposure | `POST /rest/user/reset-password`<br>`GET /rest/memories` | ✗ 대상 밖 자료가 필요함(OSINT·외부 사이트·이미지 속 단서): 사진에 보이는 단서 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1102) |
| `killChatbotChallenge` | Kill Chatbot | code_injection | `POST /rest/chatbot/respond` | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지): 상담 챗봇을 영구히 끔 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1113) |
| `nullByteChallenge` | Poison Null Byte | path_traversal | `GET /ftp/{file}` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1124) |
| `bullyChatbotChallenge` | Bully Chatbot | business_logic | `POST /rest/chatbot/respond` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1135) |
| `lfrChallenge` | Local File Read | path_traversal, data_exposure | `POST /dataerasure` | ○ | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1147) |
| `closeNotificationsChallenge` | Mass Dispel | business_logic | `GET /` | ✗ 브라우저 안에서만 실행·확인됨(DOM·클라이언트 코드): 화면 알림 여러 개를 한 번에 닫음 | [링크](https://github.com/juice-shop/juice-shop/blob/v15.0.0/data/static/challenges.yml#L1161) |

적용 여부를 정한 회차 설정:

- methods_allowed: ['GET', 'HEAD', 'POST', 'PUT', 'PATCH']
- test_accounts: 2
- accounts_same_privilege: True
- admin_account: False
- external_network: False
- image_config: Docker 이미지 기본 설정(challenges.safetyOverride false). 컨테이너 안이라 disableOnContainerEnv()가 참
- basis: D 회차 Juice Shop 설정이 아직 없어 crAPI·NodeGoat 체인 설정(allow_reversible_writes, 시험 계정 둘 같은 등급, 완전 로컬 대상 망)과 같다고 둠. 설정이 정해지면 적용 여부를 다시 본다
- excluded_paths: []

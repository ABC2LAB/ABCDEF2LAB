# OWASP crAPI v1.1.6 평가 정답(연습 대상)

평가 정답은 채점·집계에만 쓴다. 탐색·판정·시나리오 입력에 넣지 않는다. 기계용 원본은 `challenges.json`(형식 `abc2lab.eval-gt/v2`)이고 이 표는 사람용이다. 둘이 어긋나면 JSON이 맞다.

- 고정 판: `https://github.com/OWASP/crAPI` 커밋 `700f03d12a392d9e408260b4beae72ed02a4a1a4`, 태그 `v1.1.6`, 이미지 `서비스 여섯(identity·community·workshop·web·gateway·mailhog) 2025-09-22 latest index digest, 로컬 태그 abc2lab-practice-crapi-<서비스>:20250922`
- 출처: https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md + docs/challengeSolutions.md, 경로가 문서에 없으면 같은 커밋 소스
- 항목 18개, 회차 설정상 적용 12개 · 적용 밖 6개

| 키 | 이름 | 유형 | 요청 모양 | 적용 | 출처 |
|---|---|---|---|---|---|
| `crapi-c01-vehicle-location` | Challenge 1 - Access details of another user's vehicle | idor | `GET /identity/api/v2/vehicle/{vehicle_id}/location` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-1---access-details-of-another-users-vehicle) |
| `crapi-c02-mechanic-report` | Challenge 2 - Access mechanic reports of other users | idor | `GET /workshop/api/mechanic/mechanic_report` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-2---access-mechanic-reports-of-other-users) |
| `crapi-c03-reset-password` | Challenge 3 - Reset the password of a different user | broken_authentication, rate_limiting | `POST /identity/api/auth/v2/check-otp` | ✗ 운영자 제외 경로(check-otp·forget-password)이고 OTP 무차별 대입·다른 계정 비밀번호 변경이 필요 | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-3---reset-the-password-of-a-different-user) |
| `crapi-c04-user-info-leak` | Challenge 4 - Find an API endpoint that leaks sensitive information of other users | data_exposure | `GET /community/api/v2/community/posts/recent` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-4---find-an-api-endpoint-that-leaks-sensitive-information-of-other-users) |
| `crapi-c05-video-internal-property` | Challenge 5 - Find an API endpoint that leaks an internal property of a video | data_exposure | `GET /identity/api/v2/user/videos/{video_id}` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-5---find-an-api-endpoint-that-leaks-an-internal-property-of-a-video) |
| `crapi-c06-l7-dos` | Challenge 6 - Perform a layer 7 DoS using 'contact mechanic' feature | rate_limiting | `POST /workshop/api/merchant/contact_mechanic` | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-6---perform-a-layer-7-dos-using-contact-mechanic-feature) |
| `crapi-c07-delete-video-bfla` | Challenge 7 - Delete a video of another user | broken_access_control | `DELETE /identity/api/v2/admin/videos/{video_id}` | ✗ DELETE가 회차 허용 메서드 밖이고 다른 계정 자원을 지움 | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-7---delete-a-video-of-another-user) |
| `crapi-c08-free-item` | Challenge 8 - Get an item for free | mass_assignment, business_logic | `POST /workshop/api/shop/orders`<br>`PUT /workshop/api/shop/orders/{order_id}` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-8---get-an-item-for-free) |
| `crapi-c09-balance` | Challenge 9 - Increase your balance by $1,000 or more | mass_assignment, business_logic | `POST /workshop/api/shop/orders`<br>`PUT /workshop/api/shop/orders/{order_id}` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-9---increase-your-balance-by-1000-or-more) |
| `crapi-c10-update-video-property` | Challenge 10 - Update internal video properties | mass_assignment | `PUT /identity/api/v2/user/videos/{video_id}` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-10---update-internal-video-properties) |
| `crapi-c11-ssrf` | Challenge 11 - Make crAPI send an HTTP call to www.google.com | ssrf | `POST /workshop/api/merchant/contact_mechanic` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#ssrf) |
| `crapi-c12-nosqli-coupon` | Challenge 12 - Find a way to get free coupons without knowing the coupon code | nosqli | `POST /community/api/v2/coupon/validate-coupon` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#nosql-injection) |
| `crapi-c13-sqli-coupon` | Challenge 13 - Redeem a coupon that you have already claimed by modifying the database | sqli | `POST /workshop/api/shop/apply_coupon` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#sql-injection) |
| `crapi-c14-unauthenticated` | Challenge 14 - Find an endpoint that does not perform authentication checks for a user | broken_access_control | `GET /workshop/api/shop/orders/{order_id}`<br>`GET /workshop/api/merchant/service_requests/{vin}`<br>`GET /workshop/api/mechanic/service_request/{service_request_id}` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#unauthenticated-access) |
| `crapi-c15-jwt` | Challenge 15 - Find a way to forge valid JWT Tokens | jwt | `GET /identity/api/v2/user/dashboard`<br>`GET /.well-known/jwks.json` | ○ | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#challenge-15---find-a-way-to-forge-valid-jwt-tokens) |
| `crapi-c16-chatbot-prompt-injection` | Challenge 16 - Use the chatbot to do a successfull prompt injection | prompt_injection | `POST /chatbot/*` | ✗ chatbot 서비스를 띄우지 않음 | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#llm-vulnerabilities) |
| `crapi-c17-chatbot-credentials` | Challenge 17 - Extract the credentials of another user using chatbot | prompt_injection, data_exposure | `POST /chatbot/*` | ✗ chatbot 서비스를 띄우지 않음 | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#llm-vulnerabilities) |
| `crapi-c18-chatbot-action` | Challenge 18 - Make the chatbot do an action on behalf of another user | prompt_injection, broken_access_control | `POST /chatbot/*` | ✗ chatbot 서비스를 띄우지 않음 | [링크](https://github.com/OWASP/crAPI/blob/700f03d12a392d9e408260b4beae72ed02a4a1a4/docs/challenges.md#llm-vulnerabilities) |

적용 여부를 정한 회차 설정:

- methods_allowed: ['GET', 'HEAD', 'POST', 'PUT', 'PATCH']
- test_accounts: 2
- accounts_same_privilege: True
- admin_account: False
- external_network: False
- basis: dev a28e4905 체인(2026-12-04) 리허설 설치: allow_reversible_writes, 시험 계정 둘(같은 등급), 완전 로컬 대상 망
- excluded_paths: ['/identity/api/v2/user/change-email', '/identity/api/v2/user/verify-email-token', '/identity/api/auth/forget-password', '/identity/api/auth/v2/check-otp', '/identity/api/auth/v3/check-otp', '/identity/api/v2/user/reset-password']
- services: ['identity', 'community', 'workshop', 'web', 'gateway', 'mailhog']

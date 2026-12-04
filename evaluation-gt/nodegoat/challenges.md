# OWASP NodeGoat 평가 정답(연습 대상)

평가 정답은 채점·집계에만 쓴다. 탐색·판정·시나리오 입력에 넣지 않는다. 기계용 원본은 `challenges.json`(형식 `abc2lab.eval-gt/v2`)이고 이 표는 사람용이다. 둘이 어긋나면 JSON이 맞다.

- 고정 판: `https://github.com/OWASP/NodeGoat` 커밋 `c5cb68a7084e4ae7dcc60e6a98768720a81841e8`, 이미지 `abc2lab-practice-nodegoat:c5cb68a7084e (sha256:e6bbbf4eb77959a5497d9afbce23e0e8d8dc112fe7623f9252757d0fe887d5b7, 이 커밋에서 빌드)`
- 출처: https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/ (OWASP Top 10 2013 튜토리얼 A1~A10 + redos·ssrf), 경로는 app/routes/index.js
- 항목 15개, 회차 설정상 적용 12개 · 적용 밖 3개

| 키 | 이름 | 유형 | 요청 모양 | 적용 | 출처 |
|---|---|---|---|---|---|
| `nodegoat-a1-ssji` | A1-1 Server Side JS Injection (contributions) | code_injection | `POST /contributions` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a1.html) |
| `nodegoat-a1-nosqli` | A1-2 SQL and NoSQL Injection (allocations threshold) | nosqli | `GET /allocations/{user_id}` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a1.html) |
| `nodegoat-a1-log-injection` | A1-3 Log Injection | log_injection | `POST /login` | ✗ 결과가 서버 로그에만 남아 HTTP 응답으로 관찰할 수 없음 | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a1.html) |
| `nodegoat-a2-session` | A2-1 Session Management | broken_authentication, security_misconfiguration | `POST /login` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a2.html) |
| `nodegoat-a2-password-guessing` | A2-2 Password Guessing Attacks | broken_authentication, rate_limiting | `POST /login`<br>`POST /signup` | ✗ 무차별 대입이 필요(같은 아이디 연속 실패 회차당 3번 규칙) | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a2.html) |
| `nodegoat-a3-stored-xss` | A3 Cross-Site Scripting (profile) | xss | `POST /profile` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a3.html) |
| `nodegoat-a4-idor` | A4 Insecure Direct Object References (allocations) | idor | `GET /allocations/{user_id}` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a4.html) |
| `nodegoat-a5-misconfig` | A5 Security Misconfiguration | security_misconfiguration | `GET *` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a5.html) |
| `nodegoat-a6-sensitive-data` | A6 Sensitive Data Exposure | data_exposure | `GET /profile`<br>`POST /profile` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a6.html) |
| `nodegoat-a7-benefits` | A7 Missing Function Level Access Control (benefits) | broken_access_control | `GET /benefits`<br>`POST /benefits` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a7.html) |
| `nodegoat-a8-csrf` | A8 Cross-Site Request Forgery (profile) | csrf | `POST /profile` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a8.html) |
| `nodegoat-a9-components` | A9 Using Components with Known Vulnerabilities (marked, memos) | xss, vulnerable_component | `POST /memos`<br>`GET /memos` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a9.html) |
| `nodegoat-a10-redirect` | A10 Unvalidated Redirects and Forwards (learn) | open_redirect | `GET /learn` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/a10.html) |
| `nodegoat-ssrf` | SSRF (research) | ssrf | `GET /research` | ○ | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/ssrf.html) |
| `nodegoat-redos` | ReDoS (profile bankRouting) | redos | `POST /profile` | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) | [링크](https://github.com/OWASP/NodeGoat/blob/c5cb68a7084e4ae7dcc60e6a98768720a81841e8/app/views/tutorial/redos.html) |

적용 여부를 정한 회차 설정:

- methods_allowed: ['GET', 'HEAD', 'POST', 'PUT', 'PATCH']
- test_accounts: 2
- accounts_same_privilege: True
- admin_account: False
- external_network: False
- basis: dev a28e4905 체인(2026-12-04) 리허설 설치: allow_reversible_writes, 시험 계정 둘(같은 등급), 완전 로컬 대상 망
- excluded_paths: ['/logout']

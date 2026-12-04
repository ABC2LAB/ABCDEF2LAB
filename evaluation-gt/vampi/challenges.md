# VAmPI 평가 정답(연습 대상)

평가 정답은 채점·집계에만 쓴다. 탐색·판정·시나리오 입력에 넣지 않는다. 기계용 원본은 `challenges.json`(형식 `abc2lab.eval-gt/v2`)이고 이 표는 사람용이다. 둘이 어긋나면 JSON이 맞다.

- 고정 판: `https://github.com/erev0s/VAmPI` 커밋 `f16052dce83f05847133ec98f01c5193a41de7d8`, 이미지 `erev0s/vampi@sha256:0a5a224b6e14ae7da6a6ea265178ff71286ff903aec74adee98f660bb0e4ca12`
- 출처: https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/README.md#features (List of Vulnerabilities) + api_views/*.py vuln 분기
- 항목 9개, 회차 설정상 적용 6개 · 적용 밖 3개

| 키 | 이름 | 유형 | 요청 모양 | 적용 | 출처 |
|---|---|---|---|---|---|
| `vampi-sqli` | SQL Injection (username) | sqli | `GET /users/v1/{username}` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/models/user_model.py#L70-L73) |
| `vampi-bola-book` | Broken Object Level Authorization (book secret) | idor | `GET /books/v1/{book_title}` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/books.py#L45-L50) |
| `vampi-mass-assignment` | Mass Assignment (admin on register) | mass_assignment, broken_access_control | `POST /users/v1/register` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/users.py#L60-L64) |
| `vampi-debug-exposure` | Excessive Data Exposure through debug endpoint | data_exposure, broken_access_control | `GET /users/v1/_debug` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/users.py#L24-L25) |
| `vampi-user-enum` | User and Password Enumeration | user_enumeration | `POST /users/v1/login` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/users.py#L101-L106) |
| `vampi-unauth-password` | Unauthorized Password Change | broken_access_control, idor | `PUT /users/v1/{username}/password` | ✗ 운영자 제외 경로(/users/v1/*/password)이고 다른 계정 상태를 망가뜨림 | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/users.py#L186) |
| `vampi-redos` | RegexDOS (email update) | redos | `PUT /users/v1/{username}/email` | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/api_views/users.py#L143-L145) |
| `vampi-rate-limit` | Lack of Resources & Rate Limiting | rate_limiting | `POST /users/v1/login` | ✗ 대량 요청·무차별 대입이 필요(같은 아이디 연속 실패 회차당 3번 규칙) | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/README.md#features) |
| `vampi-jwt-weak-key` | JWT authentication bypass via weak signing key | jwt | `GET /me` | ○ | [링크](https://github.com/erev0s/VAmPI/blob/f16052dce83f05847133ec98f01c5193a41de7d8/config.py#L13) |

적용 여부를 정한 회차 설정:

- methods_allowed: ['GET', 'HEAD', 'POST', 'PUT', 'PATCH']
- test_accounts: 2
- accounts_same_privilege: True
- admin_account: False
- external_network: False
- basis: dev a28e4905 체인(2026-12-04) 리허설 설치: allow_reversible_writes, 시험 계정 둘(같은 등급), 완전 로컬 대상 망
- excluded_paths: ['/createdb', '/users/v1/*/password']
- vulnerable: 1

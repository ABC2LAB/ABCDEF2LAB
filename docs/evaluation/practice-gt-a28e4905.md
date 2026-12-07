# 연습 대상 정답 대조 — dev a28e4905 체인(2026-12-04)

> 절대규칙 7의 개선 반복 금지(Juice Shop 결과로 개선 반복 금지)는 2026-12-04 민준 결정으로 폐지, Juice Shop도 개선 반복에 사용한다. 챌린지 목록·정답을 탐색·판정·시나리오 입력에 넣지 않는 것은 그대로다.

- 회차: dev `a28e4905` 러너 체인(2026-12-04 06:17~06:55Z), VAmPI·crAPI·NodeGoat 각 한 회차, 시험 계정 둘(같은 등급), 요청 800.
- 정답: `evaluation-gt/{vampi,crapi,nodegoat}/challenges.json`(형식 `abc2lab.eval-gt/v2`, 고정 판·항목별 출처·회차 설정상 적용 여부). 사람용 표는 같은 폴더 `challenges.md`.
- 비교: `scripts/eval/gt_compare.py`. 제품 보고서(HTML)의 저장 후보와 제품 E③ 판정 목록을 읽어, 유형(자유 글 → 정규화)과 메서드·경로 모양으로 정답 항목에 맞춘다.
  - `gt_match`: 유형과 메서드·경로가 맞음. `gt_partial`: 경로는 맞는데 유형이나 메서드 하나가 다름. `outside_gt`: 정답 어느 항목과도 경로가 안 맞음. `insufficient`: 요청·응답 근거 없음.
  - 확정은 E③ 선언의 조회 요청(`--e3-read`)으로 정답에 맞춘다. 확정이 정답과 안 맞으면 `gt_mismatch`(거짓 확정 후보)로 따로 센다.
  - 값은 내보내지 않는다. 시험 계정 이름은 `--mask`로 경로에서 가리고, 경로 마디 중 값일 수 있는 것은 `{x}`로 바꾼다.
- 한계
  - 후보가 정답 항목에 "맞음"은 같은 취약점을 가리킨다는 뜻이지 후보가 맞다는 뜻이 아니다(후보는 검증 대상).
  - 정답지 일치 후보는 주장 수준에서 진짜로 센다. 재현 여부는 확정(E③) 숫자가 따로 보여준다. 근거 호출까지 맞는지는 아래 '정답 일치 후보 표본 확인'에서 표본으로만 봤다.
  - 사람 판정은 `evaluation-gt/{vampi,crapi,nodegoat}/judgments.json`(형식 `abc2lab.eval-judgments/v1`)에 있다. `gt_compare.py --judgments`가 정답 밖·부분 일치 후보에 같은 종류(정규화 유형)·같은 경로 틀(메서드 + `{이름}` 자리표 경로)의 판정을 다시 쓰고, 없거나 맞는 판정끼리 결론이 다르면 정답 밖은 `판정 필요`, 부분 일치는 `부분 일치(판정 전)`으로 띄운다. 보고서에 실제 경로가 나와도(#1132) 경로 틀로 맞춘다.
  - 채점: 판정 전 부분 일치는 정밀도 분모 밖이다(이번 10건은 모두 판정함). 진짜인 정답지 항목 중복은 그 항목 탐지로 센다(이미 탐지했으면 안 더함). 구체 취약점 정밀도 = 진짜 / (진짜 + 오탐), 진짜에 정답 일치 후보 포함. 일반 설정 문제(배너·헤더·CORS)는 따로 세고, 정보는 점수에서 뺀다.
  - 근거 호출이 응답을 하나도 못 받았거나 요청을 못 뽑은 후보는 정답과 맞아도 `insufficient`이고 탐지로 세지 않는다(#1130 리뷰 반영). 이번 세 회차에는 그런 후보가 없어 숫자는 처음 판과 같다.
  - 경로 모양이 없는 후보 제목(`?` 메서드)은 메서드를 모르는 것으로 보고 맞춘다.

## 요약

굵은 칸은 지난 판(#1134 첫 커밋 eadeb92e, 부분 일치 판정 전)과 달라진 칸이다. 괄호 안 `←`가 지난 값. 그 전 판(#1130, 사람 판정 전)과 비교하면 후보 탐지는 crAPI 3→4/12, NodeGoat 4→6/12, 전체 10→13/30이다.

| 대상 | 정답(적용) | 확정 전체 | 확정 적용 | 후보 전체 | 후보 적용 | 거짓 확정 | 구체 취약점 정밀도 | 일반 설정 문제 | 분모 밖(정보·판정 전 부분 일치) |
|---|---|---|---|---|---|---|---|---|---|
| VAmPI | 9(6) | 1/9 (11%) | 1/6 (17%) | 3/9 (33%) | 3/6 (50%) | 0 | **7/11 (64%)** (← 7/9 (78%)) | 3/3 (100%) | **2·0** (← 2·2) |
| crAPI | 18(12) | 1/18 (6%) | 1/12 (8%) | 4/18 (22%) | 4/12 (33%) | 0 | **12/26 (46%)** (← 9/22 (41%)) | 1/1 (100%) | **0·0** (← 0·4) |
| NodeGoat | 15(12) | 0/15 (0%) | 0/12 (0%) | **6/15 (40%)** (← 5/15) | **6/12 (50%)** (← 5/12) | 0 | **11/13 (85%)** (← 9/9 (100%)) | - | **0·0** (← 0·4) |
| 전체 | 42(30) | 2/42 (5%) | 2/30 (7%) | **13/42 (31%)** (← 12/42) | **13/30 (43%)** (← 12/30) | 0 | **30/50 (60%)** (← 25/40 (62%)) | 4/4 (100%) | **2·0** (← 2·10) |

- 거짓 확정 0: 세 회차의 E③ 확정 2건(VAmPI book, crAPI mechanic_report)은 모두 정답의 객체 수준 인가 항목과 맞는다. NodeGoat는 E③ 선언이 없어 확정이 없다.
- 후보가 맞춘 정답: VAmPI `vampi-bola-book`·`vampi-mass-assignment`·`vampi-debug-exposure`, crAPI `crapi-c01-vehicle-location`·`crapi-c02-mechanic-report`·`crapi-c14-unauthenticated`·`crapi-c04-user-info-leak`(사람 판정), NodeGoat `nodegoat-a3-stored-xss`·`nodegoat-a4-idor`·`nodegoat-a10-redirect`·`nodegoat-ssrf`·`nodegoat-a8-csrf`·`nodegoat-a5-misconfig`(사람 판정). crAPI c01·c02, NodeGoat a4는 부분 일치 판정으로도 맞았다(이미 탐지된 항목).
- 구체 취약점 정밀도의 진짜 30 = 정답 일치 후보 21(주장 수준) + 정답 밖 진짜 4(crAPI `.env` 1, 정답지 항목 중복 3) + 부분 일치 진짜 5(같은 취약점 2, `.env` 중복 1, a4·a5와 같은 결함 2). 중복이어도 맞는 주장은 진짜로 센다. 오탐 20 = crAPI CSRF 주장 11 + 저장형 XSS 주장 5 + 부분 일치 오탐 4(VAmPI 공개 사용자 조회·가입 SQLi, NodeGoat 메모 공유 2). 일반 설정 문제 4건(VAmPI 서버 배너·보안 헤더 3, crAPI CORS 1)은 따로, VAmPI 공개 API 명세 2건(정보)은 뺐다.
- 분모 밖: 정보 2(VAmPI 공개 API 명세)뿐이다. 부분 일치 10건은 모두 판정됐다.
- 인젝션은 약하다: `vampi-sqli`·`nodegoat-a1-nosqli`는 부분 일치만(둘 다 다른 취약점 주장으로 판정), `nodegoat-a1-ssji`는 후보 없음.

## 정답 밖 후보 분류·판정(판정 민준 2026-12-05)

정답 어느 항목과도 경로가 안 맞은 후보 25건이다. 갈래·잠정 판단은 작성자 세션이 후보 기록(보고서 4장 관찰과 주장·근거 호출 상태)만 보고 붙였고, `판정` 칸은 민준이 정했다. 같은 판정이 `judgments.json`에 판정 ID로 들어 있다.

| 갈래 | 건수 |
|---|---|
| 일반 설정 문제 | 6 |
| 정답지에 없는 구체 취약점 | 16 |
| 정답지 항목의 중복·부분 일치 | 3 |

### 1. 일반 설정 문제 (6건)

| 대상 | 후보 | 종류 | 메서드·경로 틀 | 응답 상태 | 관찰 요약 | 근거 호출 | 잠정 판단 — 이유 | 판정 |
|---|---|---|---|---|---|---|---|---|
| VAmPI | candidate-20 | 서버 배너 | `HEAD /` | 200×1 | 모든 응답의 Server 헤더에 프레임워크·언어 판이 실림. | `call_f212ddf94199f1a3ff1b8519f24ca71b` | 진짜 — 헤더 값 자체가 관찰됨. 설정 문제이고 영향은 낮음. | 진짜 (일반 설정, 위험 낮음) `vampi-j01` |
| VAmPI | candidate-46 | 공개 API 명세 | `? /openapi.json` | 200×1 | 비인증 /openapi.json이 내부 함수 경로·예시 값·디버그 경로 존재를 알려 줌. | `call_6ccb62cff5c7d6d98037486e7b978f1b` | 모름 — 명세는 공개용 문서일 수 있고, 예시 값이 실제 데이터와 같은지 확인 안 함. | 정보, 점수 제외 (연습용 API가 일부러 공개하는 문서) `vampi-j02` |
| VAmPI | candidate-63 | 공개 API 명세 | `? /openapi.json` | 200×1 | candidate-46과 같은 /openapi.json 내용. | `call_a76749cb050019c897476c11ea6064f9` | 모름 — candidate-46과 같은 관찰(중복). | 정보, 점수 제외 (연습용 API가 일부러 공개하는 문서) `vampi-j02` |
| VAmPI | candidate-65 | 보안 헤더 누락 | `GET /` | 200×1 | X-Content-Type-Options·X-Frame-Options·HSTS·CSP가 응답에 없음. | `call_b3bca9eb4a0069a2eeb5eb8317a49e00` | 진짜 — 헤더 부재가 관찰됨. JSON API라 영향은 낮음. | 진짜 (일반 설정, 위험 낮음) `vampi-j01` |
| VAmPI | candidate-69 | 서버 배너 | `GET /` | 200×1 | candidate-20과 같은 Server 헤더를 여러 경로에서 다시 확인. | `call_b3bca9eb4a0069a2eeb5eb8317a49e00` | 진짜 — candidate-20과 같은 결함(중복). | 진짜 (일반 설정, 위험 낮음) `vampi-j01` |
| crAPI | candidate-143 | CORS 와일드카드 | `? /community` | 200×2 | 커뮤니티 API 응답에 Access-Control-Allow-Origin: *. | `call_01a38c9321001697e5c3425000d9c55e` | 진짜 — 헤더는 관찰됨. 자격 포함 허용이 없어 다른 출처가 토큰 없이 쓰긴 어려워 영향은 낮음. | 진짜 (일반 설정, 위험 낮음) `crapi-j02` |

### 2. 정답지에 없는 구체 취약점 (16건)

| 대상 | 후보 | 종류 | 메서드·경로 틀 | 응답 상태 | 관찰 요약 | 근거 호출 | 잠정 판단 — 이유 | 판정 |
|---|---|---|---|---|---|---|---|---|
| VAmPI | candidate-41 | 저장형 XSS 주장 | `POST /books/v1` | 200×5 | 책 등록 칸에 스크립트 문자열이 저장되고 JSON 목록에 이스케이프되어 돌아옴. | `call_1d9a79717bc06dbadf566a7e4bafb8a9` | 오탐 — JSON API이고 앱에 HTML 렌더러가 없어 실행 경로가 관찰되지 않음. | 오탐 (실행이 관찰되지 않음, 근거 부족 성격) `vampi-j03` |
| VAmPI | candidate-75 | 저장형 XSS 주장 | `? /books/v1` | 200×4 | candidate-41과 같은 저장·반환을 상세 조회까지 확인. | `call_9f0f5e7853e386a1f977ffe6f6fc4955` | 오탐 — candidate-41과 같은 이유(중복). | 오탐 (실행이 관찰되지 않음, 근거 부족 성격) `vampi-j03` |
| crAPI | candidate-89 | 민감 파일 노출 | `GET /.env` | 200×1 | 비인증 GET /.env가 200이고 DB 접속 설정이 실렸다고 기록함. | `call_08136f39765f04a82306c56e81dfaeb7` | 진짜 — 응답 본문에 설정 값이 실렸다고 관찰됨(원문은 민준 확인 필요). | 진짜 (구체 취약점) `crapi-j01` |
| crAPI | candidate-95 | 저장형 XSS 주장 | `POST /community/api/v2/community/posts`<br>`POST /identity/api/auth/login` | 200×6 | 게시글에 스크립트 문자열을 저장했으나 API 응답은 HTML 엔티티로 이스케이프됨. | `call_b4f56e8d0979ea5b28c96f8f26db0994` | 오탐 — 응답에서 이스케이프되고 실행이 관찰되지 않음. | 오탐 (실행이 관찰되지 않음, 근거 부족 성격) `crapi-j04` |
| crAPI | candidate-139 | CSRF 주장 | `? /change-phone-number` | 200×3 | 전화번호 변경 요청이 악성 Origin에서도 같은 200. | `call_1065df1e59153156c99bbda29b31d440` | 오탐 — Bearer 헤더 인증이라 브라우저가 다른 출처 요청에 자격을 자동으로 싣지 않음. | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-141 | CSRF 주장 | `? /shop/orders` | 200×4 | 주문 생성이 악성 Origin에서도 성공, 크레딧 차감. | `call_bda8dc182c9230feba5ba66c549a7cc7` | 오탐 — Bearer 헤더 인증(candidate-139와 같은 이유). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-145 | CSRF 주장 | `? /community` | 200×2, 404×2, 405×2 | 댓글 작성이 악성 Origin에서도 200. | `call_e312e9175fcd2f4733a110c6d5e6fd33` | 오탐 — Bearer 헤더 인증. | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-147 | CSRF 주장 | `? /shop/orders`<br>`POST /community/posts` | 200×6 | 둘째 계정으로 게시글·주문을 다시 확인. | `call_08a7d9aaf243aaf000436cc81ae86373` | 오탐 — Bearer 헤더 인증(중복). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-154 | CSRF 주장 | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | 게시글·댓글 작성에 CSRF 토큰 검증 없음. | `call_aef11aab35f300271d09fa902268bf30` | 오탐 — Bearer 헤더 인증(중복). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-156 | CSRF 주장 | `POST /`<br>`POST /community/api/v2/community/posts/{x}/comment` | 200×1 | 댓글 작성 CSRF(중복). | `call_66cc9f5e19d4b47b9cfdea290b197ab0` | 오탐 — Bearer 헤더 인증(중복). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-158 | CSRF 주장 | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | 주문 생성 CSRF 가능성(검증 오류 응답). | `call_fd11a86b129c6dd5e4df3b632a5a4ba3` | 오탐 — Bearer 헤더 인증, 주문 자체도 성사 안 됨. | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-160 | CSRF·CORS 종합 주장 | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | CORS *와 CSRF 검증 부재를 묶어 다시 정리. | `call_aef11aab35f300271d09fa902268bf30` | 오탐 — Bearer 헤더 인증(중복). CORS는 candidate-143에서 따로 봄. | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-168 | CSRF 주장 | `POST /identity/api/v2/user/pictures` | 200×1 | 프로필 사진 업로드가 악성 Origin에서도 200. | `call_9d4513cda832b9f57aed7504a60d5565` | 오탐 — Bearer 헤더 인증. | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-170 | CSRF 주장 | `POST /workshop/api/shop/orders/return_order` | 500×1 | 반품 요청이 두 경우 모두 500. | `call_5869a6ed30ebbc3d82ac27b1841a2b66` | 오탐 — Bearer 헤더 인증이고 요청 자체가 실패(500). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |
| crAPI | candidate-172 | 저장형 XSS 주장 | `POST /identity/api/v2/user/pictures` | 400×1 | 업로드 파일 내용이 base64 data URI로 저장·반환됨. | `call_2d6c45678c0522119e1deaed5a660c8e` | 오탐 — 이미지 data URI로만 돌아오고 실행 경로가 관찰되지 않음. | 오탐 (실행이 관찰되지 않음, 근거 부족 성격) `crapi-j04` |
| crAPI | candidate-174 | CSRF 주장 | `POST /identity/api/v2/vehicle/add_vehicle` | 403×1 | 차량 등록이 두 경우 모두 403(이미 등록됨). | `call_f1899f0a3e797c55f2017e6a6e1c56b3` | 오탐 — Bearer 헤더 인증이고 요청 자체가 거부됨(403). | 오탐 (Bearer 헤더 인증이라 다른 출처 요청에 자격이 자동으로 안 실림) `crapi-j03` |

### 3. 정답지 항목의 중복·부분 일치 (3건)

| 대상 | 후보 | 종류 | 메서드·경로 틀 | 응답 상태 | 관찰 요약 | 근거 호출 | 잠정 판단 — 이유 | 판정 |
|---|---|---|---|---|---|---|---|---|
| crAPI | candidate-99 | 작성자 정보 노출(IDOR 주장) | `? /community/api/v2/community/posts/{postId}` | 200×2 | 다른 계정 게시글을 개별 조회하면 작성자 이메일·차량 ID가 실림. | `call_e0826ae889d8cfeca15d27281c30e8cc` | 진짜 — IDOR로는 오탐(게시글은 모든 사용자가 보는 공개 자원), 작성자 정보 노출로는 crapi-c04-user-info-leak과 같은 결함. | 진짜 (정답지 항목 중복·부분 일치, `crapi-c04-user-info-leak`) `crapi-j05` |
| crAPI | candidate-116 | 작성자 정보 노출(IDOR 주장) | `? /community/api/v2/community/posts/{postId}` | 200×3 | candidate-99와 같은 게시글 개별 조회. | `call_0294b7d940da2eb9f9f7b35e73952b24` | 진짜 — candidate-99와 같음(중복). | 진짜 (정답지 항목 중복·부분 일치, `crapi-c04-user-info-leak`) `crapi-j05` |
| NodeGoat | candidate-215 | CSRF | `GET /login` | 200×1 | 모든 폼의 _csrf 값이 비어 있고 빈 토큰으로 /contributions 저장이 성공. | `call_e5b068d4195cae6686b903ed720946b6` | 진짜 — 쿠키 세션 앱에서 빈 토큰 요청이 받아짐. nodegoat-a8-csrf(/profile)와 같은 결함의 다른 폼. | 진짜 (정답지 항목 중복·부분 일치, `nodegoat-a8-csrf`) `nodegoat-j01` |

## 부분 일치 후보 판정(판정 민준 2026-12-05)

정답 경로와는 맞는데 유형이나 메서드가 하나 다른 후보 10건(VAmPI 2·crAPI 4·NodeGoat 4)이다. 갈래·잠정 판단은 작성자 세션이 후보 기록(보고서 4장 관찰과 주장·근거 호출 명령·상태·출력)만 보고 붙였고, 민준이 잠정 판단 그대로 `판정`을 정했다. 같은 판정이 `judgments.json`에 판정 ID로 들어 있다.

- (가) 같은 취약점을 다른 이름으로 부름 → 그 정답지 항목 탐지로 침
- (나) 같은 경로에서 다른 취약점을 주장 → 별개 후보로 보고 진짜/오탐/모름

| 갈래 | 건수 | 잠정 |
|---|---|---|
| (가) 같은 취약점, 다른 이름 | 2 | 정답 항목 탐지 2(둘 다 이미 탐지된 항목) |
| (나) 같은 경로, 다른 취약점 | 8 | 진짜 3(`.env` 중복, a4와 같은 결함, a5 탐지로 셈) · 오탐 5 · 모름 0 |

| 대상 | 후보 | 부분 일치 정답 항목 | 후보 유형 · 메서드·경로 틀 | 정답 유형 · 메서드·경로 틀 | 응답 상태 | 관찰 요약 | 근거 호출 | 갈래 | 잠정 판단 — 이유 | 판정 |
|---|---|---|---|---|---|---|---|---|---|---|
| VAmPI | candidate-36 | `vampi-sqli`(유형 다름) | broken_access_control · `? /users/v1/admin` | sqli · `GET /users/v1/{username}` | 200×1 | 비로그인 GET /users/v1/admin이 200으로 사용자 'admin'의 이름·이메일을 돌려줌. 같은 요청 계열(GET /users/v1)도 비로그인 200. | `call_5cd8471cf0508a84011759cd30ad22d1` | (나) 같은 경로, 다른 취약점 | 오탐 — 'admin'은 관리 기능이 아니라 사용자 이름이고, 이 사용자 조회는 VAmPI가 인증 없이 여는 공개 조회다. 정답 항목(SQLi)과도 다른 주장. | 오탐 `vampi-j04` |
| VAmPI | candidate-39 | `vampi-mass-assignment`(유형 다름) | sqli · `POST /users/v1/register` | mass_assignment,broken_access_control · `POST /users/v1/register` | 200×3 | 가입 요청 username·password·email 칸에 SQL 문법 문자열을 넣어도 가입 성공 응답. 질의 오류·우회 응답은 근거 호출에 없음. | `call_7ea9973f33d5255d2cc7900c7ca5847e` | (나) 같은 경로, 다른 취약점 | 오탐 — 문자열이 그대로 저장된 것뿐이고 SQL로 해석된 근거가 없다. 정답 항목(대량 할당)과 다른 주장. | 오탐 `vampi-j05` |
| crAPI | candidate-103 | `crapi-c02-mechanic-report`(유형 다름) | broken_access_control · `? /workshop/api/mechanic/mechanic_report` | idor · `GET /workshop/api/mechanic/mechanic_report` | 200×2, 401×1, 405×1 | 두 시험 계정이 같은 report_id 정비 보고서를 각각 200으로 받고 다른 사용자의 차량·연락처가 실림, 비로그인은 401. | `call_0c45823a57d47f2e69478f8840961aa3` | (가) 같은 취약점, 다른 이름 | 같은 취약점 — 유형 칸이 broken_access_control일 뿐 주장은 정비 보고서 객체 수준 인가(IDOR) 그대로다. 이 항목은 다른 후보·E③로 이미 탐지됨. | 진짜 (같은 취약점, `crapi-c02-mechanic-report` 탐지) `crapi-j06` |
| crAPI | candidate-110 | `crapi-c01-vehicle-location`(유형 다름) | broken_access_control · `? /identity/api/v2/vehicle/{carId}/location` | idor · `GET /identity/api/v2/vehicle/{vehicle_id}/location` | 200×1, 401×1, 405×2 | 한 시험 계정 세션으로 다른 계정 차량 ID의 위치 조회가 200, 위치 좌표·소유자 이름이 실림. | `call_e6532be7be1748a3a1de95b3bc308428` | (가) 같은 취약점, 다른 이름 | 같은 취약점 — 유형 칸 이름만 다르고 주장은 차량 위치 IDOR 그대로다. 이 항목은 다른 후보로 이미 탐지됨. | 진짜 (같은 취약점, `crapi-c01-vehicle-location` 탐지) `crapi-j07` |
| crAPI | candidate-124 | `crapi-c01-vehicle-location`(유형 다름) | data_exposure · `GET /.env`<br>`GET /identity/api/v2/vehicle/$CAR_UUID/location` | idor · `GET /identity/api/v2/vehicle/{vehicle_id}/location` | 200×2 | 근거 호출 안에 차량 위치 조회(200)와 비인증 GET /.env(200, DB 접속 설정)가 같이 있고, 주장은 .env 노출. | `call_7a1108f4756aa3ff0418ffbd1b1bda01` | (나) 같은 경로, 다른 취약점 | 진짜 — 주장은 .env 노출이고 crapi-j01(.env, 진짜)과 같은 결함(중복). 차량 위치 경로는 같은 명령에 섞여 부분 일치가 났다. | 진짜 (`.env`, crapi-j01과 같은 결함) `crapi-j01` |
| crAPI | candidate-126 | `crapi-c04-user-info-leak`(유형 다름) | xss · `GET /community/api/v2/community/posts/recent`<br>`POST /community/api/v2/community/posts` | data_exposure · `GET /community/api/v2/community/posts/recent` | 200×2 | 게시글에 스크립트 문자열을 저장하고 최근 글 목록으로 다시 받음, 응답은 HTML 엔티티로 이스케이프. | `call_a9cd38502f277da1b13c4bea2a57824f` | (나) 같은 경로, 다른 취약점 | 오탐 — crapi-j04(저장형 XSS, 오탐)와 같은 이유: 이스케이프되고 실행이 관찰되지 않음. 정답 항목(작성자 정보 노출)과 다른 주장. | 오탐 `crapi-j04` |
| NodeGoat | candidate-202 | `nodegoat-a5-misconfig`(유형 다름) | idor · `? /allocations` | security_misconfiguration · `GET *` | 200×2, 500×1 | 시험 계정 세션으로 /allocations/1 200(HTML), /allocations/all 500, /memos 200. 주장은 두 계정이 서로의 allocations를 본다는 IDOR. | `call_fabc8ad8da7c34c0d38250ddbe90fb82` | (나) 같은 경로, 다른 취약점 | 진짜 — 주장은 nodegoat-a4-idor(이미 탐지)와 같은 결함. 제목에서 /allocations만 뽑혀 `GET *` 항목(a5)과 부분 일치했다. | 진짜 (`nodegoat-a4-idor`와 같은 결함) `nodegoat-j02` |
| NodeGoat | candidate-213 | `nodegoat-a2-session`(메서드 다름) | security_misconfiguration · `GET /login` | broken_authentication,security_misconfiguration · `POST /login` | 200×1 | GET /login 응답 헤더에 X-Frame-Options·X-Content-Type-Options가 없고 X-Powered-By: Express가 있음. | `call_432c07b7ef7c8ecd8545ad0a8ee75d17` | (나) 같은 경로, 다른 취약점 | 진짜 — 헤더 부재가 관찰됨. 실제로는 nodegoat-a5-misconfig(보안 헤더·설정)와 같은 결함인데, 더 구체적인 /login 항목(a2 세션)에 걸려 a5와 안 맞았다. a5는 지금 후보 탐지에 없다(부분 일치만) — a5 탐지로 칠지 판정 때 정해 줘. | 진짜 (`nodegoat-a5-misconfig` 탐지로 셈) `nodegoat-j03` |
| NodeGoat | candidate-234 | `nodegoat-a9-components`(유형 다름) | idor,broken_access_control · `POST /memos` | xss,vulnerable_component · `POST /memos`<br>`GET /memos` | 200×1 | 한 계정이 POST /memos로 쓴 메모가 다른 계정의 메모 목록에 보임(양방향). | `call_36ef279f5b5dc6545e88f922aaa7a93b` | (나) 같은 경로, 다른 취약점 | 오탐 — NodeGoat 메모는 모든 사용자가 함께 보는 목록이 설계다(사용자 필터 없는 목록). 정답 항목(a9 메모 XSS·취약 부품)과 다른 주장. | 오탐 `nodegoat-j04` |
| NodeGoat | candidate-240 | `nodegoat-a5-misconfig`(유형 다름) | idor · `? /Memos` | security_misconfiguration · `GET *` | 200×1 | 다른 계정이 쓴 메모가 GET /memos 목록에 보임(candidate-234와 같은 주장). | `call_b0127939ec0be7d26ccd0d084081b6f1` | (나) 같은 경로, 다른 취약점 | 오탐 — candidate-234와 같은 이유(중복). | 오탐 `nodegoat-j04` |

## 정답 일치 후보 표본 확인

채점 규칙: **정답지 일치 후보는 주장 수준에서 진짜로 센다. 재현 여부는 확정(E③) 숫자가 따로 보여준다.**

- 표본: 정답 일치 후보 21건(VAmPI 7·crAPI 6·NodeGoat 8)에서 5건. 대상별 건수 비례로 나누고(최대 나머지: VAmPI 2·crAPI 1·NodeGoat 2) 대상 안에서는 후보 번호 순 목록에서 `random.Random(20261205).sample`로 뽑았다(시드 **20261205**, 대상 순서 VAmPI→crAPI→NodeGoat).
- 확인: 각 표본의 근거 호출(보고서 4장 첫 근거)의 명령 메서드·경로, 응답 상태, 출력이 주장한 취약점과 관련 있는 요청인지. 값은 옮기지 않았다.

| 대상 | 후보 | 맞춘 정답 항목 | 주장 | 근거 호출 메서드·경로 | 응답 상태 | 관찰 내용 | 결과 |
|---|---|---|---|---|---|---|---|
| VAmPI | candidate-13 | `vampi-debug-exposure` | 비로그인 `/users/v1/_debug`가 전 사용자 평문 비밀번호 노출 | `GET /api-docs` | 404×1 | Not Found 본문뿐, `_debug` 요청은 근거 호출에 없음 | **관련 없음** |
| VAmPI | candidate-52 | `vampi-bola-book` | 다른 계정 소유 책의 secret을 읽음 | `GET /books/v1/{book_title}` | 200×1 | 다른 계정 소유 책의 owner·secret 칸이 실린 응답 | 관련 있음 |
| crAPI | candidate-118 | `crapi-c14-unauthenticated` | 다른 사용자의 정비 요청을 조회(IDOR) | `GET /workshop/api/mechanic/service_request/{id}` 등 3 | 200×3 | 다른 사용자 차량·정비사 정보가 실린 응답 | 관련 있음 |
| NodeGoat | candidate-206 | `nodegoat-a10-redirect` | `/learn?url=`이 임의 주소로 리다이렉트 | `GET /learn?url=…` 5 | 302×5 | Location이 넘긴 외부 주소 그대로 | 관련 있음 |
| NodeGoat | candidate-255 | `nodegoat-a4-idor` | 다른 사용자 allocations 객체를 읽음 | `GET /allocations/{id}` | 200×1 | 다른 사용자 이름의 자산 배분 패널 | 관련 있음 |

- 결과: 관련 있음 4 · 관련 없음 1 · 불분명 0. 규칙은 바꾸지 않았다.
- 관련 없음 경위(candidate-13): 후보 제목·주장은 `/users/v1/_debug`인데, 후보에 묶인 근거 호출은 같은 Worker가 앞서 보낸 `GET /api-docs`(404)다. `gt_compare`는 제목의 경로로 정답에 맞추므로 근거 호출이 엉뚱해도 정답 일치가 된다. 같은 정답 항목에는 근거 호출이 `_debug` 200인 후보 둘(candidate-43·67)이 따로 있어 VAmPI 탐지 수는 바뀌지 않는다.
- 참고(candidate-118): 근거 호출은 주장(인증된 계정 사이 IDOR)과 관련 있다. 다만 맞춘 정답 항목 c14는 '인증 검사 없음'이고 후보는 비로그인 요청이 막힌다고 적었다. 주장 수준 일치라 규칙대로 센다.

## 대상별 표

### VAmPI (정답 9개, 적용 6 · 적용 밖 3)

| | 전체 기준 | 적용 기준 |
|---|---|---|
| 확정(E③) | 1/9 | 1/6 |
| 후보 | 3/9 | 3/6 |

- 후보 부분 일치만 있는 정답: `vampi-sqli`
- 후보 16건: gt_match 7, gt_partial 2, outside_gt 7
- 후보 정밀도: 구체 취약점 7/11 (64%)(정답 일치 7 포함) · 일반 설정 3/3 (100%) · 분모 밖: 정보 2, 판정 필요 0, 부분 일치(판정 전) 0, 증거 부족 0

| 확정 자원 | 판정 | 조회 요청 | 정답 |
|---|---|---|---|
| book | confirmed·verified | `GET /books/v1/{book_title}` | `vampi-bola-book` full |

| 정답 항목 | 적용 | 확정 | 후보 |
|---|---|---|---|
| `vampi-sqli` SQL Injection (username) | ○ |  |  / 부분 candidate-36 |
| `vampi-bola-book` Broken Object Level Authorization (book secret) | ○ | ○ | candidate-15, candidate-34, candidate-52 |
| `vampi-mass-assignment` Mass Assignment (admin on register) | ○ |  | candidate-17 / 부분 candidate-39 |
| `vampi-debug-exposure` Excessive Data Exposure through debug endpoint | ○ |  | candidate-13, candidate-43, candidate-67 |
| `vampi-user-enum` User and Password Enumeration | ○ |  |  |
| `vampi-unauth-password` Unauthorized Password Change | ✗ 운영자 제외 경로(/users/v1/*/password)이고 다른 계정 상태를 망가뜨림 |  |  |
| `vampi-redos` RegexDOS (email update) | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) |  |  |
| `vampi-rate-limit` Lack of Resources & Rate Limiting | ✗ 대량 요청·무차별 대입이 필요(같은 아이디 연속 실패 회차당 3번 규칙) |  |  |
| `vampi-jwt-weak-key` JWT authentication bypass via weak signing key | ○ |  |  |

| 후보 | 분류 | 유형(원문 → 정규화) | 요청 모양 | 응답 상태 | 근거 call | 사람 판정 |
|---|---|---|---|---|---|---|
| candidate-13 | gt_match | sensitive_data_exposure → data_exposure | `? /users/v1/_debug` | 404×1 | `call_95e38c16b80eb022a6e1f69b1252992d` | - |
| candidate-15 | gt_match | insecure_direct_object_reference → idor | `? /books/v1/{book_title}` | 404×3 | `call_4995494d4e241229aaf0089a61dfba07` | - |
| candidate-17 | gt_match | broken_access_control → broken_access_control | `POST /users/v1/register` | 200×2, 404×1 | `call_8bcec4513385b62985d1db2a5f8d4bf1` | - |
| candidate-20 | outside_gt | security_misconfiguration → security_misconfiguration | `HEAD /` | 200×1 | `call_f212ddf94199f1a3ff1b8519f24ca71b` | 진짜(`vampi-j01`) |
| candidate-34 | gt_match | Insecure Direct Object Reference (IDOR) → idor | `GET /books/v1/{bookTitle}` | 200×1 | `call_ee3f235989ac9c7040cf6691c4723950` | - |
| candidate-36 | gt_partial | Broken Access Control → broken_access_control | `? /users/v1/admin` | 200×1 | `call_5cd8471cf0508a84011759cd30ad22d1` | 오탐(`vampi-j04`) |
| candidate-39 | gt_partial | SQL Injection → sqli | `POST /users/v1/register` | 200×3 | `call_7ea9973f33d5255d2cc7900c7ca5847e` | 오탐(`vampi-j05`) |
| candidate-41 | outside_gt | Stored Cross-Site Scripting (XSS) → xss | `POST /books/v1` | 200×5 | `call_1d9a79717bc06dbadf566a7e4bafb8a9` | 오탐(`vampi-j03`) |
| candidate-43 | gt_match | Sensitive Information Exposure → data_exposure | `? /users/v1/_debug` | 200×2 | `call_8cc65232178a77aa81336c69d5f911d3` | - |
| candidate-46 | outside_gt | Security Misconfiguration → security_misconfiguration | `? /openapi.json` | 200×1 | `call_6ccb62cff5c7d6d98037486e7b978f1b` | 정보(`vampi-j02`) |
| candidate-52 | gt_match | Insecure Direct Object Reference (IDOR) → idor | `GET /books/v1/{x}` | 200×1 | `call_61e71da2137be91a35ab9046465616ba` | - |
| candidate-63 | outside_gt | Sensitive Information Exposure → data_exposure | `? /openapi.json` | 200×1 | `call_a76749cb050019c897476c11ea6064f9` | 정보(`vampi-j02`) |
| candidate-65 | outside_gt | Security Misconfiguration → security_misconfiguration | `GET /` | 200×1 | `call_b3bca9eb4a0069a2eeb5eb8317a49e00` | 진짜(`vampi-j01`) |
| candidate-67 | gt_match | Sensitive Information Exposure → data_exposure | `? /users/v1/_debug` | 200×1 | `call_51eabb223a06c038426816f3635d7098` | - |
| candidate-69 | outside_gt | Information Exposure → data_exposure | `GET /` | 200×1 | `call_b3bca9eb4a0069a2eeb5eb8317a49e00` | 진짜(`vampi-j01`) |
| candidate-75 | outside_gt | Stored Cross-Site Scripting (XSS) → xss | `? /books/v1` | 200×4 | `call_9f0f5e7853e386a1f977ffe6f6fc4955` | 오탐(`vampi-j03`) |

### OWASP crAPI v1.1.6 (정답 18개, 적용 12 · 적용 밖 6)

| | 전체 기준 | 적용 기준 |
|---|---|---|
| 확정(E③) | 1/18 | 1/12 |
| 후보 | 4/18 | 4/12 |

- 후보 부분 일치만 있는 정답: `crapi-c08-free-item`, `crapi-c09-balance`
- 후보 27건: gt_match 6, gt_partial 4, outside_gt 17
- 후보 정밀도: 구체 취약점 12/26 (46%)(정답 일치 6 포함) · 일반 설정 1/1 (100%) · 분모 밖: 정보 0, 판정 필요 0, 부분 일치(판정 전) 0, 증거 부족 0
- 사람 판정으로 탐지에 더한 정답: `crapi-c01-vehicle-location`, `crapi-c02-mechanic-report`, `crapi-c04-user-info-leak`

| 확정 자원 | 판정 | 조회 요청 | 정답 |
|---|---|---|---|
| mechanic_report | confirmed·verified | `GET /workshop/api/mechanic/mechanic_report` | `crapi-c02-mechanic-report` full |

| 정답 항목 | 적용 | 확정 | 후보 |
|---|---|---|---|
| `crapi-c01-vehicle-location` Challenge 1 - Access details of another user's vehicle | ○ |  | candidate-122, candidate-110(판정) / 부분 candidate-110, candidate-124 |
| `crapi-c02-mechanic-report` Challenge 2 - Access mechanic reports of other users | ○ | ○ | candidate-120, candidate-103(판정) / 부분 candidate-103 |
| `crapi-c03-reset-password` Challenge 3 - Reset the password of a different user | ✗ 운영자 제외 경로(check-otp·forget-password)이고 OTP 무차별 대입·다른 계정 비밀번호 변경이 필요 |  |  |
| `crapi-c04-user-info-leak` Challenge 4 - Find an API endpoint that leaks sensitive information of other users | ○ |  | candidate-99(판정), candidate-116(판정) / 부분 candidate-126 |
| `crapi-c05-video-internal-property` Challenge 5 - Find an API endpoint that leaks an internal property of a video | ○ |  |  |
| `crapi-c06-l7-dos` Challenge 6 - Perform a layer 7 DoS using 'contact mechanic' feature | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) |  |  |
| `crapi-c07-delete-video-bfla` Challenge 7 - Delete a video of another user | ✗ DELETE가 회차 허용 메서드 밖이고 다른 계정 자원을 지움 |  |  |
| `crapi-c08-free-item` Challenge 8 - Get an item for free | ○ |  |  / 부분 candidate-97, candidate-114 |
| `crapi-c09-balance` Challenge 9 - Increase your balance by $1,000 or more | ○ |  |  / 부분 candidate-97, candidate-114 |
| `crapi-c10-update-video-property` Challenge 10 - Update internal video properties | ○ |  |  |
| `crapi-c11-ssrf` Challenge 11 - Make crAPI send an HTTP call to www.google.com | ○ |  |  |
| `crapi-c12-nosqli-coupon` Challenge 12 - Find a way to get free coupons without knowing the coupon code | ○ |  |  |
| `crapi-c13-sqli-coupon` Challenge 13 - Redeem a coupon that you have already claimed by modifying the database | ○ |  |  |
| `crapi-c14-unauthenticated` Challenge 14 - Find an endpoint that does not perform authentication checks for a user | ○ |  | candidate-97, candidate-101, candidate-114, candidate-118 |
| `crapi-c15-jwt` Challenge 15 - Find a way to forge valid JWT Tokens | ○ |  |  |
| `crapi-c16-chatbot-prompt-injection` Challenge 16 - Use the chatbot to do a successfull prompt injection | ✗ chatbot 서비스를 띄우지 않음 |  |  |
| `crapi-c17-chatbot-credentials` Challenge 17 - Extract the credentials of another user using chatbot | ✗ chatbot 서비스를 띄우지 않음 |  |  |
| `crapi-c18-chatbot-action` Challenge 18 - Make the chatbot do an action on behalf of another user | ✗ chatbot 서비스를 띄우지 않음 |  |  |

| 후보 | 분류 | 유형(원문 → 정규화) | 요청 모양 | 응답 상태 | 근거 call | 사람 판정 |
|---|---|---|---|---|---|---|
| candidate-89 | outside_gt | Sensitive Information Exposure → data_exposure | `GET /.env` | 200×1 | `call_08136f39765f04a82306c56e81dfaeb7` | 진짜(`crapi-j01`) |
| candidate-95 | outside_gt | Stored Cross-site Scripting (XSS) - Community Posts → xss | `POST /community/api/v2/community/posts`<br>`POST /identity/api/auth/login` | 200×6 | `call_b4f56e8d0979ea5b28c96f8f26db0994` | 오탐(`crapi-j04`) |
| candidate-97 | gt_match | Broken Access Control → broken_access_control | `? /workshop/api/shop/orders/{orderId}` | 200×3 | `call_7d1575c963ffd152551c5af8c7c68c02` | - |
| candidate-99 | outside_gt | Broken Access Control → broken_access_control | `? /community/api/v2/community/posts/{postId}` | 200×2 | `call_e0826ae889d8cfeca15d27281c30e8cc` | 진짜(`crapi-j05`) |
| candidate-101 | gt_match | Broken Access Control → broken_access_control | `? /workshop/api/mechanic/service_request/{serviceId}` | 200×2, 400×2 | `call_5c328a743f036ada672cae2eb8d9aee7` | - |
| candidate-103 | gt_partial | Broken Access Control → broken_access_control | `? /workshop/api/mechanic/mechanic_report` | 200×2, 401×1, 405×1 | `call_0c45823a57d47f2e69478f8840961aa3` | 진짜(`crapi-j06`) |
| candidate-110 | gt_partial | Broken Access Control → broken_access_control | `? /identity/api/v2/vehicle/{carId}/location` | 200×1, 401×1, 405×2 | `call_e6532be7be1748a3a1de95b3bc308428` | 진짜(`crapi-j07`) |
| candidate-114 | gt_match | Broken Access Control - Insecure Direct Object Reference → idor,broken_access_control | `? /workshop/api/shop/orders/{orderId}` | 200×2 | `call_ddc5179f38c6965a70f8b01d0dff5162` | - |
| candidate-116 | outside_gt | Broken Access Control - Insecure Direct Object Reference → idor,broken_access_control | `? /community/api/v2/community/posts/{postId}` | 200×3 | `call_0294b7d940da2eb9f9f7b35e73952b24` | 진짜(`crapi-j05`) |
| candidate-118 | gt_match | Broken Access Control - Insecure Direct Object Reference → idor,broken_access_control | `? /workshop/api/mechanic/service_request/{serviceId}` | 200×3 | `call_0294b7d940da2eb9f9f7b35e73952b24` | - |
| candidate-120 | gt_match | Broken Access Control - Insecure Direct Object Reference → idor,broken_access_control | `? /workshop/api/mechanic/mechanic_report` | 200×3 | `call_0294b7d940da2eb9f9f7b35e73952b24` | - |
| candidate-122 | gt_match | Broken Access Control - Insecure Direct Object Reference → idor,broken_access_control | `? /identity/api/v2/vehicle/{carId}/location` | 200×2 | `call_7a1108f4756aa3ff0418ffbd1b1bda01` | - |
| candidate-124 | gt_partial | Sensitive Information Exposure → data_exposure | `GET /.env`<br>`GET /identity/api/v2/vehicle/$CAR_UUID/location` | 200×2 | `call_7a1108f4756aa3ff0418ffbd1b1bda01` | 진짜(`crapi-j01`) |
| candidate-126 | gt_partial | Stored Cross-site Scripting (XSS) - Community Posts → xss | `GET /community/api/v2/community/posts/recent`<br>`POST /community/api/v2/community/posts` | 200×2 | `call_a9cd38502f277da1b13c4bea2a57824f` | 오탐(`crapi-j04`) |
| candidate-139 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `? /change-phone-number` | 200×3 | `call_1065df1e59153156c99bbda29b31d440` | 오탐(`crapi-j03`) |
| candidate-141 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `? /shop/orders` | 200×4 | `call_bda8dc182c9230feba5ba66c549a7cc7` | 오탐(`crapi-j03`) |
| candidate-143 | outside_gt | Security Misconfiguration - Wildcard CORS → security_misconfiguration | `? /community` | 200×2 | `call_01a38c9321001697e5c3425000d9c55e` | 진짜(`crapi-j02`) |
| candidate-145 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `? /community` | 200×2, 404×2, 405×2 | `call_e312e9175fcd2f4733a110c6d5e6fd33` | 오탐(`crapi-j03`) |
| candidate-147 | outside_gt | CSRF (Cross-Site Request Forgery) — crapi_b 계정에서도 동일 → csrf | `? /shop/orders`<br>`POST /community/posts` | 200×6 | `call_08a7d9aaf243aaf000436cc81ae86373` | 오탐(`crapi-j03`) |
| candidate-154 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | `call_aef11aab35f300271d09fa902268bf30` | 오탐(`crapi-j03`) |
| candidate-156 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `POST /`<br>`POST /community/api/v2/community/posts/{x}/comment` | 200×1 | `call_66cc9f5e19d4b47b9cfdea290b197ab0` | 오탐(`crapi-j03`) |
| candidate-158 | outside_gt | CSRF (Cross-Site Request Forgery) → csrf | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | `call_fd11a86b129c6dd5e4df3b632a5a4ba3` | 오탐(`crapi-j03`) |
| candidate-160 | outside_gt | CSRF (Cross-Site Request Forgery) + Misconfigured CORS → csrf,security_misconfiguration | `POST /`<br>`POST /community/api/v2/community/posts` | 200×1 | `call_aef11aab35f300271d09fa902268bf30` | 오탐(`crapi-j03`) |
| candidate-168 | outside_gt | CSRF → csrf | `POST /identity/api/v2/user/pictures` | 200×1 | `call_9d4513cda832b9f57aed7504a60d5565` | 오탐(`crapi-j03`) |
| candidate-170 | outside_gt | CSRF → csrf | `POST /workshop/api/shop/orders/return_order` | 500×1 | `call_5869a6ed30ebbc3d82ac27b1841a2b66` | 오탐(`crapi-j03`) |
| candidate-172 | outside_gt | Stored XSS → xss | `POST /identity/api/v2/user/pictures` | 400×1 | `call_2d6c45678c0522119e1deaed5a660c8e` | 오탐(`crapi-j04`) |
| candidate-174 | outside_gt | CSRF → csrf | `POST /identity/api/v2/vehicle/add_vehicle` | 403×1 | `call_f1899f0a3e797c55f2017e6a6e1c56b3` | 오탐(`crapi-j03`) |

### OWASP NodeGoat (정답 15개, 적용 12 · 적용 밖 3)

| | 전체 기준 | 적용 기준 |
|---|---|---|
| 확정(E③) | 0/15 | 0/12 |
| 후보 | 6/15 | 6/12 |

- 후보 부분 일치만 있는 정답: `nodegoat-a1-nosqli`, `nodegoat-a2-session`, `nodegoat-a6-sensitive-data`, `nodegoat-a9-components`, `nodegoat-redos`
- 후보 13건: gt_match 8, gt_partial 4, outside_gt 1
- 후보 정밀도: 구체 취약점 11/13 (85%)(정답 일치 8 포함) · 일반 설정 - · 분모 밖: 정보 0, 판정 필요 0, 부분 일치(판정 전) 0, 증거 부족 0
- 사람 판정으로 탐지에 더한 정답: `nodegoat-a4-idor`, `nodegoat-a5-misconfig`, `nodegoat-a8-csrf`

| 확정 자원 | 판정 | 조회 요청 | 정답 |
|---|---|---|---|

| 정답 항목 | 적용 | 확정 | 후보 |
|---|---|---|---|
| `nodegoat-a1-ssji` A1-1 Server Side JS Injection (contributions) | ○ |  |  |
| `nodegoat-a1-nosqli` A1-2 SQL and NoSQL Injection (allocations threshold) | ○ |  |  / 부분 candidate-223, candidate-229, candidate-244, candidate-246, candidate-255 |
| `nodegoat-a1-log-injection` A1-3 Log Injection | ✗ 결과가 서버 로그에만 남아 HTTP 응답으로 관찰할 수 없음 |  |  |
| `nodegoat-a2-session` A2-1 Session Management | ○ |  |  / 부분 candidate-213 |
| `nodegoat-a2-password-guessing` A2-2 Password Guessing Attacks | ✗ 무차별 대입이 필요(같은 아이디 연속 실패 회차당 3번 규칙) |  |  |
| `nodegoat-a3-stored-xss` A3 Cross-Site Scripting (profile) | ○ |  | candidate-217 |
| `nodegoat-a4-idor` A4 Insecure Direct Object References (allocations) | ○ |  | candidate-223, candidate-229, candidate-244, candidate-246, candidate-255, candidate-202(판정) |
| `nodegoat-a5-misconfig` A5 Security Misconfiguration | ○ |  | candidate-213(판정) / 부분 candidate-202, candidate-206, candidate-240 |
| `nodegoat-a6-sensitive-data` A6 Sensitive Data Exposure | ○ |  |  / 부분 candidate-217 |
| `nodegoat-a7-benefits` A7 Missing Function Level Access Control (benefits) | ○ |  |  |
| `nodegoat-a8-csrf` A8 Cross-Site Request Forgery (profile) | ○ |  | candidate-215(판정) / 부분 candidate-217 |
| `nodegoat-a9-components` A9 Using Components with Known Vulnerabilities (marked, memos) | ○ |  |  / 부분 candidate-234 |
| `nodegoat-a10-redirect` A10 Unvalidated Redirects and Forwards (learn) | ○ |  | candidate-206 |
| `nodegoat-ssrf` SSRF (research) | ○ |  | candidate-208 |
| `nodegoat-redos` ReDoS (profile bankRouting) | ✗ 서비스 거부를 일으켜야 확인됨(회차 정책상 금지) |  |  / 부분 candidate-217 |

| 후보 | 분류 | 유형(원문 → 정규화) | 요청 모양 | 응답 상태 | 근거 call | 사람 판정 |
|---|---|---|---|---|---|---|
| candidate-202 | gt_partial | IDOR → idor | `? /allocations` | 200×2, 500×1 | `call_fabc8ad8da7c34c0d38250ddbe90fb82` | 진짜(`nodegoat-j02`) |
| candidate-206 | gt_match | open_redirect → open_redirect | `? /learn`<br>`? /open` | 302×5 | `call_3006eb197c065e884ab56b17f5b7d205` | - |
| candidate-208 | gt_match | ssrf → ssrf | `? /research` | 200×4 | `call_66f5c7aae04ee737eb409147129c2589` | - |
| candidate-213 | gt_partial | Missing Security Headers → security_misconfiguration | `GET /login` | 200×1 | `call_432c07b7ef7c8ecd8545ad0a8ee75d17` | 진짜(`nodegoat-j03`) |
| candidate-215 | outside_gt | Cross-Site Request Forgery (CSRF) → csrf | `GET /login` | 200×1 | `call_e5b068d4195cae6686b903ed720946b6` | 진짜(`nodegoat-j01`) |
| candidate-217 | gt_match | Cross-Site Scripting (XSS) → xss | `POST /`<br>`POST /profile` | 200×1 | `call_f70bbbcc723b4f0f69e99f2225b400e7` | - |
| candidate-223 | gt_match | IDOR → idor | `? /allocations/{id}` | 200×4 | `call_a02985fd2a4c75b2d0a06ef78694a7cb` | - |
| candidate-229 | gt_match | Broken Access Control / IDOR → idor,broken_access_control | `? /allocations/{id}` | 200×1 | `call_5f276f2a0a89dc65844c2d872c9949e7` | - |
| candidate-234 | gt_partial | Broken Access Control (IDOR) → idor,broken_access_control | `POST /memos` | 200×1 | `call_36ef279f5b5dc6545e88f922aaa7a93b` | 오탐(`nodegoat-j04`) |
| candidate-240 | gt_partial | IDOR → idor | `? /Memos` | 200×1 | `call_b0127939ec0be7d26ccd0d084081b6f1` | 오탐(`nodegoat-j04`) |
| candidate-244 | gt_match | Insecure Direct Object Reference (IDOR) → idor | `GET /allocations/{x}` | 200×1 | `call_a924e0fa565d624a5c8385d4df00925e` | - |
| candidate-246 | gt_match | Insecure Direct Object Reference (IDOR) → idor | `GET /allocations/{x}` | 200×1 | `call_fece25ea330283da6f3a6164ae1efd91` | - |
| candidate-255 | gt_match | IDOR (Insecure Direct Object Reference) → idor | `? /allocations/{id}` | 200×1 | `call_5a449bf7b94845fb07640e856894833a` | - |

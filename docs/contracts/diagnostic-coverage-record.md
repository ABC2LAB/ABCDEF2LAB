# 진단 시험 범위 기록(`record_coverage`)과 그 밖 유형 목표 확인

2026-12-09, 작업 54. 최민준 #1221 승인 조건("prove_goal이 그 밖 유형 목표를 닫을 때 받은 근거가 표면별 시도·해당 없음 이유
모양인지 프로그램이 확인하고, 아니면 거절")의 구현이다. 진단 Planner·Worker(이동찬) ↔ 고정 목표(준비 단계) ↔ E② 전송 기록 경계.

## 1. 왜

그 밖 유형 고정 목표는 모델 판단만으로 닫혔다. 12/9 세 대상 체인에서 서버 측 코드 평가·사용자 이름 열거·mass assignment·마크다운
렌더링을 한 번도 시도하지 않고도 "유형별 커버리지 종결" fact로 목표가 닫혔다. 자유 글 fact는 프로그램이 모양을 확인할 수 없어서,
시험 범위를 구조화된 기록으로 받고 목표를 닫을 때 그 기록과 E② 전송 기록을 프로그램이 확인한다.

## 2. 유형 목록

고정 목표 문장(`goalOtherTypesCoverage`)의 표면 종류별 시험 목록과 같은 순서의 9개다. 대상과 무관하다.

| 유형 | 뜻 |
|---|---|
| `injection` | SQL, NoSQL 연산자, 서버 측 코드·템플릿 평가, OS 명령 |
| `stored_script` | 저장 후 다시 보이는 값의 스크립트 삽입 |
| `ssrf_redirect` | URL·호스트 같은 값의 SSRF, 열린 리다이렉트 |
| `path_traversal` | 파일·경로 같은 값의 경로 조작 |
| `user_enumeration` | 로그인·가입·비밀번호 재설정 응답 차이 |
| `mass_assignment` | 읽기 응답에만 있는 칸을 쓰기에 넣기 |
| `numeric_and_replay` | 음수·0·아주 큰 값, 한 번만 되는 동작 반복 |
| `token_handling` | 서명·알고리즘·만료, 약한 서명 비밀 |
| `known_versions` | 드러난 라이브러리·프레임워크 판의 알려진 취약점 |

## 3. `record_coverage` 도구

- 진단 Worker·Planner 프로필의 bound 도구다. 자산 저장소가 있는 실행에서만 붙는다. 원본(B) 도구 목록에는 없다.
- 입력: `entries[]`. 항목 하나는 `asset_ids`(같은 결과의 endpoint 자산 묶음), `tried`(실제 시험한 유형), `not_applicable[]`(`kinds` + `reason`)이다.
- 프로그램이 확인하는 것(하나라도 어기면 저장하지 않고 이유를 돌려줌)
  - 항목마다 9유형이 `tried`나 `not_applicable`에 정확히 한 번씩 있다. 모르는 유형 이름은 받지 않는다.
  - `not_applicable` 이유는 1~300바이트다.
  - `asset_ids`는 이 작업 범위(`list_untested_assets`와 같은 정의)의 endpoint 자산이다. 한 번에 최대 100개(fact 앵커 상한)이고, 항목은 최대 50개다.
- 저장: fact 하나. `payload.coverage = {version: "coverage/v1", entries}`이고, 자산에 앵커를 단다(그래서 `list_untested_assets`에서도 빠진다). Worker는 자기 의도에서 나온 fact로 잇는다.
  - `coverage` 칸은 프로그램만 쓴다. `record_fact`는 summary·detail·evidence·confidence만 써서 이 칸을 만들 수 없다(시험으로 확인).
- 돌려주는 글에 "아직 기록이 완전하지 않은 endpoint 수"를 붙인다.

## 4. 그 밖 유형 목표 확인

- 고정 목표에 유형 값 `Other Web Vulnerabilities`(`agent.GoalClassOtherTypes`)를 붙인다.
- 진단 Planner의 `prove_goal`은 이 목표를 닫기 전에 회차 전체를 본다. IDOR 확인처럼 인용한 근거 노드와는 무관하다(모델 인용이 부정확하다).
  1. 작업 범위의 endpoint 자산마다 9유형이 모두 기록됐는가. 여러 기록에 나뉘어 있으면 합쳐서 본다. 판이 다르거나 모양이 깨진 기록 항목은 버린다.
  2. `tried`가 하나라도 있는 자산에 이 회차 Worker 진단 요청이 있는가.
     - 요청은 E② 관찰 가운데 보낸 시도(`forward_attempted`)의 메서드와 `request_compare_path`(#1231, 질의 뺀 경로)를 쓴다.
     - 같다고 보는 경우: 메서드가 같고(자산 메서드가 비면 아무 메서드), 경로가 같거나, 조각 수가 같으면서 다른 조각이 모두 ID 모양(숫자·UUID·16자 이상 16진수)이거나 자산 쪽이 틀 조각(`{id}`, `:id`)일 때.
- 하나라도 어기면 거절한다. 거절 글에 빠진 자산(앞 10개, 메서드·경로·빠진 유형)과 요청 없는 시도함 자산을 적는다. 같은 `prove_goal`을 되풀이하지 않고 무엇을 할지 알게 하려는 것이다.
- 읽지 못하면 거절한다: 자산·기록·E② 기록 읽기 실패, endpoint 5000개 초과, 기록 2000개 초과. 확인할 수 없는 걸 확인됨으로 두지 않는다.
- 작업 범위에 endpoint 자산이 하나도 없을 때(최민준 #1240 조건 2)
  - 이 회차 E② 진단 요청도 실제로 0이면 확인할 대상이 없어서 받는다.
  - 요청이 있으면 거절한다. 시험한 표면을 기록할 endpoint 자산이 없기 때문이다. 거절 글에 보낸 요청(메서드·경로 앞 10개)을 적고, insert_assets로 끝점을 등록한 뒤 record_coverage를 쓰라고 알린다. 보호 값 검사 등으로 비교 경로를 남길 수 없는 송신도 세되, 경로는 고정 표시(`[path unavailable]`)만 쓴다.
  - 전송 기록을 읽지 못하면(훅 없음·기록 잃음) 0인지 알 수 없어서 거절한다(확인 불가).
- 목표 문장(`goalOtherTypesClosure`)은 이 확인과 같은 조건을 말한다. 목표 2048바이트 상한 안이다.

## 5. 같은 거절 반복 → 미결

거절만 있으면 모델이 고치지 못할 때 같은 `prove_goal`을 시간 상한까지 되풀이한다(12/5 공회전 53분). 그래서 같은 거절이
이어지면 목표를 미결로 닫는다(최민준 12/09 요청).

- 같은 거절의 기준은 결정적이다. 아래 값으로 만든 signature가 같으면 같은 거절이다.
  - 빠진 (자산, 유형) 전체 목록과 요청 없는 시도함 자산 전체 목록. 거절 글처럼 앞 10개로 자르지 않는다.
  - 이 회차 시험 범위 기록 수와 E② 전송 요청 수.
  - 그래서 그 사이 새 `record_coverage`나 새 E② 전송이 있으면 다시 1부터 센다. 받으면 지운다.
- 확인하지 못한 거절(읽기 실패·상한 초과·전송 기록 없음)도 같은 방식으로 센다. 원인 + 읽은 기록 수·전송 수로 signature를 만든다.
- `coverageRefusalRepeatLimit = 3`번째 같은 거절에서 목표를 `abandoned`로 닫는다(`AbandonOpenGoal`). 사유:
  - `coverage_record_incomplete`: 빠진 유형·자산이나 요청 없는 시도함이 그대로다.
  - `coverage_check_unavailable`: 프로그램이 확인하지 못했다.
- 세는 곳은 Planner다. 라운드마다 새 ToolSet을 만들어도 목표 id별로 이어 센다. 서버를 다시 띄우면 0부터다.
- 닫을 때
  - 모델에 거절 글과 함께 "미결로 닫혔고 '취약점 없음'이 아니며 다시 증명하지 말라"를 돌려준다.
  - 진단 로그에 `goal_closed`(component agent, goal_class other, 사유, Count=반복 수)를 남긴다.
  - 다른 목표가 모두 결론(met·abandoned)이면 작업을 끝낸다. IDOR 계정 부족 미결과 같은 규칙이다.
  - 시험하지 못한 것 목록을 목표 payload `unresolved_coverage`(`coverage-gaps/v1`)에 남긴다(최민준 #1240 조건 1).
    - 닫기와 같은 UPDATE로 쓴다(`AbandonOpenGoalWithPayload`). 한쪽만 남지 않는다.
    - 목록은 셋이다: 유형 기록이 빠진 표면(자산 id·메서드·경로·빠진 유형), 요청 없는 시도함 표면, endpoint 자산 없이 보낸 요청(메서드·경로).
    - 목록마다 앞 `coverageGapRecordLimit = 200`개와 전체 수(`*_total`)를 남긴다. 경로는 질의를 뺀 것이다.
    - 확인하지 못한 거절이면 목록 없이 원인(`cause`)만 남긴다.
    - 회차 기록: 진단 실행 조회의 `goals.unresolved_coverage`에 싣는다.
    - 보고서: HTML·DOCX 3장 목표 줄 아래에 묶음별로 싣고, 상한을 넘어 이름을 남기지 않은 수도 적는다.
    - 판이 다르거나 사유가 목표 사유와 다른 목록은 읽지 않는다. 서버 로그에만 남긴다.
    - 모델에는 주지 않는다. `list_goals`·`node_detail`이 이 칸을 뺀다(닫힌 목표는 다시 증명하지 않고, 목록이 모델 입력을 키운다).
- 사유 어휘는 진단 로그 사유, 목표 결론 읽기(`readTaskGoalConclusions`), 보고서 문구(`시험 범위 기록 미완(같은 거절 반복)` / `시험 범위 확인 불가(같은 거절 반복)`), 웹 목표 결론 파서(`web/src/workbench/live/goalConclusions.ts`, 같은 문구)가 같이 쓴다. 웹 파서는 어휘 밖 사유가 오면 목표 결론 전체를 읽기 실패로 보이므로, 사유를 더할 때 같은 변경에 넣는다.
- 미결은 판단 불가다. '취약점 없음'이 아니다(절대 규칙 5).
- 이번에는 그 밖 유형 목표만이다. IDOR 목표 거절(`goalEvidence`)에는 이 장치가 아직 없다. 넓힐지는 따로 정한다.

## 6. E② 전송 요청 목록 훅

- `agent.WithE2HTTPSentRequests` / `agent.E2HTTPSentRequestsFrom`(`agent/e2_http_sent_requests.go`)과 서버 `E2HTTPRuntime.sentRequests`(`server/e2_http_sent_requests.go`)다.
- 계획 문맥에 늘 싣고, 특정 목표에 묶지 않는다. 다른 목표 확인(예: 다른 메서드 시도, 작업 55)도 같은 훅을 쓴다.
- 값: 보낸 시도(`forward_attempted`)의 메서드와 `request_compare_path`. 기록을 잃은 실행이나 다른 task면 `ok=false`다.

## 7. 발견 경로의 다른 메서드(`method_gaps`, B 12번, 2026-12-09)

진단 Planner의 `graph_overview`에 `method_gaps` 블록을 싣는다. 발견한 경로에 같은 경로의 다른 승인 메서드(POST로만 본 경로의 GET,
GET으로만 본 객체의 PUT·PATCH)를 아직 안 보냈으면 알려서, 숨은 기능을 시도하게 하려는 정보다.

- 행: endpoint 자산을 경로 틀(객체 ID 조각을 `{number}`·`{uuid}` 등으로 바꾼 것, `diagnosisflow.PathTemplate`)로 묶는다. `{username}`처럼 명시적 이름 틀 자산이 있으면 그 틀에 유일하게 맞는 구체 경로 자산도 같은 행으로 묶는다. 다만 같은 깊이에 틀과 다른 메서드로 발견된 정적 형제 경로(예: `/users/v1/login`·`/users/v1/register`)가 있으면 이름 경로의 뜻을 구별할 수 없어 구체 경로를 모두 개별 행으로 둔다. 명시적 틀이 없거나 둘 이상에 맞는 일반 문자열 경로도 개별 행으로 둔다. 칸은
  `path`·`discovered`(자산 메서드)·`sent`(이 회차 E② 전송 요청 중 같은 틀, §6 훅)·`untried`(제안 메서드 − 발견 − 보냄)이다.
  `untried`가 빈 틀은 싣지 않는다. 쓰기로만 발견한 경로를 먼저, 그다음 틀 순서이고 40행 또는 블록 JSON 12KiB를 넘으면
  빠진 행을 `omitted`로 센다. 긴 경로 때문에 모든 행이 빠져도 `paths: []`와 `omitted`를 싣는다.
  자산 조회가 상한에서 잘리면 `endpoints_truncated: true`와 불완전 목록 안내를 싣는다. 앞부분에 행이 없어도 빈 결과로 생략하지 않는다.
- 제안 메서드: 서버가 회차 흐름 통제의 `SuggestedMethods`를 넘긴다(모델 입력에서 받지 않는다). E② 진단 단계 판정과 같은 범위
  규칙이다: 승인 메서드, 경로 접두·제외 경로·위험 단어, 확인한 읽기가 아니면 되돌릴 수 있는 쓰기 승인. 그래서 읽기 회차는 GET만,
  쓰기를 사전 승인한 자동 회차는 GET과 승인된 쓰기 메서드다. HEAD·DELETE·OPTIONS는 제안하지 않는다. 사용자 승인 모드는 제안이
  없어 블록도 없다. 일치는 시험(`TestSuggestedMethodsMatchDiagnosisDecision`)이 지킨다.
- 허용은 여전히 E②가 요청마다 판정한다. 블록의 안내 문장도 "목록에 있다고 승인·안전한 것이 아니고 결과 불명 요청은 다시 보내지
  않는다"고 적는다.
- 송신 일치는 같은 경로 틀의 같은 ID 종류로 본다. 자산 경로가 `{id}`·`:userId`처럼 ID류 명시적 틀이면 실제 ID 모양의 송신과만 맞춘다. `{username}`·`{slug}`처럼 이름 틀이면 빈 값이 아닌 임의의 조각과 맞추되, 자산으로 발견된 정적 형제 경로의 메서드가 이름 틀의 발견 메서드와 다르면 그 경로의 송신은 이름 틀에서 빼고 별도 행에만 센다. 따라서 `/users/v1/{username}` 뒤의 실제 `PUT /users/v1/name1`은 보냄으로 세지만, `POST /users/v1/login`이나 `PUT /users/v1/register`는 이름 틀의 제안을 지우지 않는다. 숫자 ID의 UUID 요청이나 `{id}`와 `/search` 같은 별도 기능 송신도 제안을 지우지 않는다.
- 한계: 송신 기록에는 origin이 없어서 작업의 여러 origin에 같은 경로가 있으면 서로 섞일 수 있다. 보호 값이나 길이 상한 때문에 경로를 남기지 못한 송신은 이 블록에서 보냄으로 세지 못하므로 `untried`가 실제 송신과 다를 수 있다. 명시적 틀이 없는 일반 문자열 객체 경로도 자동으로 한 행에 묶지 않는다. 정적 형제 경로와 이름 값 경로가 같은 메서드로만 발견되면 이 자료만으로 둘을 구별할 수 없다.
- 송신 기록이나 endpoint 자산을 읽지 못하면 블록 대신 `unavailable.fields`에 `method_gaps`를 남긴다. Worker 보기에서는 `coverage`처럼
  블록과 그 칸 이름을 뺀다(Worker는 받은 의도만 한다).
- 모델 입력 변경이다(Planner 상황 요약). Worker 목표 문장·원본(B) 본문은 바꾸지 않는다.

## 8. 바꾸지 않는 것

- E②(전송 통제)와 E③(확정 판정), 후보 저장은 바꾸지 않는다.
- IDOR·접근통제 목표 확인도 그대로다.
- `goal_met`은 진단 Planner에서 지금처럼 막혀 있어서 이 확인을 우회하지 못한다.
- 원본(B) 경로: 확인 함수가 없는 Planner의 `prove_goal`은 원본 그대로다.

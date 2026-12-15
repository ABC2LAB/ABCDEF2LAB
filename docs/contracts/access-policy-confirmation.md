# 후보별 접근통제 정책 확인 계약 (access-policy/v1, 초안)

상태: **초안(이동찬 작성, 최민준·이경준 리뷰 요청)**. 접근통제 후보(BOLA·IDOR·BFLA)를 판단하는 데 필요한 **정상 권한 정책만** 운영자에게 묻고,
답을 대상 단위 정책으로 저장·재사용하는 경계를 정한다. E②(전송 통제)·E③(판정) 규칙, 선택 후보 검증(`selected/llm-v1`)의 업무 답변,
정책 선언(`e3-product-declaration/v1`)은 바꾸지 않는다. **정책 답변은 송신 승인이 아니고 취약점 확정도 아니다.**

> **2026-12-15**: 선언 화면을 없앴다. 후속 검토의 기술 정보는 선언 대신 후보별 **검토 명세**([selected-access-review](selected-access-review.md) §4-3)가
> 정한다 — 모델이 원래 회차 저장 응답을 보고 제안하고 프로그램이 같은 저장 응답과 대조해 받으며, 못 정한 칸은 같은 상자에서 운영자에게 묻는다.
> 이 계약의 정책 질문(§3)은 그대로다. 선언은 화면 없음·이전 호환(API만)이다.

## 1. 왜 따로 두나

- 선택 후보 검증의 `business_answers`는 그 후보의 모델 분석 판본(`analysis_digest`)에 묶인 업무 진술이다. 분석은 운영자가 후보를 고르고
  모델을 한 번 불러야 생긴다. 지시서 §7은 "후보가 생기면 서버가 필요한 정책이 있는지 보고, 없을 때만 자동으로 '정책 확인 필요'를 보이며,
  모델 호출·확정 검토 버튼 없이" 묻고, 같은 정책을 다른 후보·다음 회차가 재사용하기를 요구한다. 그래서 분석에 묶이지 않는 대상 단위 정책
  저장소를 둔다. 기존 `business_answers`는 그대로 두고 정책으로 승격하지 않는다(§8.1 "일반 업무 답변을 검증 없이 E③ 정책 정본으로 승격하지 않음").
- E③ 정책 선언은 수평 확정의 기술 정보(신원 경로·생성 경로·표식 칸·조회 틀)까지 담은 실행 계약이다. 운영자의 "소유자만 볼 수 있다"는
  답은 그중 **정책 부분**만 채운다. 이 계약은 정책 부분만 저장하고, E③ 실행 준비 여부는 따로 표시한다(§6).
  - 정책 답만으로 소유자 칸·조회 기능·소유자 전용 데이터를 추측하지 않는다(지시서 §18 — 원문은 레포에 없다). 선언이 없으면 그 칸들은 검토 명세가
    정하고, 모델 제안은 저장 응답 대조(소유자 칸 값 = 어떤 일반 회원의 저장 신원 값 등)를 통과할 때만 받는다. 대조로 못 정한 칸은 운영자 진술이다.

## 2. 대상 후보와 질문 종류 (결정적)

- 접근통제 후보: `vulnclass`·`verification_claim`·이름(소문자)에 `idor`·`bola`·`object-level`/`object level`·`bfla`·`function-level`/`function level`·
  `access_control`·`broken_access`·`privilege`·`authorization` 중 하나가 있음. 아니면 `not_access_control`(질문 없음).
- 종류: `bfla`·`function-level`·`privilege` → **function**(기능 수준), 그 밖 → **object**(객체 수준). 모델 출력 문구로 종류만 고를 뿐
  정책 답을 짓지 않는다.
- 범위(scope)는 후보의 **원본 관찰**에서 프로그램이 만든다: 후보 `call_ref` → 같은 회차 저장 관찰(`selected/llm-v1`) → 시도 ID →
  화면용 시도 기록의 실제 경로 원문(`exact`일 때만). 경로 틀: 경로 조각 가운데 식별자 모양(10진 수, UUID, 16진 8자 이상, 24자 이상 토큰)만
  `{id}`로 바꾼다. 메서드는 관찰 그대로. 원본 관찰·정확한 경로가 없으면 `observation_unavailable`(질문 대신 '검토 필요'만, 정책 저장 불가).
- 원본 관찰은 호출당 하나다. 그 호출이 요청을 한 건 보냈으면 그 관찰이다. 여러 건 보냈으면 회차 마감이 접근통제 후보(객체 수준, 또는
  아래 '기능 수준 후보'의 경우 기능 수준)의 근거 시도 하나를 고를 수 있을 때만 저장한다(2026-12-07 사용자 결정,
  `candidateverify.SelectedEvidenceAttempts`·`ProjectTrustedSelectedPicked`).
  고른 요청은 늘 후보의 주장 자원과 메서드·실제 경로가 글자 그대로 같은 요청이다. 짝 고르기(아래)를 먼저 보고, 맞는 짝이 없으면
  주장 요청 고르기(2026-12-09, 아래 '짝이 없을 때')로 간다.
  - 실제 경로는 E② 관찰의 `request_path`다. 질의가 붙어 그 칸이 비었으면 질의를 뺀 비교용 경로(`request_compare_path`)로 맞춘다
    (이슈 #1214, 2026-12-10). 시도 지목 칸이 없는 후보에도 같다(`candidateverify.observationPath`).
    - 비교용 경로는 `request_path`와 같은 상한·보호 값 검사를 거친 값이고, 회차 끝 고르기·기록에만 쓴다(모델 입력 아님).
    - 질의가 다른 요청은 경로가 같아도 URL(`request_url_digest`)이 다르다. 그래서 아래 '정확히 하나'·'같은 요청 반복'·'같은 URL만'
      규칙이 서로 다른 객체(예: 같은 경로의 다른 `report_id`)를 한 근거로 묶지 않는다.
    - 왜: 질의 ID 객체(12/8 crAPI 정비 보고서)는 교차 계정 짝이 있어도 `request_path`가 비어 주장과 맞출 수 없었다.
    - 한계: 경로 ID 객체인데 모델이 질의를 덧붙인 요청(12/9 crAPI 주문 모양)은 이제 고를 수 있지만, 후속 검토 준비가 "질의 없이
      다시 읽으면 같은 요청이라고 증명할 수 없다"며 읽기 기반 객체로 묶지 않는다(`readComparableObject`, 쓰기 동의가 없으면
      `write_consent_missing` 대기). 그 갈래는 이 칸으로 풀리지 않는다.
  - 짝 고르기(`evidence_pick: cross_account_pair`): 두 출처가 같은 요청을 가리켜야 한다.
    - 프로그램: E② 교차 계정 짝 기록의 B 쪽 요청([idor-goal-evidence](idor-goal-evidence.md) §2와 같은 규칙,
      `candidateverify.CrossAccountObjectRequests` — URL 값이 다른 계정 트래픽에서 먼저 나왔고, 그 계정도 같은 메서드·URL을
      요청했고, 둘 다 2xx).
    - 후보: 후보가 적은 주장 자원(`claimed_method`·`claimed_path`, `submit_diagnostic_candidate`의 칸). 후보가 어느 요청에 관한
      것인지 모델이 적는 메서드와 실제 경로(값이 채워진 경로 그대로, 자리표시·호스트·질의 없음)다. 스키마에서는 선택 칸이고,
      도구 설명이 객체 수준 후보는 꼭 채우라고 알린다. 주장일 뿐 판정 근거가 아니다.
    - 시도 지목 칸(`claimed_attempt_ref`, 2026-12-10 작업 72): 모델이 근거 호출의 신뢰 결과에서 요청 하나의 `attempt_ref`를 적는다.
      - 그 시도가 호출에 정확히 하나 있으면 후보 도구가 주장 메서드·경로를 그 시도에서 옮긴다.
        - 경로는 `request_path`다. 질의가 붙어 그 칸이 비었으면 모델 입력에서 뺀 질의 뺀 비교용 경로를 도구가 따로 쥐고 있다가 옮긴다.
        - 비교용 경로는 여전히 후보 근거·모델 입력에 싣지 않는다.
        - 모델이 적은 메서드·경로와 다르면 시도 쪽이 맞다고 알린다.
      - 시도를 못 쓰면(호출에 없음, 경로 기록 없음, 보호 값) 적은 메서드·경로를 지금처럼 본다. 후보는 잃지 않는다.
      - 같은 후보를 다시 낼 때 저장된 메서드·경로·시도 참조가 달라지면 기존 후보는 바꾸지 않고 늦은 주장이라고 알린다.
      - DB 후보 검증은 그 시도가 근거 호출의 관찰 하나인지 다시 본다. 메서드는 늘 보고, 경로는 근거에 `request_path`가 있을 때만 본다.
      - 회차 끝 근거 고르기는 지목한 시도만 본다.
        - 그 시도가 E② 짝의 B 쪽 요청이면 짝 고르기다.
        - 아니면 아래 '짝이 없을 때'와 같은 선언 틀·귀속 2xx 조건에서 주장 요청 고르기다.
        - 같은 경로의 URL이 여럿이어도 지목한 시도를 고른다. 어느 객체인지 알기 때문이다.
        - 같은 호출의 다른 짝이나 요청을 빌려 붙이지 않는다.
        - 기능 수준 후보도 지목한 시도로 고르고, 못 고른 까닭(`absent`·`unsuccessful`)도 그 시도 하나로 정한다.
      - 왜: 12/10 3회차에서 주장 경로가 실제 요청과 어긋나거나(추측한 다른 ID), 같은 경로 URL이 여럿이거나, 질의 ID 요청이라 `request_path`가 비어 근거를 못 고른 후보가 있었다.
      - 한계: 호출 하나의 저장 관찰은 여전히 하나다(DB `UNIQUE (task_id, run_ref, call_ref)`). 한 호출을 접근통제 후보 여럿이 근거로 쓰면 지금처럼 고르지 않는다.
    - 요청이 여러 건인 호출을 근거로 한 객체 수준 후보가 이 칸 없이(또는 형식이 틀리게) 오면 저장 전에 **한 번만** 붙잡고 칸을
      채워 다시 내게 한다. 다시 낸 판은 칸이 있든 없든 저장하고, 다시 내지 않으면 Worker가 어떻게 끝나든(정상·상한·취소·오류)
      끝에서 주장 없이 저장한다. 후보는 잃지 않는다. 요청이 한 건인 호출의 후보와 그 밖 유형은 붙잡지 않는다.
    - 진단 로그 `candidate_claim_checked`의 사유 코드(`candidate_claim_` 뒤): 객체 수준 `object_filled`(처음부터 채움)·
      `object_held_{missing|invalid}`(붙잡음)·`object_refilled`(다시 내며 채움)·`object_still_{missing|invalid}`(다시 냈지만
      없음)·`object_unanswered`(다시 내지 않아 끝에 저장)·`object_not_needed`(요청 한 건 호출), 그 밖 유형
      `other_{filled|missing|invalid}`, 이미 저장한 후보를 주장만 바꿔 또 냄 `{object|other}_late`.
    - 종류 칸(`access_kind`, `submit_diagnostic_candidate`의 칸, [결정안 §2](../access-review-followup-decision.md)): 닫힌 값
      `object_level`·`function_level`·`none`이다. 스키마에서는 선택 칸이고 도구 설명이 늘 채우라고 알린다(객체 수준은 "호출은
      되지만 객체가 다른 계정 것", 기능 수준은 "그 역할이 그 기능을 쓰면 안 됨"으로 가른다). 없거나 값이 목록 밖이어도 후보는
      저장한다(칸 없는 후보). **칸에 값이 있으면 그 값이 종류다** — 유형 낱말이나 프로그램 근거로 뒤집지 않는다(`none`이면 유형에 IDOR가 적혀
      있어도 접근통제 후보가 아니다). 칸 없는 후보만 아래의 유형 낱말 규칙을 따른다. 종류만 고르고 정책 답·판정에는 쓰지 않는다.
      후보 저장 도구·회차 마감·정책 확인·후속 검토 선택·보고서 분류가 같은 함수(`candidateverify.CandidateAccessKind`)를 쓴다.
    - 진단 로그 `candidate_access_kind_checked`의 사유 코드(`candidate_access_kind_` 뒤): 후보를 처음 저장할 때 칸 상태
      `object_level`·`function_level`·`none`·`absent`(칸 없음)·`invalid`(목록 밖 값), 회차 마감에서 칸이 기능 수준·그 밖인데 그
      후보가 가리킨 요청에 다른 계정의 값 주인 기록이 있음 `value_owner_mismatch`(종류는 칸 값 그대로, 후보마다 한 번).
    - 이미 저장한 후보를 다시 내면 저장소는 처음 기록을 그대로 돌려준다(주장을 바꿔 내도 바뀌지 않음). 도구 응답은 그 사실을
      알린다("저장된 기록은 바뀌지 않았다"). 그대로 또 낸 경우에는 덧붙이지 않는다. 저장 후 보관된 주장 재조회에 실패하면
      후보 ID는 반환하되 주장 값의 보관 상태는 확인 불가라고 응답하고, 최초 기록은 바꾸지 않는다.
    - 그 후보의 호출에 주장과 메서드·실제 경로(E② 관찰의 `request_path`, 질의가 있으면 `request_compare_path`)가 **글자 그대로 같은** B 쪽 요청이 정확히 하나일 때 그
      시도를 저장한다.
    - 주장과 맞는 B 쪽 요청이 둘 이상이어도, 그 모두가 **같은 요청을 다시 보낸 것**이면 한 요청으로 보고 순번이 가장 앞선 시도를
      저장한다(감독 결정 2026-12-09, E②가 다시 보낸 B 요청에도 처음 판정을 싣는 #1211과 짝). 같은 요청 = 요청 URL digest
      (`request_url_digest`, 경로·질의)·요청 계정·값 주인 계정 집합이 모두 같고 순번이 서로 다름, 호출 관찰이 잘리지 않음. 고른 행은
      `evidence_pick: cross_account_pair_repeat`와 같은 요청 건수(`evidence_group_size`, 2 이상)를 싣는다. URL이 다른 짝(같은
      경로의 다른 객체 포함)은 어느 객체인지 몰라 묶지 않는다.
  - 짝이 없을 때(`evidence_pick: claimed_request`, 2026-12-09): 주장과 같은 B 쪽 짝 요청이 하나도 없고 **주장 경로가 대상의
    유효 선언에 있는 경로 ID 조회 틀(`read.path_template`, `read.id_query` 없음) 가운데 하나에 맞아 객체 ID가 뽑히면**
    (`e3contract.ObjectIDFromPath`, 최민준 리뷰 2026-12-09) — 선언 경로 ID 조회 틀이 하나도 없는 대상은(2026-12-15 선언 화면 제거) 주장 경로의
    관찰 틀(§2 식별자 모양 규칙)에 `{id}`가 정확히 하나일 때 — 그 호출에서 주장과 메서드·실제 경로가 글자 그대로 같고 시험
    계정으로 귀속돼 2xx를 받은 요청(로그인 아님, 전송·응답 완료)을 고른다. 그런 요청이
    여럿이면 모두 같은 URL(메서드·경로·질의, `request_url_digest`)일 때만 가장 앞 시도를 고른다(어느 요청이든 같은 객체). URL이
    둘 이상이거나 귀속 2xx 요청이 없으면 고르지 않는다. 서로 다른 짝 요청이 둘 이상이어서 못 고른 경우도 이리로 오지 않는다.
    - 이 관찰은 소유 근거가 아니다. 후속 검토의 읽기 기반 확정(R1, [selected-access-review](selected-access-review.md) §4-1)이 선언한
      소유자 칸으로 A 응답의 소유자가 A 신원인지 따로 보고, 아니면 판단 불가(`object_ownership_unverified`)로 남긴다. 값 주인 기록이
      없는 관찰은 역할 방향도 선언 그대로다. 그래서 주장이 가리키는 그 요청 자체를 고르는 일은 다른 자원의 결과를 붙이는 일이 아니다.
    - 선언 틀은 회차 시작 때 그 대상의 유효 선언에서 받아 감독자에만 둔다(모델 입력 아님). 선언 틀이 없는 대상·회차는 관찰 틀에
      식별자 모양 조각이 정확히 하나인 주장 경로만 고른다(낱말 ID·고정 경로는 고르지 않음). 객체 경로가 아닌 곳을 주장한 객체 수준
      후보(위조 토큰으로 자기 정보를 읽은 crAPI 후보 49 모양, 고정 경로)는 고르지 않아 아래 `cross_account_reference_absent` 수동 검토로 남는다.
    - #1209와 함께 적용할 때(2026-12-09 결정): 위 규칙으로 귀속 2xx 주장 요청을 원본으로 골랐다면 다른 계정 URL 값 기록이
      없어도 `cross_account_reference_absent`를 붙이지 않는다(후속 검토 R1이 응답 소유자를 따로 확인). 이 수동 검토 사유는
      원본을 고르지 못한 객체 수준 후보의 호출에만 평가한다.
    - 왜: 12/9 세 대상 체인에서 접근통제 객체 후보 22개 중 준비 1개였다. 대부분 두 계정이 같은 객체 URL을 200으로 읽었는데도 값 주인
      기록이 없어(추측한 순번 ID, 회차 밖에서 만든 객체, 세션 없이 먼저 넣어 본 값) 짝이 서지 않아 원본 관찰이 저장되지 않았다.
  - 기능 수준 후보(`evidence_pick: function_claimed_request`, 2026-12-09): 그 호출을 근거로 낸 **객체 수준 후보가 없고 기능 수준
    후보가 정확히 하나**이면, 위 '짝이 없을 때'와 같은 규칙으로 주장 요청을 고른다 — 주장과 메서드·실제 경로가 글자 그대로 같고 시험
    계정으로 귀속돼 2xx를 받은 요청(로그인 아님, 전송·응답 완료), 여럿이면 모두 같은 URL일 때만 가장 앞 시도. 기능은 객체가 아니라
    선언 객체 조회 틀은 묻지 않는다. 호출 관찰이 잘렸으면(보지 못한 요청에 다른 URL이 있을 수 있음) 고르지 않는다.
    - 이 관찰은 "그 계정이 그 기능을 불러 2xx를 받았다"까지만 말한다. 그 역할이 막혀야 하는지는 운영자의 기능 정책(§3)과 후속 검토
      (BFLA D1, 관리자·일반 사용자 진술 계정 비교)가 따로 정하고, 모자라면 대기 사유(`admin_account_missing`·
      `function_path_unsupported` 등)·판단 불가로 남는다. 세션 없이 부른 요청은 귀속이 없어 고르지 않는다.
    - 객체 수준 후보가 있는 호출은 지금처럼 객체 수준 규칙만 본다(그 후보를 못 골라도 기능 수준 후보로 넘기지 않는다, 저장 관찰은 호출당 하나).
    - 고른 행은 그 기능 수준 후보만 원본으로 읽는다(객체 수준 표시의 행은 기능 수준 후보가, 이 표시의 행은 객체 수준 후보가 읽지 않는다).
    - 왜: 12/9 세 대상 체인 기능 수준 후보 5개 중 4개가 요청 여러 건 호출이라 원본이 없어 늘 `observation_unavailable`이었다. 그중
      crAPI 후보 97(일반 회원 세션으로 관리자 계열 기능 조회 200)은 주장과 같은 귀속 200 요청이 호출에 정확히 하나 있었다.
  - 못 고르면 추측하지 않고 지금처럼 저장하지 않는다(`observation_unavailable`): 그 밖 유형 후보, 주장 없음, 주장과 같은 B 쪽
    짝 요청이 둘 이상인데 같은 요청 반복이 아님, 짝도 주장 요청도 없음(선언 틀에 맞지 않음·선언 없음·귀속 2xx 없음·URL 둘 이상), E②가 경로를 기록하지 못한
    요청(보호 값이 든 경로·길이 초과, 비교용 경로 칸이 생기기 전 회차의 질의 요청), 고른 시도의 전송·감사·응답이 안 끝남.
  - 못 고른 까닭 하나는 따로 남긴다(사용자 결정 2026-12-09, crAPI 후보 49): 객체 수준 후보의 그 호출(요청 둘 이상, 관찰이
    잘리지 않음)에서 로그인이 아닌 요청이 하나 이상이고, 그 모두가 **다른 계정 객체를 가리켰다고 볼 근거가 없으면** 회차 끝
    기록의 후보 평가에 `cross_account_reference: absent`를 싣고, 정책 확인 상태는 `cross_account_reference_absent`다.
    근거가 있다고 보는 것(하나라도 있으면 지금처럼 `observation_unavailable`):
    - GET·HEAD가 아닌 요청(본문에 실린 값은 E② 관찰에 없다 — 모르므로 '없음'이라 하지 않는다)
    - 질의 값이 있는 요청(질의 ID 객체일 수 있다)
    - URL(경로 조각·질의 값)에 다른 계정 트래픽에서 먼저 나온 값이 실린 요청(E② `url_value_account_refs`)
    - 계정이 귀속됐는데 E②가 URL 값을 대조하지 못한 요청(보내지 않음, URL 기록 없음)
    - 계정이 귀속되지 않은 요청(세션 없음, 시험 계정으로 풀리지 않는 토큰)은 다른 계정 참조가 될 수 없어 URL 값을 묻지 않는다.
      인증 헤더·쿠키의 토큰 값은 세지 않는다.
    - 한계: 이 사유는 "등록된 시험 계정 세션으로 다른 계정 값을 실은 요청이 없음"까지만 말한다. 세션 없는 요청이나 등록 계정이
      아닌 토큰 요청의 URL에 등록 계정의 객체 값이 실려 있어도 E②가 대조하지 않으므로 이 사유가 붙는다.
    - 이 칸이 생기기 전 회차는 지금처럼 `observation_unavailable`로 남는다.
  - 기능 수준 후보도 못 고른 까닭 두 가지를 따로 남긴다(2026-12-09, 12/9 crAPI 후보 47·106 모양): 위 기능 수준 고르기를 할 수
    있었던 호출(요청 둘 이상, 관찰이 잘리지 않음, 호출 참조 중복 없음, 객체 수준 후보 없음, 기능 수준 후보 정확히 하나, 주장 있음)에서
    근거 시도를 못 고르면 회차 끝 기록의 후보 평가에 `function_claim`을 싣는다. 주장과 같은 요청은 메서드가 같고 E②가 기록한 실제
    경로(`request_path`)나 질의를 뺀 비교용 경로(`request_compare_path`)가 주장 경로와 글자 그대로 같은 요청이다.
    - `absent` → 상태 `function_claim_absent`: 주장 메서드인 요청이 모두 경로를 기록했고 그 어느 것도 주장 경로가 아니다(주장한
      요청이 그 호출에 없음).
    - `unsuccessful` → 상태 `function_claim_unsuccessful`: 주장과 같은 요청이 있고, 그 모두가 등록 시험 계정에 귀속되고 로그인
      시도가 아니며 전송·응답이 끝난 **4xx**다(401·403·404 등 — 그 계정의 거부 응답을 관찰함).
    - 모르면 지금처럼 `observation_unavailable`: 주장 메서드인데 E②가 경로를 기록하지 못한 요청(보내지 않음·보호 값이 든 경로·
      길이 초과)이 있음, 주장과 같은 요청 가운데 로그인 시도·보내지 않은 것·응답이 안 끝난 것·3xx·5xx·계정에 귀속되지 않은
      요청이 하나라도 있음, 주장과 같은 2xx가 있는데 못 고름(귀속 없음·URL 둘 이상 — 성공은 했으므로 위 두 까닭이 아님).
    - 둘 다 정책을 묻지 않고 검증 경로도 열지 않는 수동 검토다(`missing`: `policy_unresolved`, `followup_review_not_available`).
      '오탐'·'취약점 없음'이 아니다: 모델이 주장한 성공 근거가 그 호출 기록에 없다는 것까지만 말한다.
    - `cross_account_reference`와 함께 붙지 않는다(둘이 함께 있으면 기록 손상). 원본 관찰이 있으면 쓰지 않는다. 이 칸이 생기기
      전 회차는 지금처럼 `observation_unavailable`로 남는다.
  - 그 밖 까닭(2026-12-10, 작업 73 A3): 위 두 까닭이 붙지 않은 접근통제 후보(객체·기능 수준)가 요청 여러 건인 호출에서 근거 시도를
    못 고르면, 프로그램이 후보 목록·E② 기록으로 확인한 까닭을 회차 끝 기록의 후보 평가 `preparation_gap`에 싣는다
    (`candidateverify.PreparationGaps`). 3회차 체인에서 기능 수준 후보 6개 중 5개가 까닭 없이 '관찰 없음'으로만 보였다.
    - `call_shared`: 같은 호출을 근거로 낸 접근통제 후보가 여럿이라 저장 관찰(호출당 하나)을 한 후보에 결속하지 못함(객체 수준
      후보 둘 이상, 또는 기능 수준 후보 옆에 객체 수준 후보가 있거나 기능 수준 후보 둘 이상 — 위 고르기가 그 호출을 고르지 않는
      조건 그대로). 관찰이 잘린 호출에도 붙는다(후보 목록만으로 정해진다).
    - `claim_absent`: 주장 메서드·경로와 같은 요청(실제 경로나 질의 뺀 비교용 경로가 글자 그대로 같음)이 그 호출에 없음.
    - `response_failed`: 주장과 같은 요청을 모두 보냈지만 응답을 끝까지 받지 못했거나 5xx였음. 2xx인데 E②가 본문을 보류한
      요청(E② 사유 `withheld`: 크기 상한·보호 값 가림)은 대상이 성공으로 답한 것이라 여기에 넣지 않고 모름으로 둔다(2026-12-11).
      상태 줄을 받은 뒤 본문을 읽다 끊긴 2xx(사유 `unknown`)는 응답을 끝까지 받지 못한 것이라 여기에 넣는다.
    - `account_unattributed`: 주장과 같은 요청이 2xx를 받았지만 그 어느 것도 등록 시험 계정 세션에 귀속되지 않음.
    - 시도를 지목한 후보(`claimed_attempt_ref`)는 그 시도 하나만 본다. 지목이 그 호출 기록과 어긋나면 모른다.
    - 모르면 붙이지 않고 지금처럼 `observation_unavailable`만 남는다: 호출 공유가 아니면서 관찰이 잘림, 주장 메서드인데 경로를 기록하지
      못한 요청이 있음, 주장과 같은 요청에 로그인 시도·귀속된 2xx가 있음(고르지 못한 까닭이 선언 틀·URL 여럿·짝 여럿 등 다른 곳),
      보내지 않은 요청만 있거나 3xx·4xx와 실패가 섞임, 주장과 같은 요청에 E②가 본문을 보류한(사유 `withheld`) 2xx가 있음.
    - `cross_account_reference`·`function_claim`과 함께 붙지 않는다(함께 있으면 기록 손상, 그 둘이 먼저). 원본 관찰이 있으면 쓰지 않는다.
    - 상태·질문·준비 조건은 바꾸지 않는다. 조회 API는 상태가 `observation_unavailable`이고 원본 관찰이 없을 때만 `observation_gap`으로
      그 값을 함께 준다. '오탐'·'취약점 없음'이 아니다: 근거 요청을 왜 못 정했는지까지만 말한다.
  - 짝 기록만으로 고르지 않는다: 한 호출이 자원 X·Y를 읽고 짝이 X에만 있는데 후보가 Y를 말하면 X의 결과가 Y 후보에 붙는다(Y는
    Y 자기 요청을 주장 요청으로 고를 수 있다). 주장과 글자 그대로 같은 요청이 없으면 주장만으로 고르지 않는다.
  - 고른 관찰은 후보 하나에 결속한다. 같은 호출을 근거로 낸 객체 수준 후보가 둘 이상이면 저장하지 않는다(저장 관찰은 호출당
    하나). 고른 행은 `evidence_pick`(`cross_account_pair`, `cross_account_pair_repeat`, `claimed_request`, `function_claimed_request`)과 결속된 후보(`evidence_candidate_id`)를 싣고 그 후보만
    원본으로 읽는다(같은 호출의 다른 후보는 유형이 같아도 물려받지 않음). Host 증빙은 고른 시도의 것일 때만 싣는다. `llm/v1` 후속 검증은
    고른 행을 원본·독립 재현으로 쓰지 않는다(요청 한 건 호출만, 지금과 같음).
  - 같은 호출 참조의 결과가 둘 이상이면 어느 결과가 원본인지 모호해 그 회차의 저장 관찰을 비운다.
- 관찰 문맥: 그 요청을 실은 계정 라벨·결속 역할(재확인 필요 포함)·응답 코드. 화면이 "실제 관찰"로 질문보다 먼저 보인다.

## 3. 질문과 선택지 (프로그램 고정 문구)

- object: "이 `{METHOD} {template}` 객체는 정상적으로 누가 볼 수 있어야 하나요?"
  `owner_only`(주문 소유자만) · `same_org`(같은 조직 사용자도) · `delegated`(지정 관리자·위임받은 사용자도) · `public`(누구나) · `other`(다른 정책) · `unknown`(잘 모르겠어요)
- function: "이 `{METHOD} {template}` 기능을 정상적으로 쓸 수 있는 사용자는 누구인가요?"
  `admin_only` · `role_specific`(특정 역할의 일반 사용자도) · `any_authenticated`(로그인한 모든 사용자) · `public` · `other` · `unknown`
- 선택 사항 `note`(500자 이하, 운영자 원문, 가리지 않음). 운영자에게 취약점인지 묻지 않는다. LLM은 질문·답을 만들지 않는다(이 판).

## 4. 저장 (대상 단위 저널 `access-policies/`, 준비 서비스)

줄 하나 = 정책 판 하나: `id`, `target_id`, `target_revision`(그때 대상 승인 판), `kind`, `method`, `path_template`, `choice`, `note`,
`read_only`(기능 수준만, 운영자의 조회 전용 진술 — 참일 때만 칸이 있어 기존 판 digest 불변), `data_path`(기능 수준만, 운영자가 원본 응답 구조에서
고른 관리자 전용 데이터 위치 — 고를 때만 칸이 있어 기존 판 digest 불변, [selected-access-review](selected-access-review.md) §5 R4), `structured`(§5), `stated_by`·`stated_at`, `supersedes`(앞 판 id 또는 빈 값), `source{task, candidate_id, evidence_digest, call_ref}`,
`digest`(이 칸들 정본 바이트 SHA-256). 원본 질문 문구는 `kind`·`method`·`path_template`로 다시 만들 수 있어 따로 두지 않는다.

- **지금 정책**: 같은 대상·판·종류·메서드·경로 틀의 마지막 판. 대상 판이 바뀌거나(재승인·철회) 승인이 만료되면 무효(질문이 다시 뜬다).
- **충돌**: 지금 정책과 다른 답을 넣으려면 요청에 `supersedes`(지금 판 id)를 실어야 한다. 없으면 `409 access_policy_conflict`(조용히 덮지 않음).
  같은 답 재전송은 그대로 200(멱등). 판 이력은 저널에 남는다.
- **소급 금지**: 정책을 바꿔도 끝난 회차의 동결 정책·판정·보고서는 바꾸지 않는다(이 저장소는 E③ 동결본과 다른 파일이다).
- `unknown`도 한 판으로 남긴다(누가·언제 모른다고 했는지). 이 판은 정책이 아니므로 재사용해도 질문을 닫지 않는다 — 화면은 '정책 미확인(취약 의심 유지)'.

## 5. 구조화 정책과 판정 연결

| kind·choice | structured | 판정에 쓰는 뜻 |
|---|---|---|
| object·owner_only | `expected_access=owner_only, sharing=resolved_none` | 다른 같은 등급 사용자의 조회는 정책 위반 후보(수평 E③ 정책 부분 충족) |
| object·same_org / delegated | `expected_access=shared_scope, sharing=unresolved` | 조직·위임 범위가 정해지지 않아 확정 불가(§7.3 "범위 확인") — 이 판은 범위를 더 묻지 않고 `unresolved`로 둔다 |
| object·public | `expected_access=public` | 교차 조회는 정상 — BOLA로 확정하지 않음 |
| function·admin_only | `member_access=deny, exception=resolved_none` | BFLA 판정기 정책 (a) 입력 |
| function·any_authenticated / public | `member_access=allow` | 정상 허용 — BFLA 아님 |
| function·role_specific | `member_access=unknown` | 역할 범위 미정 — 확정 불가 |
| 모든·other / unknown | `expected_access=unknown` / `member_access=unknown` | 정책 미확인 |

## 6. 후보 상태 (API·화면)

`GET /api/tasks/{task}/candidates/{candidate}/access-policy`(관리 중계 허용 경로, 준비 서비스가 작업 결속 확인 뒤 처리, 형식
`jindo.candidate-access-policy/v1`) → `status`:
`not_access_control` · `observation_unavailable` · `cross_account_reference_absent`(객체 수준인데 다른 계정 참조 근거 없음 — 질문 없이 수동 검토, 위 근거 시도 고르기 참고) ·
`function_claim_absent`·`function_claim_unsuccessful`(기능 수준인데 주장한 요청이 없음·있지만 2xx 없음 — 질문 없이 수동 검토, 위 근거 시도 고르기 참고) ·
`outside_read_scope`(원본 관찰이 조회(GET)가 아님 — 객체·기능 수준 후속 검토 모두 조회만 비교해 정책을 답해도 열리지 않으므로 질문 없이 수동 검토, 관찰은 싣고 범위가 없어 `POST`는 `409 access_policy_not_applicable`, `missing`은 `followup_read_only` 하나, #1190) · `policy_needed`(질문 표시) · `policy_unknown`(운영자가 모름 — 취약 의심 유지) ·
`policy_available`(정책 재사용 또는 답변됨, `policy{id, digest, choice, structured, stated_by, stated_at, reused}`).
함께: `observation{method, path, template, account_label, account_role, role_reconfirm_required, status_code}`, `observation_gap`(관찰 없음일 때 못 고른 까닭, 위 그 밖 까닭 참고, 모르면 없음), `question`(policy_needed·unknown일 때),
`verification_ready` + `missing[]`. 객체 수준 후보의 `missing`은 정책 사유(`policy_unresolved`)·요청 계정 역할(`account_role_unconfirmed`, 표시만)과
사용자 선택형 후속 검토의 대기 사유([selected-access-review](selected-access-review.md) §2: `policy_not_owner_only`·`policy_conflict`·
`review_spec_needed`·`declaration_type_unmatched`·`accounts_unconfirmed`·`write_consent_missing`·`target_not_approved`·
`anonymous_open_policy_needed`)이고, 정책·대기 사유가
없으면 `verification_ready: true`다(송신 승인 아님). 기능 수준(BFLA) 후보의 대기 사유는 `function_not_read_only`·`policy_not_admin_only`·
`admin_account_missing`·`function_path_unsupported`·`function_data_path_unobserved`·`review_spec_needed`·`accounts_unconfirmed`·`target_not_approved`이다([selected-access-review](selected-access-review.md) §5).
`declaration_missing`은 2026-12-15부터 내지 않는다(선언이 없으면 검토 명세 경로).
조회 응답은 객체·기능 수준 후보에 `review_spec`(검토 명세, [selected-access-review](selected-access-review.md) §4-3)을 함께 낸다:
`status`(`declaration` 선언 경로 · `proposing` 모델 제안 중 · `needs_answer` 운영자 답 필요 · `ready` 다 참), `identity{path, subject_id_path, origin}`·
`object{read_path_template, id_query, owner_path, owner_only_fields, origin}`(지금 고른 칸, `origin` = `model_checked`·`operator`·`operator_reused`),
`proposal{state, identity, object, rejected[]}`(모델 제안과 대조 결과 코드), `questions[{field, text}]`(`field` = `identity`·`object`),
`choices{identity_paths[], fields[]}`(원래 회차 신원 후보 경로·원본 응답 칸 경로, 값 없음). 운영자 답은
`POST /api/tasks/{task}/candidates/{candidate}/access-review-spec` `{"evidence_digest","identity"?:{path,subject_id_path},"object"?:{read_path_template?,id_query?,owner_path,owner_only_fields}}`
→ 저장 후 정책 조회와 같은 모양(근거 digest가 다르면 `409 candidate_evidence_changed`, 선언 경로·접근통제 아님·관찰 없음이면 `409 access_review_spec_not_applicable`,
모양·범위·원본 응답에 없는 칸이면 `400 invalid_access_review_spec`). 조회·답변은 대상 송신이 없고, 답변은 송신 승인이 아니다.
기능 수준 후보는 `data_paths[]`(원본 응답 구조에서 프로그램이 고른 관리자 전용 데이터 위치 후보, 값 없음)를 함께 내고, 정책 판에 위치가 있으면 `policy.data_path`로 보인다.
`followup_review_not_available`은 원본 관찰을 찾지 못한 후보에만 남는다. `followup_read_only`는 `outside_read_scope` 후보에만 남는다.
정책 저널에 답이 없어도 지금 선언의 맞는 종류가 `owner_only`면 그 확인을 재사용해 `policy_available`(정책 ID `decl-…`, `reused: true`)로 보인다.
`POST` 같은 경로 `{"evidence_digest","choice","note"?,"read_only"?,"data_path"?,"supersedes"?}` → 저장 후 같은 모양(`read_only`·`data_path`는 기능 수준만, 객체 수준이면 400.
`data_path`가 그 후보의 `data_paths`에 없으면 `400 function_data_path_unobserved`). 조회·답변은 대상 송신·모델 호출이 없다.
`policy_unknown`·`policy_needed`는 E③ `SUSPECTED` 판정 행이 아니다(판정 행은 오라클만 만든다).

## 7. 구현 위치

- 정책 저널·판·충돌·재사용: `cmd/first-controlled-diagnosis/product_access_policies.go`(`putAccessPolicy`·`currentAccessPolicy`·`replayAccessPolicy`,
  경로 틀 `accessPolicyTemplate`, 종류 `accessPolicyKindOf`).
- 검토 명세(2026-12-15): 저널·현재 명세·합성 선언 `product_access_review_specs.go`, 저장 응답 대조 `product_access_review_spec_check.go`, 모델 제안
  `product_access_review_spec_model.go`(모델 호출 `server.SelectedCandidateModel.AccessReviewSpec`), API는 같은 파일 `product_candidate_access_policy.go`.
- 후보·원본 관찰 읽기: `server.ReadCandidateAccessObservation`(한 읽기 전용 snapshot, 끝난 selected 회차 저장 관찰만).
- API: `cmd/first-controlled-diagnosis/product_candidate_access_policy.go`, 관리 중계 `server/diagnosis_management_bridge.go`.
- 화면: `web/src/workbench/live/accessPolicy.ts`(방어 파서), `AccessPolicyBox`(업무 규칙 검토 상자와 같은 모양). 2026-12-01 사용자 확정 UX에 따라
  상세 화면에 먼저 띄우지 않고, 운영자가 '선택 검증' 칸에서 재현 검증(`e3/v1`)을 고른 뒤 조건 대기 동안에만 그 칸 안에 보인다.
- 정책 → E③ 후속 확정 검토 연결은 [selected-access-review](selected-access-review.md)(사용자 선택형 e3/v1). 정책 답 뒤 그 후보의 선택 대기 요청이
  있으면 준비 서비스가 다시 예약한다(선택이 없으면 아무것도 시작하지 않음).
- 이 판에서 안 한 것: 보고서의 정책 표시, same_org·delegated 범위 칸(P2), 후보 목록의 상태 꼬리표.

## 8. 모델 후보 → E③ 후보 연결 (3단계 첫 조각, 구현)

개발 계획의 미완료 항목 '모델 후보를 확정 단계에 넘기기'를 기존 E③ 계약 안에서 잇는다(새 송신·새 E② 목적 없음).

- 제품 확정 단계(`productE3Confirmation.input`)는 **선언이 동결된 회차에서만** 이 회차 모델 후보 가운데 객체 수준 접근통제 후보(§2 종류
  `object`)를 `e3contract.Input.Candidates`로 넘긴다. 후보 근거의 E② 관찰 하나(`server.E3CandidateSources`: 메서드·시도 ID)로 같은 회차
  화면용 시도 기록의 실제 경로 원문을 찾고, §2와 같은 틀 규칙으로 `PathPattern`을 만든다(`{id}`). 경로 원문이 없거나 기능 수준(BFLA)·
  접근통제 아닌 후보는 넘기지 않는다. 후보를 읽지 못하면 연결 없이 진행한다.
- 연결은 기존 `linkCandidates`가 정한다: GET이고 선언 조회 틀과 정확히 하나 맞을 때만 그 종류의 판정에 잇고(판정 행 `candidate_refs`·결과
  후보 수준), 아니면 `link_none`·`link_ambiguous`의 의심으로 남는다. **연결은 확정이 아니다** — 판정 값은 오라클 근거(정책·신원·데이터)로만
  정해지고, 후보와 판정은 다른 원장(후보 사실·제품 판정 행)에 그대로 있다. 같은 사건을 후보 1건·판정 1건으로 따로 세지 않도록 화면·보고서는
  `candidate_refs`로 묶어 보인다(보고서 연결은 남은 일).
- 선언 없는 회차의 확정 결과(꺼짐)는 후보를 싣기 전과 같다.

## 9. 남은 일과 결정 (3·4단계)

- **후속 확정 검토 실행(3단계 핵심)** — 2026-12-01 사용자 확정 UX로 [selected-access-review](selected-access-review.md)(e3/v1)에 구현했다(아래는 그 전 분석). 정책 답(`owner_only`)이 있는 후보 하나를 원래 회차가 끝난 뒤 새 검토 ID·새 실행(새 task/run,
  새 E② 권한·예산·감사, 현재 승인·계정 재확인)으로 E③ 수평 확정에 넘기는 경로. 기존 E③은 선언된 생성 경로로 **표식 객체를 새로 만들어**
  A·B로 읽는다(상태 변경 — 쓰기 승인·리셋 가능 시험 환경에서만). 지시서 §9.4의 세 방안 중 이 판이 쓸 수 있는 것은 "기존 E③ 표식 기반 검증
  재사용"뿐이며, 그러려면 (1) 정책 답 + 관찰 틀로 E③ 선언 초안을 채우는 화면(선언 정본·화면 = 최민준·이경준), (2) 모델 단계 없이 확정
  단계만 도는 후속 실행 종류(새 실행 형태 — 준비 서비스·감독자 변경)가 필요하다. "이미 발견된 기존 주문 객체를 읽기만으로 검증"하는 방식은
  소유자 전용 데이터 근거를 E② 안에서 비교하는 새 프로그램 목적·감사 칸이 필요해 BFLA D1과 같은 종류의 **팀 보안 결정(D6)**이다.
- **분류(D4)·보고서 연결**: 구현했다 — [selected-access-review](selected-access-review.md) §6·§6-1(후속 실행 결속 행에 적용 분류·정책 요약을
  남기고, 원본 후보 항목에 분류·상태·적용 정책·후속 판정을 한 번만 투영).
- **BFLA(4단계)**: D1 결정에 따라 [selected-access-review](selected-access-review.md) §5로 구현했다(`function` 정책 `admin_only` + `read_only` 진술 →
  `e3_function_read` 목적의 관리자·일반 회원·비로그인 GET 비교 → `oracle.EvaluateVertical`).

## 10. 열린 결정

- P1: 경로 틀 휴리스틱(식별자 모양) 대신 운영자가 틀을 고치게 할지.
  - 그 앞 단계로, 후보 종류를 후보 도구의 칸으로 받는 안을 [결정안](../access-review-followup-decision.md) §2에 올렸다(리뷰 전 — 구현 안 함).
    관찰이 선언 종류 하나와 맞으면 선언 조회 틀을 정책 범위로 쓰는 안(§4)은 보류했다(고정 형제 경로에 답이 재사용될 수 있음).
- P2: same_org·delegated의 범위(조직 속성·위임 목록)를 어떤 칸으로 받을지(지금은 unresolved로만).
- P3: LLM이 질문 문구를 다듬는 단계를 둘지(지금은 고정 문구, 모델 호출 0).
- D6: 기존 객체 읽기 기반 수평 확정(소유자 전용 데이터 근거를 E② 안에서 비교)을 새 E② 프로그램 목적으로 열지(§9). D1(BFLA)과 함께 결정.

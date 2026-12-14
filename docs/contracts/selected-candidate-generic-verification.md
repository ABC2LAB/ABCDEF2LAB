# 선택 후보 범용 재현 검증 엔진 계약 (`llm/v2` 설계 · 엔진 핵심)

상태: **엔진 핵심 구현(PR1), 제품 경로 미연결.** `claimverify` 패키지와 server 게이트 v3 합성까지 들어 있다. 선택 후보 API·보호 실행기·저장·화면은 아직 `llm/v1`(아래 기존 계약)으로만 돈다. 이 문서의 `llm/v2` 저장·실행·API는 다음 PR들의 설계이며, 구현 전에는 동작한다고 말하지 않는다.

관련 계약: [비 IDOR 선택 검증](selected-candidate-llm-verification.md)(`llm/v1`), [응답 구조 근거·게이트 v2](selected-candidate-response-evidence.md), [학습 로그인](selected-candidate-learned-login.md), [E③ 분리](selected-candidate-e3-isolation.md), [접근통제 후속 검토](selected-access-review.md).

## 1. 왜 바꾸나 — `llm/v1`의 구조적 한계

| # | 한계 | 위치 |
|---|---|---|
| 1 | 주장 범주를 후보 `vulnclass` 낱말 목록으로 정한다. 목록에 없는 주장은 `unknown`으로 떨어지고, 새 유형마다 낱말을 더해야 한다 | `server/candidate_verification_claim_evidence.go` `claimClassWords` |
| 2 | 근거 요구가 범주별 고정표(`confirm_needs_any_of`)다. 같은 범주의 다른 주장을 구별하지 못한다 | 같은 파일 `claimRequirements` |
| 3 | 분석(모델 1회) → 계획 → 실행 → 최종(모델 1회)이 한 번 지나간다. 실행 결과를 보고 다음 행동을 정할 자리가 없다 | DB 트리거 llm/v1 단계 1~9 |
| 4 | 행동은 분석 때 고른 최대 3개 GET/HEAD뿐이고, 결과에 따라 바꿀 수 없다 | `CandidateLLMPlan`, `uniqueCandidateActions` |
| 5 | 앞 관찰과 다음 행동의 관계를 표현하지 못한다(어떤 부족한 사실을 채우려는 행동인지 결속 없음) | `CandidateLLMPlanAction` |
| 6 | 계정 붙은 후보는 9칸-2a 가드로 계획 자체가 409다 | `CandidateAccountVerificationUnavailable` |
| 7 | 근거 게이트가 범주 사실의 유무만 보고, 모델이 미리 밝힌 기대와 관찰을 대조하지 않는다 | `reviewCandidateEvidenceV2` |
| 8 | 계획·결정·실행·판정 표가 요청 하나에 행 하나(PK `request_id`), 사건 단계가 1~9 고정이다 | `db/diagnostic_candidate_verification.sql` |

`llm/v1`에서 범용으로 쓸 수 있어 그대로 옮겨 쓰는 것: E② 후속 task·새 권한 발급, 감독자 송신 직전 재검사, 관찰 봉인·체크포인트 검사, 응답 구조 근거(#999), v1 비교 검사(재현 일관성·인증 문맥·구조 범위), v2 인용 규칙과 일반 오류 차단, 설치 예산 예약·장부, 학습 로그인 계획(v2)·인증 대조. 유형 낱말에 기댄 범주 하한은 **막기만 하는 옛 하한**으로 남긴다(§6).

## 2. 설계 선택

- **A. 최초 진단 Planner·Worker를 후보 전용으로 제한 실행** — 고르지 않음. Worker는 자유 도구 호출 에이전트라 후보 하나·부족한 사실 하나에 행동을 묶기 어렵고, 모델 호출이 많으며, 기존 선택 실행기(`ExecuteSelectedCandidateActions`)가 일부러 Planner를 띄우지 않는 경계를 다시 여는 셈이다.
- **B. 별도 경량 검증 에이전트** — 고르지 않음. E② 발급·감독·봉인·관찰 투영을 두 번 구현하게 된다.
- **C. 기존 선택 검증기를 상태 기반 다회 라운드 세션으로 확장** — **선택**. 보안 경계(E② 발급·감독·봉인·예산 예약)는 그대로 쓰고, 그 위에 "가설 → 사실 평가 → 결정 → (승인된) 라운드 실행 → 재평가" 루프를 얹는다. 라운드마다 모델 1회라 비용이 묶이고, 상태가 저장 기록에서 다시 만들어져 복구·시험이 쉽다.

새 방법 이름은 `llm/v2`다. `llm/v1` 기록·보고서·트리거는 바꾸지 않는다(S12).

## 3. 역할 분리

| LLM(신뢰하지 않는 제안) | 프로그램(`claimverify` + server + E②) |
|---|---|
| 주장·정상 동작 가설, 필요한 사실과 기대값, 행동 제안, 결과 해석, 다음 결정, 최종 의미 판단 | 술어 목록·형식 검사, 사실 평가, 판본 규칙, 행동 거르기(능력·결속·반복·예산), 계획 검사·승인 결속, E② 송신, 관찰 봉인, 근거 게이트, 저장·복구 |

모델은 송신·승인·범위·예산·감사 기록을 바꾸지 못한다. 모델 출력은 데이터다: 모르는 칸·없는 관찰 인용·다른 후보 ID는 출력 전체를 버린다(재요청 없음).

## 4. 가설과 증거 요구 표현 (`claimverify/hypothesis-v1`)

가설 판본 = `claim`, `normal_hypothesis`, `facts[1..8]`, `business_questions[0..4]`, `withdrawn[]`.

사실(`Fact`) = `id`, `statement`, `why`, `predicate{kind, field, value, compare}`, `expect_under_claim`, `expect_under_normal?`. 프로그램이 `revision`(처음 등록한 판본)과 `from_round`(평가할 첫 라운드)를 적는다.

- 술어는 §5 목록의 관찰 능력이거나 `operator_statement`(업무 질문 번호, 운영자 답이 있어야 참) 또는 `model_judgment`(프로그램이 평가하지 않는 의미 사실)다. 목록 밖 술어·추적하지 않는 헤더·모르는 신호 코드는 거부한다(지원하지 않는 관찰을 지원하는 것처럼 받지 않음).
- **사전 등록**: 기대값은 관찰 전에 정한다. 판본 2부터 새로 넣은 사실은 그 판본 뒤 라운드의 재현으로만 평가한다(이미 본 결과에 맞춰 만든 사실을 그 결과로 채우지 못함). 판본 1 사실은 원본 회차 저장 관찰부터 쓴다(`llm/v1` 저장 관찰 평가와 같은 범위).
- **판본 규칙**(`CommitRevision`): 이전 사실은 술어·기대를 그대로 두거나(문구만 다듬음) 이유와 함께 `withdrawn`으로 뺀다. 조용히 빼기·기대 뒤집기·뺀 ID 재사용·질문 문구 바꾸기·질문 지우기는 거부한다. 빠진 사실도 계속 평가하고, **주장과 어긋났던 관찰은 확정을 계속 막는다**(판본을 고쳐 반대 관찰을 지우지 못함).
- 판본은 추가만 된다. 저장(PR2)은 판본마다 불변 행으로 남겨 이력에 보인다.

## 5. 범용 관찰 능력 (술어 목록)

`claimverify.Catalog()`가 단일 원본이다. 모델 입력에 이 목록이 그대로 들어가므로 능력을 하나 더하면 모든 주장이 바로 쓸 수 있다. 근거는 #999 구조 근거(본문 원문·값 없음)에서 읽는다.

| 종류 | 자리 | 성립 조건 |
|---|---|---|
| `status_class`, `media_class`, `body_empty` | 관찰 하나 | 상태 범주·미디어·빈 본문 |
| `header_present`, `header_attribute` | 관찰 하나 | 추출기가 추적하는 헤더(`responseevidence.TrackedHeaders`)의 유무·해석 속성 |
| `cookie_issued`, `cookie_attribute_missing` | 관찰 하나 | 쿠키 발급·속성 없는 쿠키 |
| `json_field_present`, `json_field_type`, `json_field_nonempty`, `json_error_shape` | 관찰 하나 | JSON 경로 존재·자료형·비어 있지 않음·오류 모양 |
| `html_password_input`, `html_input_present` | 관찰 하나 | 로그인 폼·이름 있는 입력 |
| `error_signal` | 관찰 하나 | 추출기 고정 신호 코드(`responseevidence.SignalCodes`) |
| `structure_differs` | 짝 | 두 성공 응답의 본문 구조 차이(상태·스칼라 값·오류 모양만 다른 것 제외) |
| `value_differs` | 짝 | JSON 경로 값 digest 차이(요청마다 바뀌는 정규화 값 제외) |
| `status_differs` | 짝 | 상태 코드 차이 |
| `operator_statement` | 문맥 | 운영자 업무 답변 |
| `model_judgment` | 모델 | 프로그램 평가 없음 |

평가 규칙: 관찰 하나 술어는 원본과 자격 있는 **모든** 재현에서 같은 값이어야 한다(다르면 `inconsistent`). 짝 술어는 `original_vs_reproduction` 또는 `reproduction_vs_control`(같은 기능·다른 조건) 쌍 모두에서 같아야 한다. 근거가 그 사실을 담을 수 없으면(미수신·구조 상한·필드 생략·보호 값) `unknown`이고 없음으로 바꾸지 않는다.

## 6. 근거 게이트 v3 (`selected/evidence-gate-v3`)

세 층을 모두 지나야 결정적 권고가 남고, 어느 층도 허용을 더하지 못한다(`server/candidate_session_gate.go`).

1. **v1 비교**: 원본·재현 근거 사용 가능, 비교 가능, 인증 문맥 유지, 재현 일관성, 구조 범위.
2. **v2 검사**: 원본·재현 인용, 일반 오류만 있는 관찰 차단, **옛 주장 범주 하한**. 범주 하한은 `vulnclass` 낱말로 정해지는 옛 규칙이라 새 엔진의 계획·실행에는 쓰지 않고, 알려진 범주에서 v2보다 약해지지 않게 막기만 한다. 새 낱말은 더하지 않는다. 범주를 모르는 새 주장은 v2의 `unknown` 하한(구체 오류 신호 또는 성공 본문 구조)만 받는다. 세션 계획에 묶이지 않은 보조 관찰은 재현이나 정상 대조로 세지 않는다. 빼려면 v3 실측과 팀 결정이 필요하다(§12).
3. **사실 검토**(`claimverify.ReviewFacts`):
   - 확정: 재현 관찰 있음, 어긋난 사실 없음(빠진 사실 포함), `inconsistent` 없음, 남은 비모델 사실 모두 확인, 관찰로 뒷받침된 사실 1개 이상, 그중 **가르는 사실** 1개 이상(정상 대조와의 짝 비교이거나 관찰 전에 `expect_under_normal`을 다르게 밝힌 사실).
   - 반박: 재현 관찰 있음, 현재 판본의 관찰 사실 중 실제로 어긋난 것 1개 이상. 확인 못 함·요청 실패는 반박이 아니다.

알려진 한계: 가르는 사실이 의미상 적절한지(예: 상태 범주 하나를 가르는 사실로 밝힘)는 프로그램이 판단하지 못한다. 그래서 결정적 판정은 모델 판정으로만 남고, 알려진 범주에는 2층 하한이 그대로 걸린다. 범주를 모르는 주장에서는 v2와 같은 강도다.

사유 코드: `reproduction_unavailable`, `claim_fact_contradicted`, `claim_fact_inconsistent`, `claim_fact_unresolved`, `claim_fact_unobserved`, `claim_not_discriminated`, `refutation_unobserved`(+ v1·v2 사유). `model_judgment` 사실은 확정·반박의 프로그램 근거가 되지 못한다. 결정적 판정은 여전히 **모델 판정**(`model_supported`·`model_refuted`)이고 E③ `confirmed`와 따로 집계한다.

v1·v2 판정의 재조회 의미는 바뀌지 않는다: `llm/v1`의 최신 판본은 계속 v2이고, v3은 세션 자료(`CandidateAssessmentContext.Session`)가 있을 때만 쓴다. 세션 자료 없이 v3 판본이면 모두 막는다. 최종 판정 파서도 v3에서 원본·실제 재현 인용을 검사한다. 운영자 답은 질문 번호와 현재 가설의 질문 문구가 모두 맞을 때만 사실을 채운다. 부분 수신·본문 크기 상한으로 확인하지 못한 구조는 사실의 없음이나 반대 관찰로 쓰지 않는다.

## 7. 라운드 결정과 피드백 루프 (`claimverify/round-v1`)

모델은 매 라운드(처음 포함) 하나의 결정을 낸다. 프로그램(`claimverify.Decide`)이 검사하고 다음 단계를 정한다.

| 모델 결정 | 프로그램 처리 | 다음 단계 |
|---|---|---|
| `gather_evidence` | 행동 거르기(아래) 뒤 남으면 | `plan_round`(운영자 승인 대기) |
| `revise_hypothesis` | 판본 규칙 통과 + 행동 거르기 | `plan_round` |
| `ask_operator` | 열린 질문이 있어야 함, 재검토 모델 호출 예산 확인 | `await_operator` |
| `conclude` | 출처가 세션 관찰인지 검사, 게이트는 저장 때 | `conclude` |
| `cannot_verify` | — | `conclude`(`insufficient`, `claim_unverifiable_with_supported_capabilities`) |

행동 거르기(뺀 행동은 사유와 함께 이력에 남김):

- 능력: 쓰기 메서드 → `write_action_requires_isolated_environment_contract`, 본문 → `request_body_unsupported`, 앞 응답 값 대입(`input_from`) → `dynamic_input_unsupported`, 그 밖 메서드 → `action_method_unsupported`.
- 결속: 행동은 **아직 풀리지 않은 관찰 사실**(`not_evaluated`·`unknown`·`inconsistent`)에 묶여야 한다 → 아니면 `action_not_bound_to_open_fact`. 그래서 증거가 이미 충분하면 새 요청이 계획되지 않는다. `basis`는 세션에 있는 관찰 `call_ref`만 받는다(`action_basis_unknown`).
- 반복: 같은 요청(메서드·경로·종류·Query·Header)은 세션에서 `max_same_request`번까지, 한 제안 안 중복은 뺀다.
- 예산: 남은 요청 수로 자르고(`request_budget_exhausted`), 라운드·모델 호출·시간 상한에 닿으면 결론으로 끝낸다.
- 남는 행동이 없으면 판단 불가로 끝낸다: 모두 능력 문제면 `required_capability_unsupported`, 아니면 `no_useful_action`.

결론(`GateConclusion`): 결정적 판정은 원본(없으면 `original_unavailable`)과 재현을 실제로 인용하고 게이트가 허용할 때만 남는다. 판단 불가는 늘 정상 결과다.

모델 입력(`BuildRoundInput`, 64 KiB 상한)은 후보 원문(12 KiB까지), 관찰(원본 → 최근 재현 → 대조 → 보조, 상한을 넘으면 낮은 순위부터 구조 근거를 빼고 표시), 현재 가설·사실 검토, 운영자 답, 앞 라운드에서 뺀 행동, 남은 예산, 행동 능력 목록, 술어 목록, 허용 결정이다. 시스템 지시(`claimverify.SystemPrompt`)는 모든 후보에 같다. 정답지·대상별 힌트는 넣지 않는다. 지시 끝 줄은 출력 모양(펜스·앞뒤 글 없는 JSON 하나, 글 칸은 문자열 하나)을 말한다. 해석(`ParseRoundProposal`)은 그대로 엄격하고 펜스를 벗겨 주지 않는다(2026-12-12 감독 D-56).

## 8. 행동 계약과 데이터 오염 방지

- 지원·허용: GET·HEAD, Query(기존 4개 상한), 일반 헤더 `Accept`·`Accept-Language`·`X-Requested-With`(기존 `validSelectedActionInputs`). 읽기도 안전하다고 가정하지 않는다: 현재 대상 승인의 읽기 범위·제외 경로·운영자 라운드 승인·E② 검사를 그대로 지난다.
- 지원 안 함: 쓰기 메서드, 요청 본문, 앞 응답 값 대입, 브라우저 실행, 외부 검증 수단. 취약점 유형에 따라 예외로 열지 않는다. 쓰기는 소유한 격리 시험 환경·복구·결과 불명 처리 계약이 팀에서 정해진 뒤 능력 목록에 `supported`로 더하고, 설치에서 `enabled`를 따로 켠다(지원 ≠ 권한).
- 라운드 계획(PR3)은 `CandidateLLMPlan`과 같은 검사(정확한 경로·승인 범위·제외 경로·원본 비교 가능 재현)를 거치고, 행동마다 `facts`·`basis`를 계획 digest에 묶는다. 결과 불명 요청은 재전송하지 않는다.

## 9. 예산 (세션 누적)

`claimverify.Budget`: 라운드·대상 요청(인증 준비·대조 포함)·모델 호출·시간·같은 요청 반복. 라운드마다 새로 받지 않는다. 결과 불명 송신·모델 호출도 쓴 것으로 센다. 토큰·비용은 기존 설치 예산 예약·장부(`ReserveCandidateBudget`)가 막는다. 모델 호출 하나의 출력 토큰 상한은 본 흐름(Planner·Worker)과 같은 설치 프로필 값이다(2026-12-12: 따로 둔 4096에서 추론 모델이 답 글 없이 끝나 세션 호출이 실패하던 것을 고침).

모델 단계 하나는 제공자 요청 하나다. 요청이 제공자 요청 한도(429, 청구 없음)로 끝났을 때만 같은 요청을 한 번 다시 보낸다(2026-12-15 D-57 (가)). 기다림은 본 흐름의 첫 429 간격이고 Retry-After가 있으면 그 값과 큰 쪽을 쓰되 요청 한도 간격표의 가장 긴 간격을 넘지 않는다. 길이 초과·응답 해석 실패·5xx·연결 실패는 다시 보내지 않는다. 다시 보내기 전 송신 직전 확인을 다시 한다. 다시 보낸 요청도 모델 요청으로 센다: 검토 행 `model_requests`는 1~2(`server.CandidateSessionStepModelRequests`, DB CHECK 같음)이고, 단계 예산은 세션 예약에서 검토 행 `model_requests` 합을 뺀 남은 요청 수를 넘지 않으며, 저장 검사도 그 합으로 예약과 견준다. 세션 모델 호출 수(`claimverify.Budget` 모델 호출)는 단계 수 그대로다(다시 보내기를 따로 세지 않음). 토큰·비용 예산은 호출 하나 몫 그대로다(다시 보내는 것은 청구되지 않은 429 뒤뿐).

| 설정(.env) | 기본(임시) | 최대 |
|---|---:|---:|
| `JINDO_SELECTED_VERIFY_MAX_ROUNDS` | 3 | 8 |
| `JINDO_SELECTED_VERIFY_MAX_TARGET_REQUESTS` | 9 | 24 |
| `JINDO_SELECTED_VERIFY_MAX_MODEL_CALLS` | 6 | 16 |
| `JINDO_SELECTED_VERIFY_MAX_DURATION_SECONDS` | 900 | 3600 |
| `JINDO_SELECTED_VERIFY_MAX_SAME_REQUEST` | 2 | 4 |

잘못된 값은 기본값으로 조용히 바꾸지 않고 설정 오류다. 기본값은 실측·팀 합의 전 임시값이다.

## 10. 인증 문맥

인증 준비는 취약점별 부가 기능이 아니라 라운드 계획의 공통 단계다. 원본 관찰의 계정 참조가 있으면 기존 학습 로그인 계획(`candidate-llm-plan/v2`의 `auth_preparation`, verified 방법·계정 판본·CSRF 준비·인증 대조·연속 실패 상한)을 라운드마다 그대로 붙인다. 인증 준비·대조 요청은 세션 요청 예산에 들어간다. **9칸-2a 가드는 유지한다**: G13 팀 합의와 활성화 결정 전에는 계정 붙은 후보의 라운드 계획도 `409 candidate_account_verification_unavailable`이고, 익명 실행으로 바꾸지 않는다. 같은 계정 문맥을 증명할 수 없으면 판단 불가다.

## 11. 저장·복구·API·화면

- **PR2 저장**: `llm/v2` 요청 = 세션. 새 표 `diagnostic_candidate_verification_hypotheses(request_id, revision)`, `..._round_plans(request_id, round)`, `..._round_decisions`, `..._round_executions(followup_task_id UNIQUE)`, `..._round_reviews`(모델 출력·사용량·프로그램 전이). 사건 표에 `round` 칸을 더하고 `llm/v2` 트리거는 라운드 안 상태 전이(`analysis_ready → awaiting_approval → approved → running → evidence_ready → assessing → analysis_ready(다음 라운드)|completed|failed|cancelled|expired`)와 쓰기 역할을 검사한다. 최종 판정은 기존 `diagnostic_candidate_verification_verdicts`를 쓴다. 기존 `llm/v1` 트리거·표는 그대로다.
- **복구**(PR3a 구현): 재시작 때 모델 호출 중(`checking_stored_evidence`·`assessing`)과 송신 중(`running`, 실행 결속된 `approved`)은 다시 보내지 않고 실패로 끝낸다. 아직 아무것도 보내지 않은 `requested`·`evidence_ready`·답이 있는 `analysis_ready`와 결속 전 `approved`만 다시 예약한다. 이미 받은 관찰·사용량은 보존한다. 표는 세션 저장 계약 §6.
- **PR3a 실행 역할 런타임**(구현): 모델 호출 단계·라운드 실행·취소·복구. 라운드 실행은 기존 보호 실행기(`ExecuteSelectedCandidateActions`)의 발급·감독·봉인 경로를 그대로 쓰고 라운드 표에서 읽는 감독만 새로 둔다. 세부는 세션 저장 계약 §6.
- **PR3b API**(구현): 요청 `method: "llm/v2"`, 라운드 계획 `POST .../verifications/{id}/plan`(현재 라운드), 결정·취소는 라운드 계획 digest에 묶는다. 운영자 답 뒤 재검토 `POST .../verifications/{id}/reassess`(대상 요청 없음, 모델 1회). 활성화 설정 `JINDO_SELECTED_VERIFY_SESSION`은 기본 꺼짐. 질문 답변은 송신 승인이 아니다. 지금 범위 밖 행동은 검토 단계에서 빠지고 다 빠지면 판단 불가다. 조회·보고서는 최소 칸만 싣는다. 세부는 세션 저장 계약 §7.
- **PR4 화면**(경준 리뷰): 기존 재현 검증 카드·이력에 주장, 현재 상태, 사실별 평가(확인됨·어긋남·확인 못 함, 모델 판단은 따로), 라운드 수, 승인 대기, 누적 요청·비용, 최종 판단·판단 불가 사유를 더한다. 미실행 계획·가설은 증거처럼 보이지 않게 한다. 라운드는 별도 취약점으로 세지 않는다.

## 12. 수용시험과 현재 결과 (PR1 기준, PR3a·PR3b 추가분 표시)

| # | 내용 | 결과 |
|---|---|---|
| S1·S3·S8 | 서로 다른 주장·서로 다른 응답 구조(JSON 오류·HTML 오류·헤더·질의 토글)를 같은 평가기·술어로 | PASS(`TestSameEngineDifferentClaimsAndServices`) |
| S2 | 이름 목록에 없는 주장 | PASS(같은 시험의 미등록 주장, `TestCandidateEvidenceGateV3Layers`의 새 유형 낱말) |
| S4 | 가설 수정·사전 등록·반대 관찰 유지 | PASS(`TestRevisionCannotLowerRequirements`, `TestNextActionsFollowObservations`) |
| S5 | 정상 동작 반박·실패 응답은 반박 아님 | PASS(`TestNormalBehaviorRefutedOnlyByObservation`) |
| S6 | 인증 후보 | 인증 라운드 NOT_RUN — 9칸-2a 가드 유지(G13 대기). PR3a: 계정 붙은 원본의 다음 라운드 요청이 익명 실행 대신 판단 불가(`candidate_account_verification_unavailable`)로 끝남 PASS(`TestCandidateSessionRoundBindingPostgres/account-bound`) |
| S7 | 저장 근거로 결론, 새 요청 없음 | PASS(`TestStoredEvidenceConcludesWithoutNewRequests`) |
| S9 | 지원 안 하는 능력 → 정확한 사유로 판단 불가 | PASS(`TestUnsupportedCapabilityEndsInsufficient`) |
| S10 | E②·승인·계정·예산·감사 경계 | 엔진 예산 PASS(`TestCumulativeBudget`). PR3a: 라운드 계획 실행 보기가 실제 E² 러너에서 범위 안 1건만 보내고 범위 밖 0건(`TestSelectedCandidateRoundPlanRealE2SyntheticRunnerPostgres`), 실행 결속·송신 직전 감독·실행 중 취소(`TestCandidateSessionRoundBindingPostgres`) PASS. PR3b: 승인 전 송신 0·다른 계획 digest 거절·대상 취소 뒤 승인 거부·승인은 그 digest 실행 예약만(`TestCandidateSessionAPIPostgres`) PASS. 제품 설치 종단(API 승인 → 실제 Host·러너 → 결론): 수용 V01(승인 전 송신 0·다른 digest 409·승인 뒤 송신 1·범위 밖 0)·V04(거절, 답은 송신 승인 아님)·V05(송신 중 취소, 늦은 송신·검토 없음) PASS(2026-12-09, 실행 문서 `docs/evaluation/selected-candidate-product-acceptance.md`) |
| S11 | IDOR/BOLA·BFLA 회귀 | 기존 `CandidateAccessKind`·E③ 라우팅 변경 없음. `candidateverify` 전체 및 개인 PG16의 모호 접근통제 라우팅 시험 PASS. 회차 마감 종류 시험은 기존 `diagnostic_log_create_failed` 환경 오류로 실패 |
| S12 | `llm/v1` 기록 호환 | v1·v2 게이트 시험 PASS(최신 판본 v2 그대로). PR3b: 같은 경로의 llm/v1 계획·결정·답·취소는 기존 처리 그대로, 이력에 v1·v2가 함께 읽힘(`TestCandidateSessionAPIPostgres`) PASS. 제품 수용 V06(같은 후보 v1 완료 뒤 v2 완료, v1 행 불변) PASS |

추가: 엔진에 취약점 유형 낱말 문자열·유형 칸 읽기가 생기면 실패하는 `TestEngineHasNoVulnerabilityTypeBranches`.

제품 설치 종단 수용(V01~V08)은 같은 항목을 실제 관리 API·E② Host·러너·합성 모델로 다시 본다. S1·S3·S8·S10=V01, S2·S5=V02, S9=V03, S4·S10=V04, S10=V05, S12=V06, S6 경계=V07, S8 과신 모델 경계=V08. 합성 모델 대본이 엔진 검사(`ParseRoundProposal`·`Decide`)를 지나는지는 `TestSessionFixtureScriptsPassTheEngine`이 본다. 2026-12-09 최초 빌드에서 V01~V06 PASS, V07은 인증 원 회차 정지로 NOT_RUN이었다. #1240·#1259를 포함한 후속 합성 빌드에서는 V07과 대조 S03이 PASS했다. #1246 HEAD `50e42507`에서는 과신 모델 판정을 `insufficient`로 낮추는 V08이 제품 종단 PASS했다(실행 문서 `docs/evaluation/selected-candidate-product-acceptance.md`). 합성 판정은 실제 모델 품질 측정이 아니다.

## 13. 남은 결정

- 옛 범주 하한(§6 2층)을 v3 실측 뒤 뺄지(팀).
- 세션 기본 상한(§9) 확정(실측 뒤 팀).
- 쓰기·본문·앞 응답 값 대입 능력의 안전 계약(격리 시험 환경·복구·결과 불명)과 설치 허용 방식(팀).
- G13 합의 뒤 인증 후보 라운드 활성화(팀 보안 리뷰).
- 라운드마다 운영자 승인을 받는 현재 설계를 유지할지(반복 편의를 위한 포괄 송신 권한은 두지 않는다는 지시서 §15를 따름).

# 사용자 선택형 접근통제 후속 검토 계약 (e3/v1, 초안)

상태: **초안(이동찬 작성, 최민준 리뷰 요청)**. 사용자 확정 UX(지시서 "JinDo 최종 UX 기반 다중 계정 진단 및 사용자 선택형 취약점 재현·판정", 2026-12-01)의
"최초 진단은 자율, 후속 재현은 사용자가 고른 후보만"을 E③ 수평 확정(BOLA·IDOR)과 읽기 전용 수직 비교(BFLA, §5)에 적용한다.
연결: [E③ 제품 확정 인터페이스](e3-product-confirmation-interface.md), [선택 후보 검증](selected-candidate-llm-verification.md),
[후보별 접근통제 정책 확인](access-policy-confirmation.md), [다중 계정](multi-account-authorization.md).

## 1. 최초 진단과 후속 검토의 분리

- **최초 진단**(일반 제품 회차): 탐색·로그인·Planner·Worker의 실제 진단 요청과 계정별 권한 비교를 기존 승인·E② 통제 그대로 한다. 발견은 취약 의심
  후보로 저장한다. **최초 회차는 E③ 확정 단계를 돌리지 않는다**: 회차 발급 때 정책 선언을 동결하지 않고 E③ 목적 규칙·E③ 몫(요청·시간)을 예약하지
  않으며, 시작 때 E③ 리셋 게이트도 보지 않는다(E③ 쓰기가 없으므로). 확정 단계 훅은 선언이 동결되지 않은 회차와 같이 요청 0으로 꺼진다
  (`disabled`). 사유는 실행 발급 때 대상에 유효한 선언이 있었으면 `initial_run_no_e3`(최초 회차라 동결하지 않음), 없었으면
  `declaration_missing`이다(2026-12-07 사용자). 이를 위해 발급은 선언 내용 없이 표지 `e3-initial-run.json`(`{"version":"e3-initial-run/v1",
  "declaration_active":true}`)만 회차 디렉터리에 남기고, 확정 단계는 동결본이 없을 때만 이 표지를 본다(표지가 없거나 모양이 틀리면
  `declaration_missing`). 최초 회차 마감·감사 봉인·drain·결과 저장은 그대로다.
- **후속 검토**(이 계약): 최초 회차가 정상 완료된 뒤 운영자가 후보 하나를 고르면(`POST …/verifications` `method: "e3/v1"`) 그 후보만 새 실행
  (새 task/run, 새 E② 권한·예산·감사)으로 E③ 수평 확정을 돈다. 고르지 않은 후보는 어떤 진입점(API·복구·감독자)으로도 후속 송신이 없다.
- 평가 전용 경로(등록 GET `transmit`·`evidencebind`)와 과거 저장 판정은 바꾸지 않는다.

## 2. 선택 요청 (기존 선택 검증 표 재사용)

- `diagnostic_candidate_verification_requests.method`에 `e3/v1`을 더한다. 요청 키 멱등, 원본 후보 task·run·evidence digest 결속,
  불변 이력은 기존 표 규칙 그대로다.
- 받을 수 있는 후보: 최초 회차가 정상 완료(`completed`)했거나 송신 마감까지 확인한 운영자 중지(`cancelled`, 아래 '중지 회차')로 끝난 selected 회차이고 후보 판정이 `selected_verification_required`이며, 객체 수준
  접근통제 후보(`access-policy-confirmation` §2 종류 `object`, `server.AccessReviewCandidate`)인 것. selected 회차가 아니면
  `409 selected_verification_method_required`, 객체 접근통제 후보가 아니면 `409 access_review_not_applicable`, 근거 판본이 다르면
  `409 candidate_evidence_changed`, 같은 후보에 끝나지 않은 요청이 있으면 `409 verification_already_pending`이다. 같은 IDOR 후보의 모델
  선택 검증(`llm/v1`)은 지금처럼 `409 idor_requires_e3`로 닫혀 있다.
- **유형별 분기의 정본(작업 16 §3)**: 서버가 후보 유형·주장·이름으로 정한다(`AccessPolicyKindOf`). 객체 수준(IDOR·BOLA·일반 접근통제)은 E③ 수평,
  기능 수준(BFLA)은 E③ 수직(§5), 그 밖은 LLM 선택 검증이다. 접근통제 종류(객체·기능)인 후보는 `llm/v1`을 `409 access_control_requires_e3`로
  거절한다 — E③ 조건이 모자라다고 LLM 판정으로 넘기지 않는다. 객체 수준(idor·bola·object-level)과 기능 수준(bfla·function-level·privilege)
  표기가 함께 있는 모호한 후보는 `e3/v1`·`llm/v1` 모두 `409 access_kind_ambiguous`이고(선택 기록 없음), 정책 GET은 상태 `kind_ambiguous`(종류
  없음)로 정책을 묻지 않는다. 화면은 선택 버튼을 막고 '확인되지 않음' 사유를 보인다. 후보 도구의 종류 칸(`access_kind`)에 값이 있는
  후보는 그 값이 종류라 유형 표기로 모호해지지 않고, 유형 이름이 한국어여도 종류가 정해진다(칸 없는 후보만 유형 표기를 따른다,
  [access-policy-confirmation §2](access-policy-confirmation.md)).
- 저장은 선택 기록뿐이다(대상·모델 송신 권한 없음). 저장 뒤 관리 API가 준비 서비스에 `access_review_schedule`(요청 번호·근거 digest)을
  보낸다. 연결이 실패해도 선택은 남고, 정책 답변·재시작 복구가 다시 예약한다.
- 사건 단계(`e3/v1`, 트리거가 강제):

| step | process_state | 작성자 | 뜻 |
|---|---|---|---|
| 1 | requested | product_api | 운영자 선택(선택 기록) |
| 2 | running / failed / cancelled | product_runtime (cancelled는 api도) | 후속 실행 시작(`execution_ref` = 후속 run_ref, 실행 행 필수) 또는 시작 전 실패·취소 |
| 3 | completed / failed / cancelled / expired | product_runtime | 판정(verdict: confirmed·negative·insufficient) 또는 종료 |

  `completed`의 verdict는 E③ 오라클 값의 요약이다(사유 고정): confirmed→confirmed(`e3_confirmed`), allowed(정상 허용)→negative
  (`e3_allowed`), suspected·undecidable→insufficient(`e3_undecidable`). B 쪽 비교 조회를 관찰하지 못했으면(§6 `target_observed` 거짓)
  결정안 §5(docs/access-review-followup-decision.md)대로 실제 송신 여부로 가른다: 요청을 보냈다는 E② 봉인 근거(`Sent` 관찰)가 있으면
  insufficient(`e3_undecidable`)와 그 오라클·제품 사유(예: 소유 회원 객체임을 확인하지 못함 `object_ownership_unverified`)이고, 하나도
  보내지 못했으면 insufficient(`e3_not_run`)이다. 확정 단계가 끝나지 않았을 때(꺼짐·중단)도 `e3_not_run`이다. 둘 다 관찰이 없어 앞선
  판정을 바꾸지 않는다(§6). B 쪽 비교 조회가 거부로 관찰됐지만 그 뒤 B 신원 재확인이
  세션 만료(401·403)로 실패했으면 insufficient(`e3_recheck_session_expired`), 재확인을 못 했으면(보내지 못함·결과 불명·다른 주체 등)
  insufficient(`e3_recheck_unverified`)다(§6, #1103 리뷰 2026-12-05).
  끝났지만 고른 후보가 선언 종류 하나와 이어지지 않았으면 insufficient(`e3_candidate_unlinked`)다. 실행을 연 뒤 실패는 step 3
  failed·cancelled·expired(`execution_failed`), 재시작 복구는 failed(`execution_interrupted`), 실행을 열기 전 실패는 step 2 failed(사유:
  `execution_failed`, `approval_mode_unsupported` 또는 리셋 게이트 거절 사유)다. 실제 판정 행(정책·신원·데이터 검사·근거)은 E③ 판정 저장소(`product_verdicts`, 후속
  task, `model_tag` = `program-e3`)에 있고 `candidate_refs`가 원본 후보(`candidate-<id>`)를 가리킨다.
- **완료 결과(결정안 §5)**: 고른 후보가 선언 종류 하나와 이어진 step 3 `completed`는 그 종류 E③ 판정 행의 요약을 같은 사건 행에 함께
  남긴다. `e3_target_observed`(boolean, B 비교 관찰 = 결정 시도 자격)와 `e3_result`(jsonb, 닫힌 키 `oracle_value`·`target_sent`·
  `oracle_reasons`·`product_reasons`)다. `oracle_value`는 `confirmed`·`allowed`·`suspected`·`undecidable`이다. `target_sent`는 그 판정 근거 관찰 가운데 E²가 실제로 보냈다고 기록하고 봉인 대조까지 마친 것이
  있는지(`e3contract.Verdict.TargetSent`)이고, 사유는 오라클(`oracle.JudgeReason`)·제품(`e3contract.ProductReason`) 코드만(각 16개 이하,
  겹침 없음) 싣는다 — 값·응답 원문은 없다. 사유와 결과는 서로 맞아야 한다: `e3_confirmed`·`e3_allowed`·`e3_access_denied`는 관찰 참,
  `e3_undecidable`은 송신 참·오라클 값 `suspected` 또는 `undecidable`(관찰 참이면 결정 시도, 거짓이면 비결정 완료), 재확인 실패는 관찰 거짓·송신 참, `e3_not_run`은 송신 거짓.
  관찰 참이면 송신도 참이다. 결과는 완료에만 있고(다른 방법·다른 상태에는 없음), 후보 미연결·확정 단계 꺼짐(`e3_not_run`)은 결과 없이도
  받는다. 그 밖의 완료는 결과가 있어야 한다. 제품 런타임(`FinishAccessReview`)이 저장 전에, 저장소 트리거
  (`diagnostic_candidate_access_review_result_valid`)가 모양·사유 짝·닫힌 어휘를, 관리 API가 읽을 때 어휘(`report.AccessOracleReasonKnown`·
  `AccessProductReasonKnown`)를 다시 본다. 두 칸이 생기기 전 완료 행은 비어 있다(그때의 결정 시도 사유는 늘 B 비교를 관찰한 완료였다).
- 실행 결속 표 `diagnostic_candidate_access_review_executions`(요청당 하나: 후속 task·run_ref·scope digest·선언 digest·정책 digest). 계획·결정이
  없는 방법이라 기존 실행 표와 따로 둔다. 실행 역할만 INSERT, 관리 API는 SELECT. 트리거가 e3/v1·step 1·원본과 다른 아직 시작 전 task를 강제한다.
- 시작 전 조건(서버가 매번 다시 본다, 송신 없음): 대상 승인 유효, 원본 작업 소유·결속 유효, **현재 정책**(아래 §3)이 `owner_only`로 확인됨,
  지금 대상 판에 유효한 E③ 선언이 있고 그 종류의 조회 틀과 후보 경로 틀이 정확히 하나 맞음, 선언의 소유·교차 계정이 지금 자격 판에 `member`로
  진술됨(D2·D5), 대상 등록에 쓰기 동의·리셋 가능 표시가 있음(표식 생성은 상태 변경). 하나라도 없으면 step 1에 머물고 정책 확인 GET
  (`…/access-policy`)의 `missing`이 대기 사유를 준다(`policy_unresolved`(정책 필요·모름)·`policy_not_owner_only`·`policy_conflict`·
  `declaration_missing`·`declaration_type_unmatched`·`accounts_unconfirmed`·`write_consent_missing`·`target_not_approved`·
  `anonymous_open_policy_needed`), 모두 갖춰지면
  `verification_ready: true`다(송신 승인 아님 — 실행은 선택이 있을 때만, 준비 서비스가 다시 본다). 대기는 판정이 아니다.

## 3. 정책 (확인 뒤 재사용, 답변은 송신 승인이 아님)

- 정책 질문은 **후보를 고른 뒤** 필요할 때만 보인다(`access-policy-confirmation` §6 API 그대로, 화면은 선택 카드 안).
- 현재 정책은 대상 단위 정책 저널(`access-policies`)의 지금 판, 또는 지금 E③ 선언의 그 종류 `sharing: owner_only`(운영자가 선언에서 이미 확인한
  규칙 — 재사용, 다시 묻지 않음, 정책 표시 ID `decl-<선언 digest 앞 32자리>`, 저널 판이 아니어서 그 답을 바꿀 때 `supersedes`로 쓰지 않는다).
  둘이 충돌하면(정책 저널은 public·공유인데 선언은 owner_only 등) 시작하지 않는다(`policy_conflict`). 저널 답이 '잘 모르겠어요'면 선언이 있어도
  재사용하지 않고 정책 질문을 그대로 둔다.
- 선언 재사용으로 돈 후속 검토가 세션 없는 요청에도 열림(판단 불가 `object_public_response`)으로 끝났으면(그 후보의 현재 판정 근거 시도 기준),
  선언 재사용을 멈추고 정책 질문을 다시 연다(`policy_needed` + 대기 사유 `anonymous_open_policy_needed`, 결정안
  [unauthenticated-owner-data-decision](../unauthenticated-owner-data-decision.md) §3-4·§5). 선언만으로는 '인증 없이 열림'을 확정하지 않는다 —
  선언이 틀린 공개 자원일 수 있어서다. 운영자가 그 경로를 소유자만이라고 답하면 정책 저널 답이 생겨 다음 고르기는 운영자 정책으로 돈다(판정이
  세션 없는 응답의 소유자·데이터를 보고 확정을 가름). 공개라고 답하면 지금처럼 `policy_conflict`·`policy_not_owner_only`로 시작하지 않는다.
  다시 고르는 건 운영자 몫이다(답변만으로 실행하지 않음). 운영자 정책으로 돈 시도가 현재 판정 근거가 되면 다시 묻지 않는다.
- 정책 답변은 후속 검토에 결속되고 과거 회차의 동결 정책을 바꾸지 않는다. 저장 관찰만으로 과거 회차를 소급 확정하지 않는다(정책 유효 시점이
  관찰 뒤이므로 오라클 정책 검사가 통과하지 않는다) — 그래서 이 방법은 늘 새 후속 실행에서 판정한다.

## 4. 후속 실행

- 준비 서비스가 step 1 요청 하나를 받아 조건(§2)과 원본 승인 방식을 다시 본다. 지원되는 승인 방식이면 설치 예산을 선택 요청 하나 몫으로
  예약한 뒤(기존 선택 검증과 같은 예약·환불 없음)
  새 task(`PrepareFirstDiagnosisTask`)와 새 회차(`job e3-review-<request>-<digest16>`)를 발급한다: 원본과 같은 대상 승인 범위의 일반 규칙 +
  지금 선언을 동결한 E③ 목적 규칙 + E③ 몫 + 결속 계정(지금 자격·역할) + 세대·인스턴스 참조. 대상 리셋 게이트(E③ 쓰기 기록)를 이 실행 시작 때 본다.
- 사용자 승인 모드(요청별 선택 승인, `workbench_selective_v1`) 원본 회차는 **읽기 계획만** 후속 검토를 연다(사용자 결정 2026-12-07: 실배포
  흐름은 탐색→진단→재현·검증이고 두 진단 모드를 모두 지원한다). 읽기 계획은 기능 수준 읽기 전용 비교(§5, D1)와 기존 객체 하나의 읽기 기반
  수평 확정(§4-1, R1)이다. 그 승인 방식은 워크플로의 요청 경계가 있어야 E② 실행이 서는데 후속 검토는 워크플로를 떼므로, 워크플로를 뗀 뒤
  승인 방식을 사전 승인 범위로 바꾼다(`openAccessReviewApproval`, 이행점검 후속·선택 후보 검증과 같다). 이것이 운영자 승인을 건너뛰지 않는
  이유: 운영자가 후보를 골라 재현 검증을 요청한 것이 이 후속 실행의 승인이고, 후속 실행은 모델 없이 동결 선언의 신원 GET·고른 경로 GET과
  등록 계정 로그인만 보내며, 사용자 승인 모드에서도 E③ 읽기 목적 요청은 원래 건별 승인 대상이 아니다. 읽기 계획에는 쓰기 규칙·쓰기 동의가
  없다. 사전 승인으로 바꾼 뒤의 정책은 같은 대상의 AI 자동 원본과 같아야 하므로, 대상 등록에 자동 모드 쓰기 동의(`write_consent` `auto_without_confirmation_v2` +
  되돌릴 수 있는 쓰기)가 없으면 목적 없는 대상 경로 규칙의 메서드를 GET·HEAD로 줄인다(`readOnlyTargetRules`). 사용자 승인 원본의 규칙에는
  건별 승인을 받던 쓰기 메서드가 그대로 있기 때문이다. 그래서 확정 단계 학습 로그인 POST(사용자 승인 원본에서는 건별 승인 대상)는 AI 자동
  원본과 같이 그 동의가 있을 때만 Worker 승인 규칙으로 나간다(모델 로그인 계약 §2-2). 설정 로그인(9칸)의 `auth_prep` 규칙처럼 목적이 붙은
  규칙은 AI 자동 원본에서도 그대로라 건드리지 않는다.
- 사용자 승인 원본의 **표식 확정**(시험 객체를 만드는 수평 확정, E③ 생성)은 대상에 쓰므로 운영자의 건별 쓰기 승인을 건너뛰게 돼 열지 않는다.
  예산을 잡기 전에 step 2 `failed/approval_mode_unsupported`로 닫는다(송신 0, `accessReviewApprovalRefusal`). 사전 승인 범위(`preauthorized_scope`)도
  사용자 승인도 아닌 다른 승인 방식(요청마다 확인 등)은 계획과 상관없이 같다. 발급 검사(`checkAccessReviewAuthority`)는 발급된 정책이 사전 승인
  방식인지 다시 본다. 이 거부가 생기기 전에는 사용자 승인 원본의 후속 검토가 `execution_failed`로 끝났다(#1089 리뷰, 2026-12-05).
- 원본 회차가 AI 자동 워크플로 모드(제품 기본)면 후속 실행 정책은 워크플로 칸을 뗀다(탐색·범위 확인 없음 — 다른 후속 경로와 같다).
  운영자 제외 경로는 워크플로 칸 안에만 있으므로 실행 정책 최상위 `excluded_paths`로 이어받아 E②가 송신마다 같은 규칙으로 거부하고(지문에 들어감,
  워크플로 칸과 함께 쓰지 않음), 발급 검사(`checkAccessReviewAuthority`)가 발급된 정책의 제외 경로가 원본과 같은지 다시 본다. 이 처리 전에는
  워크플로 원본 회차의 후속 검토가 시작 전에 모두 `execution_failed`였다(작업 16 종단, 2026-12-02). 이행점검 후속도 같은 이어받기를 쓴다
  (`detachFollowupWorkflow`, remediation-followup-runtime '실행 경계').
- 실행 결속과 step 2 running을 한 트랜잭션에 남긴 뒤에만 권한을 발급하고 송신을 연다. 실행 시간은 설치 회차 상한과 600초 중 짧은 쪽, 모델 예산은 0이다.
  감독자(`server.AccessReviewSupervisor`)는 송신마다 요청이 e3/v1·step 2 running이고 실행 행의 후속 task·run_ref·scope digest가 지금 E② 범위와
  같으며 원본 작업 소유·대상 승인이 유효한지 다시 본다.
- 실행은 모델 없이 프로그램 intent 하나로 E② 임대를 잡고(`PrepareWork`), 임대를 잡자마자 모델 단계를 닫아(`CloseModelStage`) 확정 단계(E③ 목적)
  요청만 나가게 한 뒤, 그 임대의 실행·계정 결속으로 E③ 확정 단계를 한 번 돈다. 계정 세션은
  저장된 배운 방법으로 다시 로그인한다(기존 확정 단계 학습 로그인 재사용 — 모델 로그인 계약 §6-1). 검증 전용 계정은 자기 방법이 없으면 같은
  대상 다른 계정의 verified 방법 모양을 빌린다(모델 로그인 계약 §6-2 '형제 검증 방법'). 쓸 방법이 없으면 그 계정은
  `test_accounts_unavailable`로 꺼지고, 재현에 실패하면 신원 미확인이다(새 로그인 방법을 지어내지 않음).
- `Input.Candidates`에는 고른 후보 하나만 넣는다. 판정은 기존 오라클·E² 감사 근거 그대로, 판정 행은 후속 task로 저장되고 `candidate_refs`가
  원본 후보를 가리킨다.
- 결과 불명 요청은 다시 보내지 않는다. 재시작 때 step 2 `running`은 `failed/execution_interrupted`로 닫고 다시 보내지 않는다. step 1 요청은
  복구가 조건을 다시 보고서만 시작한다(선택되지 않은 후보는 행이 없어 시작될 수 없다).
- 표식 생성은 상태 변경이다: 대상 등록의 쓰기 동의·리셋 가능 표시가 있고 선언이 생성 경로를 정한 소유·폐기 가능 환경에서만 돈다(기존 E③ 조건 1).
  실제 운영 대상의 기존 객체를 읽기만으로 확정하는 경로는 §4-1(R1)이다. 준비 조건이 맞으면 표식 경로보다 먼저 쓴다.

### 4-1. 읽기 기반 수평 확정(R1) — 기존 객체를 조회만 해서 비교

표식 기반 확정(§4)과 따로 둔다. 시험 객체를 만들지 않고, 운영 대상에 이미 있는 객체를 그 정확한 경로로 읽기만 해서 BOLA·세부 IDOR를
판정한다(지시서 §21: 실제 주문을 바꾸거나 새로 만들어 읽기 검증을 우회하지 않는다).

- **선언**: 종류의 `read.owner_path`(조회 응답에서 소유자 신원 값이 있는 칸, [제품 확정 인터페이스](e3-product-confirmation-interface.md))를
  운영자가 적는다. '소유자만 볼 수 있다'는 정책 답만으로 소유자·조회 기능·소유자 전용 데이터를 추측하지 않는다(지시서 §18) — 소유자 칸·
  소유자 전용 칸·조회 틀·신원 경로는 선언이 정한다. 소유자 칸이 있는 owner_only 종류는 생성 요청 없이(`create` 비움) 선언할 수 있다.
- **준비 조건**(`accessReviewReadiness`, 정책 GET `missing`과 같은 판단): 맞는 선언 종류가 하나이고 `ReadComparable`(owner_only·소유자 칸·
  소유자 전용 칸·`{id}` 조회 틀, 쿼리 ID 조회는 이 판에서 받지 않음), 후보 관찰이 GET이고 정확한 경로가 그 조회 틀에 ID 하나를 넣은 모양
  (경로 이스케이프가 필요한 ID는 받지 않음), 정책 owner_only(저널 답 또는 선언 재사용, 충돌이면 `policy_conflict`), 선언의 A·B가 지금 자격
  판에 일반 회원으로 진술(D2·D5). **쓰기 동의·리셋 가능 표시는 보지 않는다**(쓰기 없음). 이 조건이 안 맞으면 표식 경로 조건(§2)으로 돌아간다.
  - **종류 맞춤**(`declaredReadTypes`): 관찰한 구체 경로와 정확히 같은 고정 조회 선언을 먼저 본다(숫자형 고정 경로도 관찰 틀에서는 `{id}`가 될 수 있다). 이 고정 선언의 쿼리 키·정준 값이 맞지 않으면 종류를 고르지 않는다. 그다음 관찰 경로 틀(숫자·UUID·16진·긴 토큰 조각만 `{id}`로 추정)로 맞춘다. 하나도 맞지 않으면 운영자가
    선언한 조회 틀에 관찰한 구체 경로를 직접 맞춘다 — 낱말·인코딩 ID(`bookTitle77`, `a%20book`)는 틀 추정이 `{id}`로 바꾸지 못하지만 선언 틀의
    `{id}` 자리에 정준 인코딩 조각 하나로 들어가면(`ObjectIDFromPath`) 그 종류의 객체다. 이 대체 맞춤은 읽기 기반 비교가 되는 경로 ID 종류만
    보고, 틀 맞춤이 하나라도 있으면 하지 않는다(고정 경로 형제 — 쿼리 ID 종류 — 우선). 쿼리가 있던 요청은 대체 종류 맞춤도 하지 않고,
    위험 인코딩 조각은 객체로 묶지 않는다. 같은 관찰에 두 종류가 맞으면 단일 종류로 추측하지 않는다.
    이때 후보 경로 틀은 맞은 선언 조회 틀이다(E② 목적 규칙 발급·E③ 후보 연결이 같은 틀로 본다). 정책 질문 범위는 관찰 틀 그대로다.
- **권한**(`issueObjectReviewRun`, `productE3ObjectRules`): 새 E③ 목적 규칙은 동결 선언의 신원 GET과 고른 객체의 정확한 GET(`e3_object_read`)
  둘뿐이다. 두 경로가 Worker GET 승인 범위 안·운영자 제외 경로 밖이어야 하고 쓰기 규칙·쓰기 동의 표시는 없다. 확정 몫은 종류 하나 몫, 모델
  예산 0. 실행 중 감독자는 고른 객체·선언 종류 값이 그대로인지도 본다(`accessReviewPlanCurrent`).
- **E② 송신**(`SendE3ObjectRead`): A(owner)·B(cross)는 그 계정의 현재 C14 세션 하나만, 세션 없음은 세션 없이 보낸다(본문·질의 없음).
  2xx·JSON(상태 칸이 선언됐으면 그 값)만 정상이고, `error`·`errors`가 비지 않은 JSON 오류 봉투는 제외한다. 정상 응답에서만 (1) 소유자 칸의 문자열 또는 숫자 값을 신원 digest와 같은 계산(`e3-subject` 영역 실행별 키
  HMAC)으로 `owner_digest`에, (2) 소유자 전용 칸이 모두 비지 않았으면 칸→값 정본 JSON의 digest를 `data_digest`에, (3) 소유자 전용 값이 요청
  객체 ID와 같으면(숫자·중첩 값 포함) `data_reflected`를 남긴다. 값 원문은 E² 밖으로 나오지 않는다(v3 감사 칸, 다른 목적의 정본 바이트는 그대로).
- **비교 방향**(결정안 [access-review-followup-decision](../access-review-followup-decision.md) §1, `readReviewRoles`): 아래 A(소유)·B(교차)는
  원본 관찰로 고를 수 있다. 후보 저장 원본 관찰의 값 주인 기록(`url_value_account_refs`)과 요청 계정(`request_account_ref`)을 원래 회차
  실행 결속의 계정 판(`CandidateAccountRevision`)으로만 라벨에 대응하고, 값 주인 판이 정확히 하나·라벨로 풀림·요청 계정과 다름·둘이 선언의
  두 계정이면 A = 값 주인, B = 요청 계정(`observation`)이다. 하나라도 안 맞으면(기록 없음·둘 이상·다른 판·요청 계정과 같음·선언 밖 계정)
  선언 방향(`declaration`) 그대로이고 추측해서 뒤집지 않는다. 두 계정의 지금 역할 판(일반 회원·재확인 아님)은 위 준비 조건이 선언 두 라벨에
  대해 이미 본다 — 관찰 방향은 같은 짝 안에서만 고른다. **값 주인 기록은 역할을 고르는 데만 쓰고 소유 근거가 아니다**: 소유는 그대로 A 응답의
  소유자 칸이 A 신원과 같은지로 보고, 기록이 틀렸으면 `object_ownership_unverified`로 판단 불가(교차 조회 없음)다. 표식 확정(§4)은 늘 선언
  방향이다. 방향·두 라벨은 계획에 묶여 감독자가 실행 중에도 대조하고(`accessReviewPlanCurrent`), 실행은 그 라벨로 동결 선언의 두 계정을
  놓는다(`readPlanAccounts` — 동결 짝과 안 맞으면 요청 없이 꺼짐). `e3contract.ReadInput.Direction=observation`일 때만 선언 짝을 뒤집은
  입력을 받고, 선언 짝 밖의 계정은 어느 방향이든 `accounts_unverified`다. E② 목적 규칙·송신은 두 라벨에 대칭이라 바뀌지 않는다.
- **순서**(`e3contract.RunReadHorizontal`): 동결 선언 대조(A·B 계정 라벨(관찰 방향이면 같은 짝의 뒤집기 허용)·같은 등급 확인, 종류·소유자 칸·소유자 전용 칸·조회 틀·데이터 위치·상태 칸) → 표식 등록(E² 결속
  확인용, 요청에 넣지 않음) → 다시 로그인 → A·B 신원 → A 객체 조회 → (A 정상·소유자=A일 때만) B 객체 조회 → (B가 A 소유 객체의 같은
  소유자 전용 데이터를 정상으로 받았을 때만) 세션 없음 대조 → B 신원 재확인(같은 주체면 세션 결속, A 주체면 섞임). 앞 단계가 판정에 쓸 수
  없으면 뒤 요청을 보내지 않는다. 결과 불명은 다시 보내지 않는다.
- **역할 바꾸기**(후보 162, 민준 2026-12-09): A 객체 조회가 소유자 전용 데이터가 든 정상 응답이고 그 소유자 칸이 B 신원과 같으면, 객체는 B
  것이고 A 조회는 교차 조회였던 것이다(원본 관찰을 고를 때 객체 주인을 모르면 선언 방향대로 A를 소유로 둔다 — #1216 `claimed_request` 등).
  그때 두 역할을 한 번 바꿔 B로 소유 조회를 다시 보내고, 그 뒤 순서(B 정상·소유자=B일 때만 A 교차 조회 → 세션 없음 대조 → A 신원 재확인)와
  확정 조건은 그대로다. 바꾼 뒤 다시 읽기는 역할을 바꾸지 못하는 함수로만 해서(`ownerRead` → `readOwnerOnce`) 소유 조회는 많아야 두 번이다.
  확정 몫(고정 7 + 종류당 4)은 늘리지 않았다: 다시 로그인이 고정 몫을 다 쓰는 대상(계정마다 요청 2 + 대조 1)에서 바꾸면 마지막 B 신원
  재확인이 몫 소진으로 안 나가 `read_session_unbound` 판단 불가다(확정하지 않음). 로그인이 계정마다 요청 하나면 몫 안에 든다.
  소유자 칸이 A도 B도 아니거나·없거나·정상 응답이 아니거나·소유자 전용 데이터가 없으면 바꾸지 않고 지금처럼 판단 불가다. 바꿨다는 사실은
  판정(`Verdict.ReadRolesSwapped`)과 제품 판정 정본 `read_roles_swapped`(참일 때만 있는 칸, [verdict-record](verdict-record.md) §2(f))에 남고,
  실행 행(실행 시작 때의 방향·라벨, INSERT만)은 바꾸지 않는다. 지도·판정 목록 주체, 이행점검 방향(`ReadAccessReviewDirection`), 보고서
  '비교한 계정 방향', 관리 API `access_class.read_direction.roles_swapped`는 그 task의 제품 판정 중 바꾼 것이 있으면 실행 행 라벨 짝을 뒤집어
  보인다(`accessReviewRolesSwappedSQL`). 이행점검 계획은 선언 방향 실행이 역할을 바꿨으면 뒤집은 짝만 받는다. 모델 입력은 바뀌지 않는다
  (후속 검토 실행과 판정만 바뀜). 문구는 재상 확정(12/9).
- **판정**: 순수 판정기 `oracle.EvaluateRead`(`bola-read-oracle/v2`). 정책·신원 검사는 표식 판정과 같은 함수이고, 데이터 검사는 A 정상·
  소유 근거(A 응답 소유자=A)·B 열림·B 응답 소유자=A·소유자 전용 데이터 일치·세션 없음 거부·반사 아님·틀/오류 아님·감사 완료가 모두 있을
  때만 확정이다. 사유: `object_access_denied`(B 거부 관찰, 취약점 없음 아님) · `object_ownership_unverified`(A 소유를 대상 응답으로 확인
  못함) · `object_ownership_contradicted` · `object_data_no_match` · `object_reflection_present` · `object_public_response` ·
  `object_error_response` · `object_template_response` · `read_session_mixed` 등. HTTP 200만으로 확정하지 않는다. 판정 행은 선언 종류
  `resource_type`, 모델 태그 `program-e3`로 저장하고 결과 요약은 §5와 같다(B 거부는 `insufficient/e3_access_denied`).
- **인증 없이 열림(v2, [결정안](../unauthenticated-owner-data-decision.md) §3).** 세션 없는 대조가 정상 응답이면 v1은 내용과 상관없이
  `object_public_response`(판단 불가)였다. v2는 아래 다섯이 모두 확인되고 위의 교차 비교 조건(B 열림·B 응답 소유자=A·데이터 일치·반사·틀·오류
  아님·감사 완료)도 모두 있으면 확정하고 사유를 `object_anonymous_owner_data_exposed`로 둔다(`object_owner_data_exposed`는 같이 내지 않음 —
  교차 계정에게도 열린 사실은 같은 발견의 일부, 보이는 분류는 §6-1 `anonymous_open`).
  - 적용 정책이 운영자가 그 메서드·경로 틀에 직접 답한 소유자 전용이다(`policy_origin=operator`·`owner_only`, `ReadInput.PolicyOperatorStated`).
    선언 진술 재사용(`declaration`)이면 v1과 같이 `object_public_response`다. 그 후보의 정책 질문을 다시 여는 것은 준비 서비스 후속 PR.
  - 세션 없는 응답의 소유자 칸이 A 신원이다 · 소유자 전용 칸 값이 A 응답과 같다(E② 안 digest) · 오류 응답이 아니다 · 요청 ID를 되돌린 값이 아니다.
  - 하나라도 모르거나 아니면 `object_public_response`(판단 불가)다. 보내는 요청은 v1과 같다(세션 없는 대조를 보내는 때도 그대로, 교차가 막히면
    보내지 않음 — 세션 없이는 열리고 교차는 막힌 자원은 관찰하지 않는 알려진 한계).
  - 판 번호는 저장되지 않는다(판정 행·실행 결과에 이 문자열 없음). v1 때 저장된 판정은 사유가 그대로 닫힌 어휘 안이라 그대로 읽힌다.
  - 이 사유로 확정된 후보의 프로그램 이행점검은 세션 없는 조회를 하나 더 보내고, 세션 없는 조회와 교차 계정 조회가 다 막혀야
    고쳐짐이다([이행점검 계약](remediation-followup-program.md) §4). 세션 없는 조회만 막히고 교차가 열려 있으면 재현됨
    (`cross_read_exposed_after_anonymous_denied`)이다.
- **분류(D4)**: `bola` + `direct_object_reference`(경로 `{id}` 조회), 출처는 '재현 검증이 실제로 비교한 종류'.
- **화면**: 선택 카드 안내가 '소유자 칸을 선언한 종류면 기존 객체를 조회만 해서 비교'를 알린다. 선언 화면의 조회 칸에 '응답 속 소유자 칸
  (선택)' 입력 하나와 종류 배지 '읽기 비교 대상(생성 요청 없음)'을 기존 입력 모양 그대로 더했다.

#### 4-1-1. 쿼리 ID · 인코딩 ID · 배열 응답(작업 16)

- **쿼리 ID**(`read.id_query` 종류): E②가 시도마다 쿼리 원문을 화면용 시도 기록(`attempt-patterns.jsonl` v3 `observed_query`, 보호 값·형식 밖·상한 초과면
  `query_withheld` 사유만, 경로를 싣지 못한 행에는 싣지 않음)에 남긴다. 쿼리가 원래 없었으면 새 행은 `query_absent: true`로 명시한다.
  준비 단계는 관찰 경로가 고정 경로와 같고, **감사된 진단 관찰의 쿼리 키 목록이
  정확히 그 키 하나**이고, 시도 기록 쿼리 원문이 `<키>=<url.QueryEscape(값)>` 정준 모양 하나일 때만 객체로 묶는다. 쿼리 원문을 기록하지 못한
  이전 회차 후보·다른 키·같은 키 반복·비정준 인코딩은 값을 추측하지 않고 판단 불가로 남는다. 객체 규칙은 고정 경로+키(`id_query`)이고, E²는
  `<경로>?<키>=<QueryEscape(ID)>` 한 모양만 보내며, 쿼리가 붙은 고정 경로를 덮는 **접두** Worker 규칙이 있어야 한다.
- **인코딩 ID**(경로 `{id}` 종류): 관찰 이스케이프 경로의 ID 조각이 `url.PathEscape` 정준 인코딩일 때만 받는다. 디코드한 ID에 `/ \ % ? # { }`·
  제어 문자·공백 외 공백류가 없고 점 조각이 아니어야 한다(겹 인코딩·다른 표기·인코딩한 경계 문자는 같은 객체라고 증명할 수 없다). 객체 규칙은
  디코드한 정확 경로(공백만 더 허용)이고, E²는 관찰 원문 이스케이프 경로를 바이트 그대로 보내며 보내기 전에 표준 라이브러리 해석이 같은지 다시
  본다. 경로 ID 종류는 새 시도 기록의 `query_absent: true`와 감사된 쿼리 키 0개가 함께 있어야 묶는다. 쿼리가 숨겨졌거나
  이전 v3 행처럼 쿼리 부재 근거가 없으면 같은 요청이라고 증명할 수 없어 판단 불가다(값 없는 `?`도 쿼리 있음으로 기록한다).
- **배열 응답**: 선언 `read.item_path`(배열 위치)·`read.item_id_field`(원소 ID 칸)를 둘 다 적으면, E²가 데이터 위치의 그 배열에서 원소 ID가
  요청 ID와 같은 원소를 **정확히 하나** 고를 때만 그 원소 기준으로 소유자 칸·소유자 전용 칸 digest를 남긴다. 0개·2개 이상·배열 아님·소유자 칸이
  스칼라가 아님(여러 소유자·공유 목록)이면 근거를 남기지 않아 '소유 미확인'이다. 배열 순서·다른 원소의 소유자는 근거로 쓰지 않는다. 중첩 객체는
  기존 점 경로(`data.owner.id`)로 고른다. 원소 ID 칸은 소유자 칸·소유자 전용 칸과 겹치면 거부한다.

### 4-2. 후속 검토 취소(R3)

운영자는 고른 후보의 후속 검토를 기존 선택 검증 취소 API(`POST …/verifications/{id}/cancel`, 본문 `{}` — e3/v1에는 계획 판본이 없다.
`plan_digest`를 보내면 원본 근거 digest와 같아야 한다)로 멈출 수 있다. 취소는 판정이 아니다: 후보는 취약 의심으로 남고, 다시 확인하려면 새로
고른다.

| 지금 상태 | 취소 처리 | 기록 |
|---|---|---|
| step 1 requested(조건 대기) | 관리 API가 요청 행을 잠근 채 바로 닫는다. 송신 없음. 조건을 기다리던 예약 작업도 준비 서비스에 끊으라고 보낸다(실패해도 저장이 먼저 닫혀 송신은 열리지 않는다) | step 2 `cancelled`·`user_cancelled`(관리 API 역할) |
| step 2 running(실행 중) | 저장은 바꾸지 않고 준비 서비스에 `access_review_cancel`을 보낸다. 런타임은 운영자 취소로 표시하고 그 요청의 작업 문맥을 끊는다. 보내는 중이던 요청도 끊겨 결과 불명(`unknown`)으로 남고(E② 감사는 마감), 다시 보내지 않는다 | 실행 역할이 step 3 `cancelled`·`user_cancelled`(응답 상태 `cancelling`) |
| 이미 취소로 끝남 | 같은 응답(멱등) | 새 사건 없음 |
| 완료·실패·만료(취소 요청과 완료 기록이 엇갈린 경우 포함) | `409 verification_cancel_unavailable` | — |

- 실행 시작(`StartAccessReviewExecution`)과 선택 대기 취소는 같은 요청 행 잠금으로 순서가 정해진다. 취소가 먼저면 step 2가 이미 있어 실행
  결속을 남기지 못하고, 실행이 먼저면 실행 중 취소 경로를 탄다.
- 서비스 종료·시간 상한 등 운영자 취소가 아닌 문맥 취소는 지금처럼 `execution_failed`(시간 상한은 `expired`)다. 재시작 복구는 취소된 선택을
  다시 예약하지 않는다(최근 상태가 requested가 아님).
- 저장이 running인데 현재 준비 서비스에 해당 작업이 없으면 취소 성공으로 응답하지 않는다. 재시작 복구가 이를 판정 없이 닫고 재송신하지 않는다.
- 화면: e3/v1 카드의 조건 대기·실행 중 상태에 기존 '검증 취소' 버튼(같은 클래스·자리)을 둔다. 보고서는 '취약 의심 · 미재현(운영자가 후속
  검토를 취소함)'과 사유 `user_cancelled`를 보인다.

## 5. 기능 수준(BFLA) 후속 검토 — D1 읽기 전용 수직 비교

사용자 결정 D1: 사용자가 고른 BFLA 후보 하나에 대해, 승인된 **읽기 전용** 기능의 관리자·일반 회원·비로그인 비교와 감사 기록만 허용한다.
관리자 기능·상태 변경의 포괄 승인이 아니다. 같은 선택 표(`e3/v1`)·실행 결속·감독자·복구를 그대로 쓰고 다른 점만 적는다.

- **선택**: 관리 API는 객체·기능 수준 접근통제 후보 모두 `e3/v1`을 받는다(`AccessReviewCandidate`). 그 밖은 `409 access_review_not_applicable`.
- **준비 조건**(`functionReviewReadiness`, 정책 GET `missing`과 같은 판단): 승인된 대상, 유효 선언(신원 확인 경로), 관찰 요청이 GET이고 실제 관찰한
  구체 경로가 기능 경로로 유효함(R4: 가변 조각이 있어도 관찰 값 그대로 한 경로만 — 틀로 일반화하지 않는다. 쿼리가 있던 요청은 시도 기록의 쿼리 원문이
  `url.Values.Encode` 정준 모양이고 키마다 값 하나이며 그 키 목록이 감사된 진단 관찰의 키 목록과 같을 때만 그 원문 그대로. 원문을 기록하지 못한 이전 행·
  정준이 아닌 쿼리·인코딩 조각은 `function_path_unsupported`). 쿼리 없는 기능도 시도 기록의 `query_absent`가 참이어야 한다(이전 행이나 값 없는
  `?`를 쿼리 없음으로 추측하지 않는다). 감사 키 목록은 중복 없이 쿼리 원문의 키와 정확히 같아야 한다. 정책 저널 답이 `admin_only`(`member_access=deny`)이고 운영자가
  **조회 전용**이라고 진술(`read_only: true`, 없으면 `function_not_read_only`), 일반 회원 허용 답이면 `policy_not_admin_only`(비교 불필요), 지금 자격 판에
  관리자로 진술된 계정(`admin_account_missing`)과 일반 회원으로 진술된 계정(`accounts_unconfirmed`)이 있음(D2, 자격 교체 시 진술 승계 없음 D5).
  관리자는 이름순 첫 관리자, 일반 회원은 선언의 소유 계정이 회원이면 그것, 아니면 이름순 첫 회원이다. 쓰기 동의·리셋 게이트는 보지 않는다(쓰기 없음).
  후속 검토 결속은 모델 없는 프로그램 실행이라 검증 전용 계정(multi-account-authorization §2-2)까지 싣는다. 관리자 계정을 검증 전용으로 두면
  최초 회차·선택 후보 모델 검증에는 그 자격이 실리지 않는다.
  읽기 전용 여부를 HTTP 메서드 이름으로 추정하지 않는다: GET이어도 운영자 진술이 없으면 보내지 않는다.
- **관리자 전용 데이터 위치**(R4): 정책 GET은 기능 수준 후보에 `data_paths`(원본 후보의 응답 구조 근거 `responseevidence` JSON 칸 중 끝까지 추출했고
  오류 모양·중복 키가 아닌 응답의, 배열 원소 경로(`[]`)·자리표시·빈 값·bool·null·보호 칸을 뺀 객체 칸 경로, 값 없음, 최대 64개)를 낸다. LLM 추정이
  아니라 실제 관찰 구조에서 프로그램이 고른다. 운영자가 정책 상자에서 하나를 고르면 정책 저널의 기능 답에 `data_path`로 남고(기능 수준만, 정책 POST가
  그 후보의 `data_paths`에 없는 위치는 `400 function_data_path_unobserved`로 거부), 그 판 digest로 후속 실행 전에 동결되어 `plan.function.DataPath`가 된다.
  재현 결과를 본 뒤 고르는 위치가 아니다. 같은 범위 정책을 다른 후보에서 다시 쓸 때 그 위치가 이 후보 응답 구조에 없으면 `function_data_path_unobserved`
  대기다(위치를 추측하거나 본문 전체로 바꾸지 않는다). 위치를 고르지 않으면 지금처럼 본문 전체(`.`)를 비교한다(칸이 빠져 기존 판의 정본·digest 그대로).
- **권한**(`issueFunctionReviewRun`, `productE3FunctionRules`): 새 E③ 목적 규칙은 동결 선언의 신원 GET과 고른 기능의 정확한 GET(`e3_function_read`) 둘뿐이다.
  두 경로가 기존 Worker 승인 범위 안·운영자 제외 경로 밖이어야 하고(E②가 송신마다 다시 본다), 새 E③ 쓰기 규칙·쓰기 동의 표시는 없다.
  쿼리가 있는 기능(R4)은 그 정준 쿼리 원문 하나를 기능 규칙의 `exact_query`로 싣고(쿼리 붙은 경로라 접두 Worker 규칙이 덮어야 한다), 쿼리는 정책 내용
  지문에 들어간다(`exact_path_exact_query_v1`). 다른 값·순서·추가 키·쿼리 없음 요청은 맞지 않는다. 기능 규칙 밖 목적 규칙은 정확 쿼리를 받지 않는다.
  실행의 모델 요청 예산은 0이며 확정 몫은 종류 하나 몫이다. 목적 규칙 발급 때 조회 전용·관리자 전용 정책과 선택 후보의 경로·메서드를 다시 검사한다.
- **E② 송신**(`SendE3FunctionRead`): 관리자·일반 회원 문맥은 그 계정의 현재 C14 세션 하나만, 비로그인 문맥은 세션 없이 보낸다(본문 없음, 쿼리는
  동결한 정준 원문만). 응답은 2xx만 정상, JSON이 아니면 정상 판정 모름(공통 HTML 틀을 데이터로 보지 않음). 실행 응답도 완전한 JSON 구조여야 하며 중복 키·오류 봉투는 데이터 근거에서 뺀다. JSON 문자열 안의 HTML 틀도 제외한다. 데이터 위치 값이 bool 하나(`success=true`
  같은 공통 성공 표시)이거나 요청 쿼리 값과 같은 문자열·숫자(반사)면 데이터 근거로 쓰지 않는다. `OK`·`success`·`true` 같은 공통 성공 문자열도 제외한다. 객체·배열도 공통 상태 칸(`success`·`ok`·`status`·`message`·`code`)과 반사 값만 있으면 데이터 없음으로 본다. 비교할 데이터가 있으면
  정본 JSON의 실행별 키 HMAC digest를 v3 감사 칸(`function_ref`·`data_digest`·`data_present`)에 남기고 값 원문은 E² 밖으로 내보내지 않는다.
  비로그인 사건은 계정 라벨·결속 참조가 비어 있다. 기존 목적의 저널 행 정본 바이트는 바뀌지 않는다(새 칸은 비면 빠짐).
- **순서**(`e3contract.RunVertical`): 표식 등록(E② 결속 확인용, 요청에 넣지 않음) → 다시 로그인 → 관리자·일반 회원 신원 → 관리자 기능 조회 →
  (관리자 정상·데이터 있음일 때만) 일반 회원 기능 조회 → (일반 회원이 정상으로 관리자와 같은 데이터를 받았을 때만) 비로그인 대조 → 일반 회원
  신원 재확인(같은 주체면 세션 결속, 관리자 주체면 세션 섞임). 앞 단계가 판정에 쓸 수 없으면 뒤 요청을 보내지 않는다. 모든 관찰은 저널 봉인본과 대조한다.
- **판정**: `oracle.EvaluateVertical`(bfla-oracle/v1). 확정은 정책 금지·읽기 전용·역할 진술·신원·세션 결속·관리자 데이터 digest 일치·비로그인 거부·
  오류/틀 아님·감사 완료가 모두 있을 때만이다. HTTP 200만으로, 관리자 메뉴 노출만으로 확정하지 않는다. 판정 행은 `resource_type=function`,
  `resource_ref=function:candidate-<id>`, 모델 태그 `program-e3`로 저장한다.
- **결과 요약**: 확정 → `confirmed/e3_confirmed`, 정상 허용 → `negative/e3_allowed`, 일반 회원 접근 거부 관찰(제품 사유 없음) → `insufficient/e3_access_denied`
  (취약점 없음 확정이 아님), 그 밖 → `insufficient/e3_undecidable`. 거부 뒤 일반 회원 신원을 다시 확인하지 못하면(세션 만료 등) 접근 거부로 적지 않는다.
- **화면**: 같은 선택 카드에서 기능 후보도 '선택 검증 · 프로그램 확정'이고 안내 문구만 "관리자 · 일반 회원 · 비로그인으로 조회만 해서 비교"다.
  정책 상자의 기능 질문에 '이 기능은 조회만 해요' 확인 칸을 두고(기존 `ckline` 모양), 관리자만인데 조회 전용 진술만 빠졌으면 바로 다시 묻는다.
  데이터 위치 후보가 있으면 같은 질문 안에 '관리자 전용 데이터 위치' 선택 칸(기존 `inp` 모양, 기본 '응답 본문 전체')을 두고, 확인한 정책 줄에 비교 위치를 적는다.
  위치가 이 후보 응답 구조에 없어 대기면 바로 다시 묻는다.

## 6. 화면·보고서

- 후보 상세의 기존 '선택 검증' 카드를 그대로 쓰고(클래스·배치 유지), 정책 확인 API가 객체·기능 접근통제 후보라고 하면 제목을
  '선택 검증 · 프로그램 확정'으로, 버튼을 '이 후보 재현 검증'(`e3/v1`)으로 바꾼다. 상세 화면은 더 이상 정책 질문 상자를 먼저 띄우지 않는다:
  선택 뒤 조건 대기(step 1) 동안에만 같은 카드 안에 '권한 정책 확인' 상자(관찰·질문·남은 것)와 '조건 다시 확인' 버튼을 보인다(같은 요청 키로
  다시 보내면 새 이력 없이 관리 API가 다시 예약하고 준비 서비스가 조건을 다시 본다 — 계정 역할·선언을 고친 뒤 쓰는 길). 완료 판정은 '확정 · 프로그램(E③)'·
  '정책상 허용 · 프로그램(E③)'·'판단 불가 · 근거 부족' 딱지로, 모델 판정과 따로 센다. 조건 대기·실행 중에는 기존 '검증 취소' 버튼(§4-2)이 같은 자리에 보인다.
- 보고서(D4 구현): 원본 보고서의 후보 항목 하나가 발견 하나다. 그 항목에 아래를 투영한다(작업대 선택 검증 칸·HTML·DOCX가 같은 문구).
  - **분류**: 접근통제 후보마다 분류 하나(§6-1). 후속 실행을 열었으면 그 실행이 실제로 비교한 분류(출처 '재현 검증이 실제로 비교한 종류'),
    아니면 후보 표기에서 유도한 분류(출처 '최초 후보 표기(미검증)'). 미검증 분류 이름은 '위반'을 단정하지 않게 '… 권한 위반 의심'으로
    적는다(예: 'BFLA(기능 수준 권한 위반 의심) — 최초 후보 표기(미검증)'). 집계 열쇠는 유형 이름 그대로다.
  - **상태**(지시 §27 표): 고르지 않음 → '취약 의심 · 미재현', 선택 뒤 대기·실행 → '검토 중', 완료 판정 → '확정 · 프로그램(E③)'·
    '정책상 허용 · 프로그램(E③)'·'판단 불가 · 근거 부족'(작업대 딱지와 같은 말), 운영자 취소(`user_cancelled`, §4-2) → '취약 의심 · 미재현(운영자가 후속 검토를 취소함)', 그 밖에 판정 없이 끝남(실패·취소·만료) → '판단 불가 · 후속 검토가 판정 없이
    끝남(취약 의심 유지)'.
  - **적용 정책**: 후속 실행을 열 때 실행 결속 행에 남긴 판(선택지·조회 전용·재사용·출처·확인자·시각). 진술일 뿐 송신 승인·확정이 아니다.
  - **재현 요청**: 실행을 열었으면 '후속 작업 #N에서 새 실행으로 다시 확인'(저장 근거만으로 판정하지 않음, 요청·감사 근거는 그 작업의 E② 기록),
    아니면 '새 재현 요청 없음'. **사유**는 고정 어휘 문구와 코드를 함께.
  - **현재 판정**: 완료 판정을 그 항목의 현재 판정으로 투영한다(`confirmed` → 확정·검증 방법 `selected_access_review_e3`·위험도 미평가,
    `negative` → 프로그램 부정, `insufficient` → 판단 불가). 최초 판정(`insufficient / selected_verification_required`)은 '최초 자동 검증'
    칸에 따로 남고 저장값은 바꾸지 않는다. 모델 판정(`llm/v1`)과 따로 센다. 작업대 취약점 목록 · 후보 '판정' 칸 · 판정 요약 수도 같은 투영을
    쓴다(웹 `diagnosticOutcome`이 후보 항목의 `selected_access_review_e3`·관찰 검증 확정을 확정으로, `selected_model_review_v1`의
    `model_supported`를 검토 필요로 센다 — 서버가 보내지 않는 조합은 지금처럼 결과 불명). 이 처리 전에는 후속 확정이 작업대에서 '결과 불명'과
    '판정 또는 증거 정보를 확인하지 못했어요'로 보였다(작업 16 화면 확인, 2026-12-02).
  - **현재 판정 근거 시도(팀 결정 2026-12-02)**: 같은 후보를 여러 번 고르면 **대상을 실제로 다시 본 시도(결정 시도)만** 현재 판정을 바꾼다.
    결정 시도는 `completed`이고 사유가 `e3_confirmed`·`e3_allowed`·`e3_access_denied`·`e3_undecidable`이며 완료 결과(§2)의
    `e3_target_observed`가 거짓이 아닌 것이다(결정안 §5 — 결과가 없는 옛 행은 사유로만 본다). 대기·실행 중, 실행 전
    실패(리셋 확인 없음·승인 만료 등), `execution_failed`·`execution_interrupted`, 운영자 취소, 만료, 송신 없이 끝난 완료
    (`e3_not_run`)·요청을 보냈지만 B 비교까지 가지 못한 판단 불가(`e3_undecidable`·관찰 거짓)·후보가 선언과 안 이어진 완료
    (`e3_candidate_unlinked`)·B 거부 뒤 신원 재확인 실패
    (`e3_recheck_session_expired`·`e3_recheck_unverified`)는 관찰이 없으므로 앞선 결정 시도를 그대로 둔다(규칙 5: 미실행을
    결과처럼 기록하지 않음). 보고서는 그 시도를 '그 뒤 재현 검증 (현재 판정 안 바꿈)' 줄로, 현재 근거 앞의 결정 시도를 '이전 재현 검증 판정
    — 이후 재현 검증으로 현재 집계에서 제외' 줄로 따로 싣는다(HTML·DOCX). 결정 시도가 하나도 없으면 최근 요청 그대로다. 그 후보의 더 최근
    요청이 다른 방법이면 e3/v1을 투영하지 않는다. 고르는 규칙은 DB 함수 `diagnostic_candidate_access_review_decisive` 하나이고 보고서·작업대
    분류 조회·자동 이행점검 입력·후속 검토 지도가 같이 쓴다. 저장값·이력은 바꾸지 않는다. 선택 검증 이력 응답은 같은 함수로 고른 근거 시도 ID를
    `access_decisive_id`로 싣는다(화면이 사유 목록으로 규칙을 다시 만들지 않게). 작업대 선택 검증 카드는 최근 시도를 위에 보이고, 이 값이 최근
    시도가 아니면 그 아래 '현재 판정은 이전 재현 검증(<시각> · <판정>) 그대로예요' 한 줄(진행 중이면 '끝나기 전까지')과 이력 줄의 '현재 판정
    근거' 딱지를 둔다. 근거 시도가 이 쪽 이력에 없으면 시각·판정 없이 말하고, 값이 없으면 아무것도 덧붙이지 않는다. 고친 뒤 확인은 이행점검 몫이다 — 선택 검증을 다시 돌려 접근 거부가 나오면 그 시도가 현재 판정이 되고 그 후보의 이행점검 결과는
    '원래 판정 확인 안 됨'이 된다.
    E③ 판정 결과의 `target_observed`는 **B 쪽 비교 조회**(수평 교차 조회의 B, 읽기 기반 객체 조회의 B, 기능 조회의 일반 회원)가
    완결 응답을 받고 저널 대조까지 마친 경우에만 참이다(거부 응답 관찰도 참). 생성·A 조회·관리자 조회·신원 확인만 관찰되고 B 비교가
    나가지 않았거나 끝나지 않은 반쪽 재검토(A 표식 미관찰·A 비정상·소유 근거 없음·관리자 비정상·B 미송신·B 결과 불명)는 거짓이다
    (#1103 리뷰 2026-12-05). B 비교가 거부(401·403·404)로 관찰됐어도 그 뒤 B 신원 재확인이 실패하면(제품 사유
    `product_session_expired`·`product_cross_denial_unverified`·`product_unprivileged_denial_unverified`) 거짓이다. 재확인은 거부가 대상이
    고쳐져서인지 우리 세션이 만료돼서인지 가리려는 것이라, 실패하면 대상이 달라졌다는 근거가 없다. B가 열린 뒤의 재확인 실패는 대상
    동작을 본 것이라 참이다(판단 불가 결정 시도). 이 값이 거짓이면 판정 값과 관계없이, 재확인 실패면
    `e3_recheck_session_expired`·`e3_recheck_unverified`로, 실제로 보낸 요청이 있으면 `e3_undecidable`(관찰 거짓)과 그 사유로, 하나도
    보내지 못했으면 `e3_not_run`으로 요약해 앞선 판정을 유지한다(결정안 §5). 보고서는 그 시도를 '그 뒤 재현 검증 (현재 판정
    안 바꿈)' 줄에 사유 문구와 함께 싣고, 작업대 카드는 최근 시도 사유와 '현재 판정은 이전 재현 검증 … 그대로예요' 줄을 보인다. 참인 `undecidable`은
    `e3_undecidable` 결정 시도로 앞선 판정을 대체한다.
    완료 결과는 이력 응답 각 시도의 `latest.access_result`(`oracle_value`·`target_observed`·`target_sent`·`oracle_reasons`·
    `product_reasons`)로 나가고, 작업대 카드는 '재현 검증 근거: <비교 조회까지 관찰함 | 요청을 보냈지만 비교 조회까지 가지 못함 | 대상에
    요청을 보내지 못함> · <사유 문구 (코드)> …'를, 보고서는 '재현 검증 근거 (E③)' 칸(HTML·DOCX)과 '그 뒤 재현 검증' 줄에 같은 글을 싣는다.
  - **한 번만 센다**: 같은 발견은 원본 보고서의 이 항목으로만 센다. 후속 task 보고서는 'candidate-M의 후속 검토 — 판정은 원본 보고서에서
    한 번만 집계, 이 수치는 근거 확인용'이라고 원본을 가리킨다. 후속 작업은 제품 준비 서비스만 만들므로 이 안내는 제품 보고서 결속이
    있을 때만 찾는다(최소 보고서 역할의 조회 권한은 그대로).
  - **이행점검**: `remediation_followup`에서 후속 `negative`는 그 후보의 정상 허용 판정이지 원래 조치의 수정 확인 근거가 아니다.
    비교 가능한 새 관찰이 없으면 이행점검 발견 목록에서 빼고 원래 조치는 증거 부족으로 남긴다.
  - **자동 이행점검 입력(작업 16)**: 후속 `confirmed`가 투영된 원본 후보 항목(`candidate-N`)은 별도 프로그램 이행점검(remediation-followup-program)
    입력이 된다. 그 후보의 현재 판정 근거 시도(위 결정 시도)가 `confirmed`이고 실행 결속이 `bola`이며, 후속 task에 같은 run으로 제품 발급한 확정
    판정 중 `candidate_refs`가 이 후보를 가리키는 것이 정확히 하나일 때만이다(DB 함수 `remediation_followup_access_review_verdict`). 재현은 그
    후속 회차의 보호 입력으로 하고, 원래 작업의 승인·범위·제외 경로는 그대로 본다. 선택 재현 검증과 이행점검은 다른 요청·실행이다.
  - **접근통제 지도**: 원래 작업 지도 아래에 후보마다 현재 판정 근거 시도가 수평(`bola`)이면 그 후속 회차의 지도를 보인다(product-access-map §2.5).

### 6-1. 분류(D4) — `bola`·`bfla`, IDOR는 세부 표시

| 코드 | 뜻 | 정하는 곳 |
|---|---|---|
| `bola` | 객체 수준 권한 위반(기본 유형) | 객체 수평 확정(후속 실행), 또는 후보 표기가 객체 수준 접근통제 |
| `bola` + `direct_object_reference=true` | 그중 직접 객체 참조(IDOR) — **세부 표시, 따로 세지 않음** | 객체 수평 확정은 `{id}` 경로로 읽으므로 항상, 후보 표기는 'IDOR·직접 객체'라고 적었을 때 |
| `bfla` | 기능 수준 권한 위반(IDOR 세부 표시 없음) | 기능 수직 비교(§5), 또는 후보 표기가 기능 수준 |

- 저장: 후보 `vulnclass`·E③ 판정 저장은 그대로다. 후속 실행 결속 행(`diagnostic_candidate_access_review_executions`)에 `access_class`·
  `direct_object_reference`와 적용 정책 요약(`policy_choice`·`policy_read_only`·`policy_reused`·`policy_origin`(`operator`|`declaration`)·
  `policy_stated_by`·`policy_stated_at`)을 실행을 열 때 한 번 남긴다(트리거가 새 행에 `access_class`를 요구하고, 저장소 CHECK가
  나머지 적용 칸의 누락·어긋난 조합을 거부 —
  BFLA+IDOR, 객체 수준의 조회 전용 진술, 조회 전용 진술이 없는 BFLA, 분류와 다른 정책 선택지, 선언 출처인데 소유자 전용 아님,
  `unknown` 정책). 이 칸이 생기기 전 시험 판의 행은 비어 있고,
  보고서는 후보 표기 분류와 '적용 정책 기록 없음'으로 보인다.
- 비교 방향(결정안 §1): 같은 행에 `read_direction`(`declaration`|`observation`)·`owner_account_label`·`cross_account_label`을 같이 남긴다.
  객체 수준(`bola`)만이고 셋이 같이 있거나 같이 없다(CHECK: 닫힌 값·시험 계정 라벨 모양·두 라벨 다름, `bfla`에는 없음). 새 `bola` 행은 결속
  트리거가 방향을 요구하고, 이 칸이 생기기 전 행은 비어 있다(방향을 보이지 않음). 보고서 '비교한 계정 방향' 한 줄과 관리 API
  `access_class.read_direction`(`{direction, owner_account_label, cross_account_label}`, 분류와 같은 결정 시도 행)·작업대 카드 한 줄이 같은
  문구다. 후속 회차 지도·판정 목록은 그 task의 실행 기록이 `observation`이고 라벨 짝이 그 회차 동결 선언 짝을 뒤집은 것이면 소유·교차 주체를
  그 방향으로 보인다. 실행 기록의 선언 digest 또는 라벨 짝이 그 회차 동결본과 맞지 않으면 무결성 실패로 보이지 않는다([product-access-map](product-access-map.md) §2.2).
- 집계: 분류별 '후보 n건 · 프로그램 확정 m건'(원본 후보 하나 한 번). 제품 E③ 판정 행의 유형 집계도 자원 종류로 나눈다(`function` → BFLA,
  그 밖 → BOLA·세부 IDOR). 둘 다 아래 '보이는 분류'를 쓴다.
- **보이는 분류 `anonymous_open`**([결정안](../unauthenticated-owner-data-decision.md) §3·§7, 2026-12-09): 결속 칸 `access_class`는 판정 전에
  "무엇을 비교했나"를 적는 칸이라 객체 수평 비교면 늘 `bola`다. 보고서·작업대에 보이는 분류는 현재 판정 근거 시도(결정 시도)의 오라클 사유에
  `object_anonymous_owner_data_exposed`(소유자 전용 자원이 인증 없이 열림)가 있으면 `anonymous_open`이고(직접 객체 참조 표시 없음, BOLA로
  부르지 않음), 그 밖에는 결속 분류 그대로다(`report.AccessClassShown`). 보고서 항목 딱지·HTML·DOCX·분류별 집계·제품 판정 행 유형 집계,
  관리 API `access_class.class`(작업대 분류 칸)가 같은 값을 쓴다. 비교 방향(`read_direction`)은 결속 그대로 보인다. `anonymous_open`은 결속 칸·
  저장소 CHECK에는 쓰지 않는다. 기대 표 `report/testdata/access_class_shown.json`을 보고서·작업대 시험이 같이 읽는다. 문구는 초안(재상 확인 대기).
- 표준 대응(참고, 코드에 두지 않음): `bola` ↔ OWASP API Security Top 10 2023 API1(Broken Object Level Authorization), 세부 IDOR ↔
  CWE-639(Authorization Bypass Through User-Controlled Key); `bfla` ↔ API5(Broken Function Level Authorization), CWE-285(Improper
  Authorization). 범용 CWE·OWASP·CVSS 체계는 별도 작업이다.

## 7. 열린 결정

- R1: §4-1·§4-1-1로 구현(선언 `read.owner_path`·`item_path`/`item_id_field` + `e3_object_read` + `bola-read-oracle/v2`, 쿼리 ID·정준 인코딩 ID·배열
  원소 선택). 남은 것: 쿼리 원문을 기록하기 전 회차의 쿼리 ID 후보(값이 없어 판단 불가), 정준이 아닌 인코딩·인코딩한 `/`·`\`·`%`·`.` ID, 소유자가
  여럿이거나 공유 목록인 응답(소유 미확인으로 남김).
- R4: §5로 구현(원본 응답 구조에서 고른 관리자 전용 데이터 위치를 정책 답으로 동결, 관찰한 구체 가변 경로, 정준 쿼리 기능 + 반사·bool 배제).
  남은 것: 배열 원소 안 위치(`[]`), 데이터 위치 후보를 낼 수 없는 응답(근거 미기록 이전 행·잘린 응답 — 본문 전체 비교만), 같은 기능의 다른 가변 값으로
  넓히기(하지 않음). 실제 VAmPI 관리자 조회 기능 종단 시험은 합성 픽스처 결과를 따로 적는다.
- R2: 후속 실행 시간·요청 상한(지금은 설치 회차 상한과 600초 중 짧은 쪽 + 원본 승인 범위 그대로의 E③ 몫 공식).
- R3: §4-2로 구현(선택 대기·실행 중 취소). 남은 것: 취소 뒤 같은 요청 키로 다시 고르는 길(지금은 새 선택).
- R5(결정안, 리뷰 전 — 구현 안 함): 읽기 비교의 소유·교차 역할을 원본 관찰에서 정하기, 후보 종류를 후보 도구의 칸으로 받기, 판단 불가의
  실제 사유 싣기. [결정안](../access-review-followup-decision.md) §1·§2·§5. 낱말 ID의 종류 맞춤을 표식 종류로 넓히는 안(§3)은 보류했다
  (값 주인 기록이 고정 형제 경로를 거르지 못함).

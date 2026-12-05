# 사용자 선택형 접근통제 후속 검토 계약 (e3/v1, 초안)

상태: **초안(이동찬 작성, 최민준 리뷰 요청)**. 사용자 확정 UX(지시서 "JinDo 최종 UX 기반 다중 계정 진단 및 사용자 선택형 취약점 재현·판정", 2026-12-01)의
"최초 진단은 자율, 후속 재현은 사용자가 고른 후보만"을 E③ 수평 확정(BOLA·IDOR)에 적용한다. BFLA(D1)는 같은 틀의 별도 방법으로 뒤에 붙인다.
연결: [E③ 제품 확정 인터페이스](e3-product-confirmation-interface.md), [선택 후보 검증](selected-candidate-llm-verification.md),
[후보별 접근통제 정책 확인](access-policy-confirmation.md), [다중 계정](multi-account-authorization.md).

## 1. 최초 진단과 후속 검토의 분리

- **최초 진단**(일반 제품 회차): 탐색·로그인·Planner·Worker의 실제 진단 요청과 계정별 권한 비교를 기존 승인·E② 통제 그대로 한다. 발견은 취약 의심
  후보로 저장한다. **최초 회차는 E③ 확정 단계를 돌리지 않는다**: 회차 발급 때 정책 선언을 동결하지 않고 E③ 목적 규칙·E③ 몫(요청·시간)을 예약하지
  않으며, 시작 때 E③ 리셋 게이트도 보지 않는다(E③ 쓰기가 없으므로). 확정 단계 훅은 선언이 동결되지 않은 회차와 같이 요청 0으로 꺼진다
  (`disabled`, 기존 사유 그대로). 최초 회차 마감·감사 봉인·drain·결과 저장은 그대로다.
- **후속 검토**(이 계약): 최초 회차가 정상 완료된 뒤 운영자가 후보 하나를 고르면(`POST …/verifications` `method: "e3/v1"`) 그 후보만 새 실행
  (새 task/run, 새 E② 권한·예산·감사)으로 E③ 수평 확정을 돈다. 고르지 않은 후보는 어떤 진입점(API·복구·감독자)으로도 후속 송신이 없다.
- 평가 전용 경로(등록 GET `transmit`·`evidencebind`)와 과거 저장 판정은 바꾸지 않는다.

## 2. 선택 요청 (기존 선택 검증 표 재사용)

- `diagnostic_candidate_verification_requests.method`에 `e3/v1`을 더한다. 요청 키 멱등, 원본 후보 task·run·evidence digest 결속,
  불변 이력은 기존 표 규칙 그대로다.
- 받을 수 있는 후보: 최초 회차가 정상 완료(`completed`)한 selected 회차이고 후보 판정이 `selected_verification_required`이며, 객체 수준
  접근통제 후보(`access-policy-confirmation` §2 종류 `object`, `server.AccessReviewCandidate`)인 것. selected 회차가 아니면
  `409 selected_verification_method_required`, 객체 접근통제 후보가 아니면 `409 access_review_not_applicable`, 근거 판본이 다르면
  `409 candidate_evidence_changed`, 같은 후보에 끝나지 않은 요청이 있으면 `409 verification_already_pending`이다. 같은 IDOR 후보의 모델
  선택 검증(`llm/v1`)은 지금처럼 `409 idor_requires_e3`로 닫혀 있다.
- 저장은 선택 기록뿐이다(대상·모델 송신 권한 없음). 저장 뒤 관리 API가 준비 서비스에 `access_review_schedule`(요청 번호·근거 digest)을
  보낸다. 연결이 실패해도 선택은 남고, 정책 답변·재시작 복구가 다시 예약한다.
- 사건 단계(`e3/v1`, 트리거가 강제):

| step | process_state | 작성자 | 뜻 |
|---|---|---|---|
| 1 | requested | product_api | 운영자 선택(선택 기록) |
| 2 | running / failed / cancelled | product_runtime (cancelled는 api도) | 후속 실행 시작(`execution_ref` = 후속 run_ref, 실행 행 필수) 또는 시작 전 실패·취소 |
| 3 | completed / failed / cancelled / expired | product_runtime | 판정(verdict: confirmed·negative·insufficient) 또는 종료 |

  `completed`의 verdict는 E③ 오라클 값의 요약이다(사유 고정): confirmed→confirmed(`e3_confirmed`), allowed(정상 허용)→negative
  (`e3_allowed`), suspected·undecidable→insufficient(`e3_undecidable`). 확정 단계가 끝나지 않았으면(꺼짐·끊김) insufficient(`e3_not_run`),
  끝났지만 고른 후보가 선언 종류 하나와 이어지지 않았으면 insufficient(`e3_candidate_unlinked`)다. 실행을 연 뒤 실패는 step 3
  failed·cancelled·expired(`execution_failed`), 재시작 복구는 failed(`execution_interrupted`), 실행을 열기 전 실패는 step 2 failed(사유:
  `execution_failed` 또는 리셋 게이트 거절 사유)다. 실제 판정 행(정책·신원·데이터 검사·근거)은 E③ 판정 저장소(`product_verdicts`, 후속
  task, `model_tag` = `program-e3`)에 있고 `candidate_refs`가 원본 후보(`candidate-<id>`)를 가리킨다.
- 실행 결속 표 `diagnostic_candidate_access_review_executions`(요청당 하나: 후속 task·run_ref·scope digest·선언 digest·정책 digest). 계획·결정이
  없는 방법이라 기존 실행 표와 따로 둔다. 실행 역할만 INSERT, 관리 API는 SELECT. 트리거가 e3/v1·step 1·원본과 다른 아직 시작 전 task를 강제한다.
- 시작 전 조건(서버가 매번 다시 본다, 송신 없음): 대상 승인 유효, 원본 작업 소유·결속 유효, **현재 정책**(아래 §3)이 `owner_only`로 확인됨,
  지금 대상 판에 유효한 E③ 선언이 있고 그 종류의 조회 틀과 후보 경로 틀이 정확히 하나 맞음, 선언의 소유·교차 계정이 지금 자격 판에 `member`로
  진술됨(D2·D5), 대상 등록에 쓰기 동의·리셋 가능 표시가 있음(표식 생성은 상태 변경). 하나라도 없으면 step 1에 머물고 정책 확인 GET
  (`…/access-policy`)의 `missing`이 대기 사유를 준다(`policy_unresolved`(정책 필요·모름)·`policy_not_owner_only`·`policy_conflict`·
  `declaration_missing`·`declaration_type_unmatched`·`accounts_unconfirmed`·`write_consent_missing`·`target_not_approved`), 모두 갖춰지면
  `verification_ready: true`다(송신 승인 아님 — 실행은 선택이 있을 때만, 준비 서비스가 다시 본다). 대기는 판정이 아니다.

## 3. 정책 (확인 뒤 재사용, 답변은 송신 승인이 아님)

- 정책 질문은 **후보를 고른 뒤** 필요할 때만 보인다(`access-policy-confirmation` §6 API 그대로, 화면은 선택 카드 안).
- 현재 정책은 대상 단위 정책 저널(`access-policies`)의 지금 판, 또는 지금 E③ 선언의 그 종류 `sharing: owner_only`(운영자가 선언에서 이미 확인한
  규칙 — 재사용, 다시 묻지 않음, 정책 표시 ID `decl-<선언 digest 앞 32자리>`, 저널 판이 아니어서 그 답을 바꿀 때 `supersedes`로 쓰지 않는다).
  둘이 충돌하면(정책 저널은 public·공유인데 선언은 owner_only 등) 시작하지 않는다(`policy_conflict`). 저널 답이 '잘 모르겠어요'면 선언이 있어도
  재사용하지 않고 정책 질문을 그대로 둔다.
- 정책 답변은 후속 검토에 결속되고 과거 회차의 동결 정책을 바꾸지 않는다. 저장 관찰만으로 과거 회차를 소급 확정하지 않는다(정책 유효 시점이
  관찰 뒤이므로 오라클 정책 검사가 통과하지 않는다) — 그래서 이 방법은 늘 새 후속 실행에서 판정한다.

## 4. 후속 실행

- 준비 서비스가 step 1 요청 하나를 받아 조건(§2)을 다시 보고, 설치 예산을 선택 요청 하나 몫으로 예약한 뒤(기존 선택 검증과 같은 예약·환불 없음)
  새 task(`PrepareFirstDiagnosisTask`)와 새 회차(`job e3-review-<request>-<digest16>`)를 발급한다: 원본과 같은 대상 승인 범위의 일반 규칙 +
  지금 선언을 동결한 E③ 목적 규칙 + E③ 몫 + 결속 계정(지금 자격·역할) + 세대·인스턴스 참조. 대상 리셋 게이트(E③ 쓰기 기록)를 이 실행 시작 때 본다.
- 실행 결속과 step 2 running을 한 트랜잭션에 남긴 뒤에만 권한을 발급하고 송신을 연다. 실행 시간은 설치 회차 상한과 600초 중 짧은 쪽, 모델 예산은 0이다.
  감독자(`server.AccessReviewSupervisor`)는 송신마다 요청이 e3/v1·step 2 running이고 실행 행의 후속 task·run_ref·scope digest가 지금 E② 범위와
  같으며 원본 작업 소유·대상 승인이 유효한지 다시 본다.
- 실행은 모델 없이 프로그램 intent 하나로 E② 임대를 잡고(`PrepareWork`), 임대를 잡자마자 모델 단계를 닫아(`CloseModelStage`) 확정 단계(E③ 목적)
  요청만 나가게 한 뒤, 그 임대의 실행·계정 결속으로 E③ 확정 단계를 한 번 돈다. 계정 세션은
  저장된 배운 방법으로 다시 로그인한다(기존 확정 단계 학습 로그인 재사용 — 모델 로그인 계약 §6-1). 배운 방법이 없거나 실패하면 그 계정은
  `test_accounts_unavailable`로 꺼진다(새 로그인 방법을 지어내지 않음).
- `Input.Candidates`에는 고른 후보 하나만 넣는다. 판정은 기존 오라클·E² 감사 근거 그대로, 판정 행은 후속 task로 저장되고 `candidate_refs`가
  원본 후보를 가리킨다. 사용자 승인 모드면 E③ 생성 요청의 요청별 승인이 그대로 필요하다.
- 결과 불명 요청은 다시 보내지 않는다. 재시작 때 step 2 `running`은 `failed/execution_interrupted`로 닫고 다시 보내지 않는다. step 1 요청은
  복구가 조건을 다시 보고서만 시작한다(선택되지 않은 후보는 행이 없어 시작될 수 없다).
- 표식 생성은 상태 변경이다: 대상 등록의 쓰기 동의·리셋 가능 표시가 있고 선언이 생성 경로를 정한 소유·폐기 가능 환경에서만 돈다(기존 E③ 조건 1).
  실제 운영 대상의 기존 주문을 읽기만으로 확정하는 경로(읽기 기반 수평 확정)는 이 판에 없다(열린 결정 R1).

## 5. 화면·보고서

- 후보 상세의 기존 '선택 검증' 카드를 그대로 쓰고(클래스·배치 유지), 정책 확인 API가 객체 접근통제 후보라고 하면 제목을
  '선택 검증 · 프로그램 확정'으로, 버튼을 '이 후보 재현 검증'(`e3/v1`)으로 바꾼다. 상세 화면은 더 이상 정책 질문 상자를 먼저 띄우지 않는다:
  선택 뒤 조건 대기(step 1) 동안에만 같은 카드 안에 '권한 정책 확인' 상자(관찰·질문·남은 것)와 '조건 다시 확인' 버튼을 보인다(같은 요청 키로
  다시 보내면 새 이력 없이 관리 API가 다시 예약하고 준비 서비스가 조건을 다시 본다 — 계정 역할·선언을 고친 뒤 쓰는 길). 완료 판정은 '확정 · 프로그램(E③)'·
  '정상 허용 · 프로그램(E③)'·'판단 불가 · 근거 부족' 딱지로, 모델 판정과 따로 센다. 후속 검토 취소 버튼은 이 판에 없다.
- 보고서(이 판): 원본 보고서는 선택 이력(방법 `e3/v1`·상태·판정 요약·사유)만 싣고 후보 결과 칸(검토 필요)은 최초 회차 그대로 둔다 — 같은 발견을
  두 번 세지 않으려고 프로그램 판정은 후속 task의 E③ 판정 행에만 있다. 원본 후보 항목에 적용 정책·후속 판정·BOLA/IDOR/BFLA 분류를 묶어
  투영하는 것은 보고서 단계(D4)다.

## 6. 열린 결정

- R1: 실제 운영 대상의 기존 객체를 읽기만으로 수평 확정(소유 근거·소유자 전용 데이터를 E② 안에서 비교하는 새 프로그램 목적). D1(BFLA)과 같은 종류.
- R2: 후속 실행 시간·요청 상한(지금은 설치 회차 상한과 600초 중 짧은 쪽 + 원본 승인 범위 그대로의 E③ 몫 공식).
- R3: 후속 검토 취소(지금은 선택 대기·실행 중 취소 API 없음 — 실행은 시간 상한으로 끝남).

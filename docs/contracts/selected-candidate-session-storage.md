# 선택 후보 범용 재현 검증 세션 저장 계약 (`llm/v2`)

상태: **저장 경계(PR2)와 실행 역할 런타임(PR3a)까지 구현, 관리 API 미연결.** 실행 역할은 §6대로 이 표를 쓰지만, 관리 API가 아직 `llm/v2` 요청·라운드 계획·결정·답을 만들지 않으므로(PR3b) 지금 제품 동작은 `llm/v1` 그대로다. 관리 API 연결(PR3b)과 화면(PR4) 전에는 세션이 제품에서 동작한다고 말하지 않는다.

관련: 엔진 설계와 피드백 루프는 범용 재현 검증 엔진 계약(PR #1224, `docs/contracts/selected-candidate-generic-verification.md`), `llm/v1` 저장은 [비 IDOR 선택 검증](selected-candidate-llm-verification.md).

## 1. 원칙

- 요청 하나가 세션 하나다. 방법 이름은 `llm/v2`, 사건 규칙 판본은 `selected/llm-v2`다.
- 모든 표는 추가만 된다. 수정·삭제 권한이 없고, 결속 트리거가 세션의 **최신 사건**과 이어진 행만 받는다. 같은 요청의 사건·결속 INSERT는 요청 행 잠금으로 직렬화한다.
- 이 표들은 송신 권한을 주지 않는다. 대상 송신은 라운드 계획의 정확한 digest에 대한 운영자 결정과 보호 실행기의 E② 발급으로만 일어난다. 반복 편의를 위한 포괄 승인은 없다.
- 결과 불명 송신·모델 호출은 다시 보내지 않는다. 재시작 때 모델 호출 중·송신 중 세션은 실행 역할이 실패 사건으로 끝낸다(PR3 복구가 쓴다).
- `llm/v1`·`active/v1`·`stored/v1`·`e3/v1`의 표·트리거 의미는 바꾸지 않는다. 사건 표의 새 `round` 칸은 `llm/v2` 사건에만 있고(다른 방법은 NULL이어야 함), 판정 표의 모델 호출 칸은 `llm/v1`에서 계속 1이어야 한다.

## 2. 표

| 표 | 키 | 쓰는 역할 | 내용 |
|---|---|---|---|
| `diagnostic_candidate_verification_hypotheses` | (요청, 판본) | 실행 | 프로그램이 판본 규칙을 통과시킨 가설 판본. 판본은 1부터 하나씩, 모델 호출 하나에 하나까지(`review_seq` 고유) |
| `diagnostic_candidate_verification_reviews` | (요청, 번호) | 실행 | 모델 호출 하나 = 검토 하나. 모델 출력(`proposal`), 프로그램 전이(`transition`: 다음 단계·사실 검토·뺀 행동·결론), `next`, 사용량. 세션은 한 모델 설정(`profile_id`)으로만 돈다 |
| `diagnostic_candidate_verification_round_plans` | (요청, 라운드) | 관리 API | 라운드 계획. 바로 앞 검토의 전이 digest(`review_digest`)·라운드 번호·원본 후보·대상 판본에 묶이고 만료가 있다 |
| `diagnostic_candidate_verification_round_decisions` | (요청, 라운드) | 관리 API | 그 라운드 계획 digest에 대한 요청자 본인의 승인·거절 |
| `diagnostic_candidate_verification_round_executions` | (요청, 라운드) | 실행 | 승인된 라운드 하나 = 새 후속 task 하나. 원본 task·다른 라운드·기존 방법 실행의 task를 다시 쓰지 않는다. 기존 방법도 이미 `llm/v2`에 결속된 task는 쓰지 못한다 |
| `diagnostic_candidate_verification_round_answers` | (요청, 질문 번호) | 관리 API | 운영자 업무 답변(진술, 송신 승인 아님). 질문을 묻고 기다린 검토에 묶이고, 질문·답 digest를 저장 경계에서 SHA-256(UTF-8)으로 다시 계산해 맞춘다 |
| `diagnostic_candidate_verification_verdicts`(기존) | 요청 | 실행 | 결론 검토의 전이 digest(`result.review_digest`)에 묶인 최종 판정. 사용량은 검토 행에만 두고 판정 행은 0이다(두 번 세지 않음) |
| `diagnostic_candidate_budget_reservations`(기존) | 요청 | 실행 | 세션 예산을 시작 때 한 번 예약한다(라운드마다 새로 받지 않음). 세션 상한은 엔진 계약 §9 |

크기 상한: 가설 16 KiB, 모델 출력·전이 각 32 KiB, 계획 8 KiB, 답 4096자. 라운드 0~8, 검토 번호·판본 1~16, 질문 1~4.

## 3. 사건 전이

단계는 앞 사건 바로 다음이고, 끝난 세션(완료·실패·취소·만료·거절) 뒤에는 사건이 없다. 괄호는 사건의 라운드다.

```
requested(0) → checking_stored_evidence(0, 모델 호출) → analysis_ready(0) | completed(0)
analysis_ready(r) → awaiting_approval(r+1, 계획) → approved(r+1) | rejected | expired
approved(r) → running(r, 실행 결속) → evidence_ready(r) → assessing(r, 모델 호출) → analysis_ready(r) | completed(r)
analysis_ready(r) → assessing(r, 운영자 답 뒤 재검토, 대상 요청 없음)
```

| 상태 | 앞 상태 | 쓰는 역할 | 결속 |
|---|---|---|---|
| `requested` | (1단계) | 관리 API | 라운드 0 |
| `checking_stored_evidence` | requested | 실행 | 라운드 0, 첫 모델 호출 |
| `analysis_ready` | checking·assessing | 실행 | 방금 끝난 호출의 검토가 있고 `next`가 `plan_round`·`await_operator` |
| `awaiting_approval` | analysis_ready | 관리 API | 라운드 +1, 최신 검토 `plan_round`에 묶인 만료 전 계획 |
| `approved`·`rejected` | awaiting_approval | 관리 API | 그 라운드 계획 digest의 같은 결정 행, 승인은 `approval_ref` 필수 |
| `running` | approved | 실행 | 그 라운드 실행 행(`run_ref` = `execution_ref`, 승인 사건 결속) |
| `evidence_ready` | running | 실행 | 같은 `execution_ref` |
| `assessing` | evidence_ready, 또는 analysis_ready | 실행 | 재검토는 최신 검토가 `await_operator`이고 그 검토에 묶인 답이 있을 때만 |
| `completed` | checking·assessing | 실행 | 방금 끝난 호출의 검토가 `conclude`이고 판정 행의 값이 완료 사건의 값과 같음, 판정 값 `unsupported` 금지 |
| `failed` | 끝나지 않은 모든 상태 | 실행 | — |
| `cancelled` | 관리 API: 요청·모델 호출 중·대기·계획 대기, 실행: 승인·실행·관찰·모델 호출 중 | 둘 | 결정이 난 계획은 취소하지 않음 |
| `expired` | 계획 대기(만료 시각 뒤, 결정 없음): 둘, 그 밖 진행 상태(세션 시간 상한): 실행 | 둘 | — |

모델 호출 수는 모델 호출 중 상태(`checking_stored_evidence`·`assessing`) 사건 수이고(`diagnostic_candidate_session_model_calls`), 검토 번호가 이 값과 같아야 하므로 호출 하나에 검토 하나다. 계획·답·판정은 **최신 검토**에만 묶인다.
계획·결정·만료 판정에는 호출자가 제출한 시각 대신 PostgreSQL 현재 시각을 쓴다. 승인 결정을 미커밋으로 둔 채 만료 사건을 쓰는 경우에도 요청 행 잠금 뒤 결정 유무를 다시 검사한다.

## 4. 권한

설치 GRANT(`productGrantRoles`): 관리 API는 계획·결정·답에 `SELECT, INSERT`, 가설·검토·실행 결속에 `SELECT`. 실행 역할은 반대다. 결속 트리거는 호출자 권한으로 상대 표를 읽으므로 서로 읽기만 준다. 수정·삭제·시퀀스 권한은 없다(식별자 열 없음).

## 5. 시험

`cmd/first-controlled-diagnosis/product_candidate_session_role_linux_test.go`(설치 역할·전용 PG):

- 정상 경로: 저장 근거 검토 → 라운드 1 계획·승인·실행·관찰 → 재검토가 질문 추가 → 운영자 답 → 재검토 → 결론. 모델 호출 3, 실행 라운드 1, 사용량은 검토 행 합.
- 의도한 거절(SQLSTATE 23514·42501): 역할 밖 쓰기(검토·계획·실행 결속), 판본 건너뛰기, 호출 하나에 검토 둘, 다른 검토·라운드에 묶인 계획, 다른 운영자·digest 결정, 결정 뒤 취소, 원본 task 재사용, 실행 결속 전 송신 상태, 실행 중 관리 API 취소, 질문 대기 중 계획, 답 없는 재검토, 질문 digest 불일치·다른 운영자·없는 질문 답, 다른 모델 설정 검토, 판정 없는 완료, 사용량 이중 집계 판정, 다른 검토에 묶인 판정, `unsupported` 완료, 끝난 뒤 사건, 라운드 없는 `llm/v2` 사건, 라운드 있는 `llm/v1` 사건, 결정 없는 거절, 거절 결정에 승인 사건, 만료 전 만료, 관리 API 실패 기록.
- 끝 상태: 거절·만료·실패·시작 전 취소, `llm/v2` 세션 예산 예약.
- 추가 반례: 판정 행과 완료 사건의 값 불일치, 미래 사건 시각으로 조기 만료, 만료 뒤 결정 시각 소급, 미커밋 승인과 만료의 동시 삽입, `llm/v2` task를 `active/v1`이 뒤늦게 재사용, 옛 CHECK 제약 업그레이드·반복 적용.

## 6. 실행 역할 런타임 (PR3a)

제품 실행 역할의 작업 세 개(`candidate_session_step`·`candidate_session_execute`·`candidate_session_cancel`, `diagnosisprep` 후보 작업 허용 목록)다. 관리 API(PR3b)가 부를 진입점이며, 지금은 복구만 이것을 부른다.

**모델 호출 단계**(`stepCandidateSession`, 일꾼은 요청당 하나, 시한 180초):

1. 원본 소유자 재인가(`AuthorizeTask`) → 설치 예산 한 번 예약(`ReserveCandidateBudget`, 세션 시작 때 예약한 것과 같아야 함) → 호출 하나짜리 모델 예산.
2. 모델 호출 상태 사건을 **먼저** 쓴다(`BeginCandidateSessionStep`: `requested → checking_stored_evidence`, `evidence_ready → assessing`, 답이 있는 `analysis_ready(await_operator) → assessing`). 그 밖 상태면 아무것도 쓰지 않고 `ErrCandidateSessionMoved`다.
3. 저장 기록에서 세션을 다시 만든다(`ReadCandidateSession`, repeatable read 읽기 전용): 사건 단계 연속·가설 digest·검토 번호 연속·전이 digest·한 모델 설정·한 예산·답 digest·라운드 계획 digest·봉인된 라운드 관찰(`checkCandidateRoundObservations`)을 다시 맞추고, 하나라도 어긋나면 `session_state_unavailable`로 끝낸다.
4. 세션 예산: 첫 검토 때 `JINDO_SELECTED_VERIFY_*`(엔진 계약 §9)를 설치 예산(요청·모델 호출·시간)으로 깎아 정하고, 깎은 값이 최소(모델 호출 2·60초)를 못 채우면 시작하지 않는다(`budget_unavailable`). 정한 값은 모든 검토 전이에 기록되고 이후 바뀌지 않는다(설정을 바꿔도 진행 중 세션은 그대로). 세션 시간은 모델 호출 중·송신 중·봉인 중 상태에 머문 시간만 센다(운영자 대기·승인 대기 제외).
5. 모델에 한 번 묻는다(`SelectedCandidateModel.Round`, 시스템 지시는 `claimverify.SystemPrompt`, 다시 보내지 않음). 호출 직전 최신 사건이 2의 사건 그대로인지, 누적 활동 시간 상한이 남았는지 다시 본다. 호출 문맥은 남은 세션 시간으로도 자른다.
6. 프로그램이 다음 단계를 정해(`DecideCandidateSessionStep` → `claimverify.Decide`) 한 트랜잭션으로 저장한다(`CompleteCandidateSessionStep`): 가설 판본(올라갔을 때만) → 검토 행(모델 출력·전이·사용량) → `analysis_ready`(사유 = `plan_round`·`await_operator`) 또는 판정 행 + `completed`. 저장 전 검토 수 = 모델 호출 사건 수, 누적 모델 호출·토큰·비용 ≤ 예약을 다시 본다.

**라운드를 계획할 수 없는 원본**: 원본 관찰이 없거나(`original_unavailable`) 원본이 익명임을 증명하지 못하면(계정 붙음·인증 문맥 불명, 9칸-2a `candidate_account_verification_unavailable`) `plan_round` 전이를 판단 불가 결론으로 바꾼다. 실행 역할도 저장 원본을 다시 읽어 같은 조건을 검사한다. 익명 실행으로 대신하지 않는다.

**판정 행**(`selected/session-verdict-v1`): 결론 출처를 게이트 v3(`reviewCandidateEvidence`, 역할·라운드는 세션 기록이 정함)과 `claimverify.GateConclusion`에 모두 통과시킨 값이다. 모델 결론은 `model_verdict`로 따로 남기고, 프로그램이 판단 불가로 바꾼 사유는 `blocked_reason`(완료 사건 사유와 같음)이다. `review_digest`는 결론 검토의 전이 digest, 사용량은 0이다.

**라운드 계획**(`candidate-round-plan/v1`, `makeCandidateRoundPlan` — 관리 API가 PR3b에서 쓴다): 최신 검토 전이의 행동만 쓴다. 조회(GET·HEAD)·정확 경로·행동 3개·실행 90초·승인 대기 10분·계획 8 KiB·라운드 8까지다. 역할은 프로그램이 정한다(원본 관찰과 같은 조건 = 재현, `normal_control` = 대조, 그 밖 = 보조). 지금 대상 범위·제외 경로 밖 행동은 빼고 `action_outside_approved_scope`로 남기며, 다 빠지면 계획이 없다.

**라운드 실행**(`executeCandidateSessionRound`, 시한 270초): 최신 사건이 그 digest의 `approved`가 아니면 아무것도 쓰지 않는다. 저장된 세션 상한의 남은 라운드·요청·모델 호출·활동 시간을 확인하고 계획을 지금 대상 범위로 다시 확인(`CandidateRoundPlanStillApproved`) → 새 후속 task 하나 → 실행 결속 + `running` 한 트랜잭션 → E② 발급(계정·인증 준비 없음, 발급 규칙이 계획 행동과 정확히 같아야 함) → 보호 실행기(`ExecuteSelectedCandidateActions`, llm/v1과 같은 발급·감독·봉인 경로) → 봉인 관찰 검사 뒤 `evidence_ready` → 이어서 재검토 단계. 실행 문맥은 남은 세션 시간으로도 자른다. 송신 직전 감독(`CandidateSessionExecutionSupervisor`)은 매 송신마다 최신 사건이 그 라운드의 `running`이고 계획이 최신 검토에 묶였으며 누적 활동 시간이 상한 안인지 본다.

**실패 사유**(끝난 세션에는 쓰지 않고, 기대한 단계와 최신 단계가 다르면 덮어쓰지 않음):

| 사유 | 경우 |
|---|---|
| `session_model_timeout` · `session_model_interrupted` | 단계 시한 · 취소·재시작(모델 호출 중) |
| `session_model_unavailable` | 모델 호출·연결 실패 |
| `session_model_output_invalid` · `session_proposal_rejected` | 모델 출력 형식 오류 · 판본 규칙 위반 제안 |
| `session_state_unavailable` | 저장 기록 재구성·결속 불일치 |
| `budget_unavailable` | 설치 예산 예약·세션 상한 설정 실패 |
| `candidate_execution_unavailable` · `candidate_execution_timeout` | 실행 중 재시작 · 결속 전 승인 만료 |

**재시작 복구**(`recoverCandidateSessions`, 기존 선택 검증 복구 뒤):

| 최신 상태 | 처리 |
|---|---|
| `requested` · `evidence_ready` · 답이 있는 `analysis_ready(await_operator)` | 모델 호출 단계 다시 예약(아직 아무것도 보내지 않음) |
| `checking_stored_evidence` · `assessing` | `failed/session_model_interrupted`(결과 불명 호출을 다시 보내지 않음) |
| `running`, 또는 실행 결속된 `approved` | 후속 task 해제 뒤 `failed/candidate_execution_unavailable`(다시 보내지 않음) |
| 실행 결속 전 `approved` | 계획 만료 뒤면 `expired/candidate_execution_timeout`, 아니면 실행 다시 예약 |
| 답 없는 `analysis_ready` · `awaiting_approval` · 끝난 세션 | 건드리지 않음 |

**시험**(개인 PG16, `-p 1`): `server/candidate_session_test.go`(계획 역할·범위·변조, 실행 역할의 계정·인증 불명 원본 재거절, 활동 시간, 결정·9칸-2a 변환, 게이트 v3 판정), `server/candidate_session_store_test.go`(합성 모델로 저장 검토 → 질문 → 답 → 재검토 → 판단 불가 결론, 재생·덮어쓰기 거절), `server/candidate_session_round_test.go`(봉인 원본으로 계획·결정·실행 결속·이중 결속 거절·감독·가짜 관찰 거절·실행 중 취소, 계정 원본 판단 불가), `server/candidate_verification_llm_run_linux_test.go`의 라운드 계획 실제 E² 실행(범위 안 1건 송신·범위 밖 0건), `cmd/.../candidate_session_step_test.go`(예산 상한·잔여 활동 시간·라운드 입구 반례·실패 사유), `cmd/.../candidate_session_recovery_linux_test.go`(설치 역할 복구).

## 7. 관리 API (PR3b)

관리 API(`product_api`)는 세션 기록을 쓰고 실행 역할 작업을 예약만 한다. 대상 송신·모델 호출을 직접 하지 않는다. 송신 여부는 실행 역할의 E②·감독이 실행 직전에 다시 정한다.

**켜기 설정** `JINDO_SELECTED_VERIFY_SESSION`(관리 API 환경 변수). `1`·`true`면 켬, 없음·빈 값·`0`·`false`면 끔(기본), 그 밖 값은 `503 candidate_session_config_invalid`(조용히 켜거나 끄지 않음). 꺼져 있으면 새 진행(요청 만들기·계획·승인·재검토)만 `409 candidate_session_disabled`이고 취소·거절·업무 답·조회는 받는다. 이미 승인된 라운드의 같은 승인 재시도와 재시작 복구는 새 승인으로 보지 않고 기존 계획 digest의 실행 예약을 같은 키로 다시 보낸다. 진행 중 세션까지 멈추려면 취소한다. 켜는 시점은 팀이 정하고, 켜려면 관리자가 Compose로 관리 API 컨테이너에 값을 넘긴다(이 PR은 Compose를 바꾸지 않음).

| 경로 | 본문 | 하는 일 |
|---|---|---|
| `POST …/verifications` | `method: "llm/v2"` | llm/v1과 같은 가드(선택 회차, IDOR·E③ 묶임 409, 접근통제 후보 409, 근거 digest, 진행 중 요청 409). 선택 검증 필요로 남은 후보만(`409 candidate_session_not_applicable`). 요청 행과 `requested(0)` 뒤 커밋하고 `candidate_session_step` 예약(실패면 503, 요청은 남아 재시작 복구가 다시 예약) |
| `POST …/{id}/plan` | `review_digest` | 최신 검토가 `plan_round`이고 지금 `analysis_ready`일 때 그 검토의 행동으로 라운드 계획을 저장하고 `awaiting_approval(r+1)`. 계정 붙은 원본 `409 candidate_account_verification_unavailable`, 예산 `409 candidate_session_budget_exhausted`(사유 칸), 검토 뒤 대상 범위가 바뀌어 행동이 다 빠지면 `409 candidate_round_plan_empty`(빠진 사유). 같은 검토로 다시 부르면 저장 계획을 돌려준다(지금도 승인 범위 안일 때만, 아니면 `409 verification_plan_changed`) |
| `POST …/{id}/decision` | `plan_digest`, `decision` | 그 digest 하나의 승인·거절 기록과 사건. 승인은 지금 대상 승인·예산을 다시 보고 `candidate_session_execute`(키 = 계획 digest) 예약만 한다. 같은 결정 되풀이는 같은 응답, 다른 결정은 `409 verification_already_decided`. 만료된 계획은 `expired`를 남기고 409 |
| `POST …/{id}/answers` | `review_digest`, `question_index`, `answer` | 최신 검토가 `await_operator`일 때 질문 하나에 답(진술, 송신 승인 아님). 같은 답 되풀이는 같은 응답, 다른 답은 `409 business_answer_conflict` |
| `POST …/{id}/reassess` | `review_digest` | 그 검토에 묶인 답이 있으면 모델 단계 예약(대상 요청 없음, 모델 1회). 답이 없으면 `409 business_answer_required`, 모델 호출 예산이 없으면 409 |
| `POST …/{id}/cancel` | (`plan_digest`) | 송신 전 상태와 모델 호출 중은 관리 API가 `cancelled`를 쓰고(모델 호출 중이면 뒤에 일꾼 중단 알림), `approved`·`running`·`evidence_ready`는 실행 역할 `candidate_session_cancel`에 넘긴다. 후보가 뒤에 E③에 묶이거나 근거가 바뀌어도 취소는 받는다 |

경로 분기: `/plan`·`/decision`·`/answers`·`/cancel`은 인증 뒤 요청 방법이 `llm/v2`일 때만 세션 처리로 간다. 다른 방법은 기존 처리 그대로다. `/reassess`는 세션 전용이다(다른 방법이면 404). 모든 처리는 작업 행·요청 행을 잠근 뒤 저장 기록으로 세션을 다시 만들고(§5와 같은 재구성), 커밋 직전에 같은 사용자·작업 권한을 다시 확인한다. 요청자가 아닌 사용자는 403이다.

**빈 계획 처리(결정 3 변경)**: 지금 대상 범위 밖 행동은 모델 검토를 저장하기 전 실행 역할의 검토 단계가 빼고 `ReasonActionOutsideScope`를 전이의 빠진 행동에 남긴다. 다음 모델 입력이 그 사유를 본다. 다 빠지면 같은 검토를 판단 불가(`action_outside_approved_scope`)로 끝낸다. 엔진의 쓸 행동 없음 규칙과 같다. "빈 계획이면 모델에 다시 묻기"는 PR2 트리거가 `analysis_ready(plan_round) → assessing`을 막고, 호출 하나 = 검토 하나 원칙과도 부딪혀 하지 않는다. 계획 시점에 빠지는 것은 검토 뒤 범위가 바뀐 경우뿐이고 `409 candidate_round_plan_empty`다(운영자가 취소하고 새로 시작).

**조회** `GET …/verifications`: `llm/v2` 행에 `session` 칸을 더한다. 칸은 라운드, 최신 검토 digest·다음 단계·사유, 업무 질문·답, 빠진 행동, 승인 대기 계획·digest, 사용량, 상한, 최종 판정이다. 원문 모델 출력·프롬프트·라운드 관찰 원문은 싣지 않는다. 판정은 모델 권고 표시(`model_supported`·`model_refuted`)다. 세션 재구성이 실패하면 기존 행과 같이 쪽 전체를 503으로 막는다. 이력은 과거 기록을 읽되, 모델 송신 직전과 검토 저장 직전에는 지금 E③ 결속·접근통제 후보 경계를 다시 검사한다. 새 결속으로 거절되면 `failed(session_scope_changed)`로 닫아 후속 요청을 막지 않는다.

**보고서**: 최근 선택 검증이 `llm/v2`면 llm/v1과 같은 자리(최근 선택 검증, 업무 질문·답, 결론, 출처)에 싣는다. 항목 판정은 게이트를 지난 판정만 투영한다(`selected_model_review_v1`, AssessmentReason `selected_model_evidence_checked`). 프로그램 사유로 끝난 판단 불가 결론은 설명 칸이 비어 있을 수 있어 주장·근거만 필수다. 앞선 결정 판정의 "이후 추가 검증" 표시는 `llm/v2` 요청도 센다. 뒤 요청이 실패·취소되면 앞선 결정적 `llm/v2` 판정을 저장 결속·출처 검사 후 이전 판정 칸에 남긴다.

**시험**: `TestCandidateSessionAPIPostgres`(server PG, 슈퍼유저 연결: 켜기 설정·생성 예약·검토 단계 범위 밖 빼기·계획 digest·재호출·요청자 403·승인 예약 키·되풀이·덮어쓰기 거부·대상 취소 뒤 승인 거부·답·재검토·결론·보고서 검사·빈 계획 409·거절(꺼짐에서도)·승인 대기 취소·승인 뒤 취소 실행 역할 위임·llm/v1 분기 불변), `TestProductRoutesInstalledRoles`(설치 GRANT 그대로 `product_api`·`product_runtime`: 생성·재검토 409·모델 단계·답·재검토 200·모델 단계·결론 조회·완료 뒤 취소 409), `TestDecideCandidateSessionStep`(검토 단계 범위 밖 빼기·전부 빠지면 판단 불가), `TestCandidateSessionRejectsLateE3BindingPostgres`(모델 호출 사이 E③ 결속 뒤 송신·저장 거절과 진행 상태 종료).

**제품 수용**: `scripts/eval/selected_session_product_acceptance.py`(V01~V08)와 합성 모델 라운드 제안 대본으로 확인했다. 2026-12-09 최초 빌드에서 V01~V06 PASS, V07은 세션 전 인증 원 진단 회차가 멈춰 NOT_RUN이었다. #1240·#1259를 포함한 후속 합성 빌드에서는 V07과 대조 S03이 PASS했다. #1246 HEAD `50e42507`에서는 과신 모델 판정을 낮추는 V08이 제품 종단 PASS했다(실행 문서 `docs/evaluation/selected-candidate-product-acceptance.md`).

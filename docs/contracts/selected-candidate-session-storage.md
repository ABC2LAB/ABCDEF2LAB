# 선택 후보 범용 재현 검증 세션 저장 계약 (`llm/v2`)

상태: **저장 경계만 구현(PR2), 제품 경로 미연결.** 표·결속 트리거·설치 권한까지다. 관리 API가 `llm/v2` 요청을 만들지 않고 실행 역할도 이 표를 쓰지 않으므로, 지금 제품 동작은 `llm/v1` 그대로다. 실행기·API 연결(PR3)과 화면(PR4) 전에는 세션이 동작한다고 말하지 않는다.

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

## 6. 다음(PR3)

실행 역할의 세션 진행(모델 호출 → 가설·검토·전이 저장 → 사건), 라운드 계획 생성·결정·취소·재검토 관리 API, 보호 실행기의 라운드 실행(기존 발급·감독·봉인 경로), 재시작 복구(모델 호출 중·송신 중 → 실패, 관찰 완료 → 재검토 예약), 조회 API·보고서 투영. 9칸-2a 가드(계정 붙은 후보 409)는 G13 결정 전까지 `llm/v2`에도 그대로 둔다.

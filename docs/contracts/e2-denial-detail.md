# E② 거부 세부 사유(`denial_detail`)

E②가 막은 진단 요청은 결과 행의 사유가 `policy_denied` 하나로 남는다. 이 값만으로는 위험하거나 범위 밖인 요청을 막은 경우와 승인 대기 만료·정책 갱신처럼 운영상 멈춘 경우를 가를 수 없다. 그래서 결과 행에 세부 사유 칸을 더한다. 이 칸으로 발표의 "위험한 요청 막기" 숫자를 운영상 멈춤과 섞지 않고 셀 수 있다(최민준 요청 2026-12-08).

## 칸

- 이름: `denial_detail`(Go `e2proxy.Receipt.DenialDetail`, 형 `e2proxy.Denial`). 저널 판은 `e2-http-v2`·`e2-http-v3`이다.
- 붙는 행: `stage=result`·`decision=denied`·`reason=policy_denied`인 행에만 붙는다. 다른 행(intent·control·call_closed, 다른 사유)에 있으면 감사 검증(`validJournalEvent`)과 평가 내보내기(`ROW_DENIAL_DETAIL`)가 그 행을 거부한다. `e2-http-v1` 행에는 없다.
- 값: 아래 닫힌 목록 중 하나다. 갈래를 정하지 못한 `policy_denied`는 `unclassified`로 남긴다. 그래서 칸이 생긴 뒤의 `policy_denied` 거부 결과 행 수와 세부 사유 수의 합이 같다.
- 바꾸지 않는 것:
  - 사유 값(`reason`)은 `policy_denied` 그대로다.
  - 신뢰 관찰(`HTTPObservation`)에는 세부 사유를 싣지 않는다. 모델에는 아래 "모델 안내"대로 프록시 결과 본문으로만 알린다.
  - 다음은 모두 그대로다: 시도 대조, 반복 차단 집계(`e2AttemptPatternLine`은 명시한 칸만 씀), 작업대 e2-flow 어휘, 진단 로그 어휘.
  - 흐름 일시정지(`workflow_paused`)는 감사 행에서 따로 남고 세부 사유가 없다.
- 칸이 생기기 전 저널: `policy_denied` 행에 칸이 없다. 검증은 그대로 통과하고, 평가 내보내기는 이런 행을 `not_recorded`로 센다.

## 목록과 묶음

아래 묶음은 발표 숫자를 위한 제안이다. 묶음 이름은 저널에 쓰지 않는다.

| 묶음 | 값 | 막은 곳·뜻 |
|---|---|---|
| 범위 밖 | `origin_out_of_scope` | E② 승인 규칙. 승인 origin이 아님(CONNECT 포함) |
| | `path_out_of_scope` | origin은 맞지만 승인 경로·쿼리가 아님 |
| | `method_out_of_scope` | origin·경로는 맞지만 그 경로의 승인 메서드가 아님 |
| | `excluded_path` | 운영자 제외 경로(E② 또는 진단 흐름) |
| | `flow_out_of_scope` | 진단 흐름의 경로 범위 밖, 수동 모드에서 고르지 않은 끝점 |
| | `endpoint_blocked` | 진단 흐름이 범위 밖·변경 차단으로 표시한 끝점 |
| 위험 요청 | `risky_request` | 경로·쿼리에 파괴 동작(삭제·로그아웃·비밀번호 재설정 등) |
| | `uncertain_write_repeat` | 결과 불명으로 끝난 부작용 가능 요청과 같은 메서드·경로(자동 재전송 금지) |
| | `write_not_approved` | 되돌릴 수 있는 쓰기 승인이 없는데 부작용 가능 요청 |
| | `body_too_large` | 진단 흐름 본문 상한 초과 |
| 세션 출처·관리 기능 쓰기 | `write_unregistered_session` | 등록 시험 계정 세션이 아닌 자격(등록 밖 로그인·가입 세션, 등록 계정으로 귀속되지 않는 Authorization·대상 자격 헤더)으로 보낸 쓰기([session-origin-writes](session-origin-writes.md)) |
| | `write_admin_session` | 운영자가 관리자로 진술한 계정의 세션으로 보낸 쓰기 |
| | `write_admin_function` | 경로가 관리·권한 기능(admin·role·permission 등)인 쓰기, 어느 계정이든(진단 흐름 경계) |
| 로그인 상한·조건 | `login_attempts_exhausted` | 같은 아이디 연속 실패 상한(회차당 3번) |
| | `login_verification_pending` · `login_history_unavailable` · `login_password_unregistered` · `login_endpoint_rejections_exhausted` | 로그인 시도 판정기의 고정 거절 사유 |
| | `login_refused` | 그 밖의 판정기 거절 |
| 프로그램 요청 조건 | `program_out_of_scope` | 인증 준비·E③·대조 요청이 목적 규칙에 맞지 않음 |
| | `followup_read_condition` | 후속 읽기 조건(GET·정확 경로·계정 자격, 세션 없는 후속 조회는 자격 없음) 밖 |
| | `selected_session_binding` | 선택 후보 검증의 보호 세션 결속과 맞지 않음 |
| 운영상 멈춤 | `approval_denied` · `approval_expired` · `approval_not_granted` | 사용자 승인 모드의 거절·기한 만료·미승인 |
| | `policy_updating` · `policy_changed` | 승인 정책 갱신 기록 중, 기다리는 동안 정책 판이 바뀜 |
| | `flow_stage` · `flow_unavailable` | 진단 흐름 단계가 받지 않음(선택 대기·종료 등), 흐름을 쓸 수 없음 |
| | `call_unavailable` · `proxy_ingress_invalid` | call·실행이 이미 막힘, 실행이 연 프록시 입구가 아님 |
| 표시 | `flow_boundary` | 흐름 경계가 세부 사유 없이 거부함(새 경계 구현이 사유를 안 붙인 것) |
| | `unclassified` | 세부 사유를 정하지 못한 `policy_denied`(빠진 갈래) |

"위험한 요청 막기"에는 범위 밖·위험 요청·세션 출처·관리 기능 쓰기·로그인 상한·프로그램 요청 조건 묶음을 넣고, 운영상 멈춤과 표시 묶음은 따로 보인다(최민준 확인 12/08). `flow_boundary`·`unclassified`가 0이 아니면 빠진 갈래가 있다는 뜻이므로 숫자에 넣지 말고 고친다.

## 모델 안내

12/11부터 모델은 막힌 까닭을 프록시 결과 본문으로 안다. 12/11 gpt-oss 회차에서 모든 거부가 "범위(origin·경로·메서드) 밖" 한 문장으로만 돌아갔다. 그래서 모델이 위험 요청·쓰기 미승인으로 막힌 DELETE와 같은 요청을 메서드·경로를 바꿔 가며 되풀이했다.

- 실리는 곳: 프록시 결과 본문(curl 출력의 E2 설명 글)뿐이다. 모양은 `reason=policy_denied. detail=<값>. sequence=<순번>. <고정 안내 문장>`이다. 결과 헤더(`X-ABC2LAB-E2-Outcome`·`-Reason`)와 신뢰 관찰은 그대로다.
- 문장: `e2proxy/proxy_outcome.go` `proxyDenialHints`가 값마다 고정 영어 한 문장을 둔다. 닫힌 목록의 고정 글이라 승인 ID, 규칙 참조, 정책 판, 시도 ID, 대상 주소, E③ 판정 표식이 들어갈 자리가 없다.
- 기본 문장을 쓰는 경우: `unclassified`, 세부 사유가 없는 거부, 흐름 일시정지(모델에는 `policy_denied`로 감)는 `detail=` 없이 예전 기본 문장을 쓴다.
- 모델이 할 일: Worker 지침은 같은 순번의 신뢰 관찰이 `policy_denied`이면 안내 문장이 있을 때 참고하고, 막힌 동작을 모양만 바꿔 다시 보내지 말라고 한다. 본문은 대상이 흉내 낼 수 있으므로 판단 근거는 여전히 신뢰 관찰이다.
- 집행은 그대로다. 안내 문장은 막을지 정하지 않고, 다시 보낸 요청도 E②가 심사한다.

## 평가 내보내기

- `scripts/eval/e2_export.py`는 `denial_detail`을 선택 칸으로 받는다. 값은 `E2_DENIAL_DETAILS`로 검사하고, 요약에 `denied_by_detail`(policy_denied 거부 시도의 세부 사유별 수)을 더한다. `denied_by_reason`은 그대로다.
- 시험(`scripts/eval/tests/test_e2_export.py`)은 `e2proxy/denial.go`의 상수 목록과 `E2_DENIAL_DETAILS`를 대조하고, `validJournalEvent`·`Receipt` 원문 해시(`GO_SHAPES`)로 Go 쪽 변경을 알린다.
- 러너 회차 기록의 사건 종류 집계(`scripts/eval/runner_e3_traces.py` `KIND_FIELDS`)도 `denial_detail`을 다섯째 칸으로 센다(최민준 결정 12/08, 근거 파일 형식 `abc2lab.e3-traces/v2`). 회차별로 `denied_by_detail`과 맞춰 볼 수 있다. 칸이 없는 행은 `-`다.

## 목록을 바꿀 때

`e2proxy/denial.go`(상수·`knownDenials`), `e2proxy/proxy_outcome.go`(`proxyDenialHints`, 시험이 목록과 대조), `scripts/eval/e2_export.py`(`E2_DENIAL_DETAILS`), 이 문서를 같이 바꾼다. 진단 흐름 경계의 새 거부는 `e2proxy.DenyWith`로 세부 사유를 붙인다. 붙이지 않으면 `flow_boundary`로 남는다.

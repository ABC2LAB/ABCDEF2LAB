# 선택 후보 검증의 학습 로그인 인증 준비 (`candidate-llm-plan/v2`)

상태: **구현 검토 중 · 제품 비활성**. G13 팀 합의와 별도 활성화 결정 전까지 9칸-2a 가드를 유지한다. 계정이 연결된 후보의 새 계획과 기존 계획의 승인·재시작은 `409 candidate_account_verification_unavailable`로 거부한다. 승인된 계획이 실행기에 도달해도 송신 전에 중단하며, 저장 관찰로 새 판정을 만들지 않는다. 기존 판정 조회와 계획 거절은 가능하다.

아래는 활성화 검토를 위한 설계와 내부 구현 계약이다. 인증 대조·첫 읽기·로그인 시도 결과(G13 3·4)는 2026-12-04 팀 합의안([#1002 댓글](https://github.com/ABC2LAB/ABCDEF2LAB/pull/1002#issuecomment-7399541674))대로다. 현재 제품의 계획 API는 계정 연결 후보를 로그인 방법 조회 전에 거부하므로, §2의 인증 준비 조회·연속 실패 상한·세부 사유는 실제 계획 응답에 적용되지 않는다. D·A의 E② 실행 경계는 §10 G13의 보안 검토 대상이다.

이 설계는 [선택 LLM 검증 계약](selected-candidate-llm-verification.md)의 기존 9칸 계획과 별도로, [모델 로그인 계약](model-login-attempts.md) §6에서 학습하고 검증한 방법을 계획에 결속하는 방식을 정의한다. 9칸 폐지, learned 저장(⑤-B, #996), E③ verified 조건은 이 설계의 범위 밖이다.

## 1. 인증 준비 유형과 계획 판본

| 판본 | `auth_preparation.kind` | 원천 | `login_digest` | 준비 요청 |
|---|---|---|---|---|
| `candidate-llm-plan/v1` | (없음) | 로그인 설정 9칸 | 9칸 전체 JSON SHA-256 | POST 1 |
| `candidate-llm-plan/v2` | `learned_login/v1` | 학습 방법, 같은 경로 준비 또는 준비 없음 | 방법 객체 `method_sha256` | POST 1 또는 GET 1 + POST 1 |
| `candidate-llm-plan/v2` | `learned_login/v2` | 학습 방법, 별도 경로 CSRF(#987 `field_sources`) | 방법 객체 `method_sha256` | GET 1 + POST 1 |

- v1 계획의 JSON 칸·digest는 그대로다(새 칸은 v2에서만 나오고 v1 JSON에는 없음). 저장·승인·완료된 v1 계획은 재조회만으로 뜻이 바뀌지 않는다(`TestSelectedLLMPlanV1DigestUnchanged`).
- v2 `auth_preparation` 칸: `method`(POST), `exact_path`(로그인 POST 경로), `login_digest`, `kind`, `prep_method`·`prep_path`(준비 GET이 있을 때만), `requests`(1|2), `trust`(늘 `verified`), `verified_ref`(그 방법을 검증한 E③ `login_method_verified` 줄의 비밀 없는 참조, §3), `contrast_requests`(인증 대조 요청 상한 1~3, §4-1). 검증이 해제되거나 다른 검증 사건으로 바뀌면 승인 계획과 달라져 실행하지 않는다.
- 계획은 그 밖에 `account_ref`(라벨·자격 판 digest), `target_id`·`target_revision`·`target_approved_at`, `max_requests`(= 행동 수 + `requests` + `contrast_requests`), `duration_seconds`(90), `expires_at`과 계획 digest로 결속된다. 비밀번호·세션·CSRF 값은 계획·승인·이력·모델 입력에 없다.
- `contrast_requests`는 계획 행동 중 서로 다른 GET URL(경로·질의 값까지) 수이고 최대 3이다(HEAD는 세지 않음). 계획 생성·승인 재검사·실행 직전에 행동에서 다시 세어 같을 때만 받는다. 9칸 계획(v1·`configured`)에는 이 칸이 없다(있으면 받지 않음). 이 칸이 생기기 전에 저장된 v2 계획은 승인 재검사를 통과하지 못하므로 새로 계획한다.
- 재현 행동 상한(GET·HEAD 3)과 정상 대조 규칙은 그대로다. 인증 대조 요청은 행동이 아니라 상한이 정해진 프로그램 요청이다(§4-1). 신원 확인 요청은 없다.

## 2. 방법 선택과 우선순위

활성화 검토 중인 계획 흐름에서 관리 API는 보호 준비 서비스에 `target_login_candidate`(대상 ID, 원본 관찰 `request_account_ref`)를 묻는다. 서비스는 다음 순서로 하나를 돌려준다(`diagnosisprep.ProductCandidateLogin`, 값 없음).

1. 계정 참조를 지금 대상 계정으로 되돌린다. 계정이 지워졌거나 자격이 바뀌면 `none/learned_login_credential_changed`, 자격 파일이 저널 해시와 다르면 `none/learned_login_credential_unavailable`.
2. 저장된 학습 방법과 그 방법이 지금 것이 된 시각(`since`)을 #996 저장 상태(계정 저널 `login_method_learned`)에서 레지스트리 잠금 한 번으로 읽는다(`learnedLoginMethodState`, 지금 대상 판·자격 판에 묶인 것만).
   - 저장된 방법이 **실제로 없을 때만**(`learned_login_none`) 9칸으로 `configured`(전환 기간 호환, 9칸-2에서 없어짐). 9칸도 없으면 `none/learned_login_none`. 읽기 경계가 없거나(`since`를 못 주는 경계 포함) 저장 조회가 실패하면 방법 없음으로 보지 않는다(9칸으로 넘어가지 않음).
   - 대상 재승인·자격 변경·기록 손상(`learned_login_target_changed`·`learned_login_credential_changed`·`learned_login_record_invalid`)은 그 사유로 `none`. 9칸·다른 계정으로 넘어가지 않는다.
3. 읽기 경계가 없거나 `since`가 비었거나 관찰 시각(`at`)보다 늦거나 저장 순서 세대가 없으면 `none/learned_login_verification_unavailable`(9칸으로 넘어가지 않음). 조회와 verified 판단·예약은 다른 잠금 구간이라, verified 판단·예약은 같은 잠금 안에서 지금 저장된 방법 digest·`since`·저장 순서 세대·판본이 조회 결과와 같은지 다시 본다(그 사이 방법이 바뀌었거나 다시 지금 것이 됐으면 `learned_login_unverified`).
4. verified인지 본다(§3). 아니면 `none/learned_login_unverified`. 같은 계정의 다른 #950 로그인이 진행 중이면 `none/candidate_login_in_progress`, 앞선 로그인의 결과·해제를 남기지 못했으면 `none/candidate_login_unresolved`(§5-1).
5. verified 방법의 원본 시도가 지금도 원본 회차 보호 기록과 맞는지 다시 본다(§3 표의 출처 재대조). 맞지 않으면 그 사유로 `none`. 통과하면 `learned`, `trust: verified`, `verified_ref`.

활성화 검토 중인 관리 API 응답: 쓸 방법이 아예 없으면 `409 candidate_auth_preparation_unavailable`, 학습 방법이 있지만 쓸 수 없으면 `409 {"error":"candidate_learned_login_unusable","reason":"<고정 사유>"}`(값 없음). 같은 계정의 최근 선택 실행이 인증 실패·결과 불명으로 연달아 3번(모델 로그인 계약 §5 기본값) 끝났으면 `reason: login_attempts_exhausted`로 새 계획을 만들지 않는다(9칸 계획 포함). 대조 성립 전 첫 읽기의 로그인 화면 경로 리다이렉트(`candidate_first_read_login_redirect`, 모델 로그인 §4 `login_form`)도 인증 실패로 센다. 인증 미확인(`candidate_auth_contrast_missing`, `candidate_first_read_login_page`)은 세지도 되돌리지도 않는다. 대조 요청은 로그인 시도가 아니므로 세지 않는다. 로그인 POST가 404·405를 받아 끝난 실행(`candidate_auth_endpoint_rejected`)은 자격을 확인하기 전의 경로·메서드 거절이라 연속 실패에 세지도 되돌리지도 않고(모델 로그인 §4·§5 `endpoint_rejected`, #1135), 같은 대상·계정·로그인 경로(계획 `auth_preparation`의 `method`·`exact_path`)로 10번(`loginattempt.MaxEndpointRejections`) 쌓이면 `reason: login_endpoint_rejections_exhausted`로 새 계획을 만들지 않는다. 이 수는 성공해도 0으로 돌리지 않고, 로그인 경로가 바뀌면 새 경로로 다시 센다. 탐색·진단(#1135)은 한 회차 안에서 아이디마다 세지만, 선택 실행은 실행마다 회차가 새로 서므로 같은 계정의 실행을 넘어 쌓는다. 학습한 로그인 경로는 실행마다 고정이라(모델이 경로를 고르지 않음) 경로까지 묶어, 운영자가 로그인 방법을 고쳐 경로가 바뀌면 새로 센다. 두 상한은 9칸-2a 가드가 계정 붙은 후보의 계획을 거부하는 동안 부르는 곳이 없고(`candidateLoginRefusal`), 가드를 걷을 때 계획을 만들기 전에 부른다.

## 3. verified 정책과 출처 재대조

#950은 verified 방법만 쓴다(2026-11-27 팀 결정: learned는 가입·탈퇴 POST를 거르지 못함). verified는 다음을 모두 만족하는 `login_method_verified` 줄이 있다는 뜻이다(`loginMethodVerifiedFor`, 계정 목록 API의 `verified` 상태와 같은 판독).

- 지금 학습 방법과 같은 `method_sha256`, 지금 대상 판, 지금 자격 판.
- 그 방법이 지금 것이 된 시각(`since`)보다 **늦음**. 관찰 시각(`at`)이 아니라 `since`다: 같은 방법을 다시 배우면 `at`만 늦어지고 `since`는 그대로라 그 사이의 검증도 인정한다. 다른 방법으로 바뀌었다 돌아오면 이전 verified를 상태에서 버려 옛 검증을 인정하지 않는다(두 학습 시각이 같아도). 같은 시각의 검증은 순서를 추정하지 않고 인정하지 않는다. 읽기와 게이트 사이의 같은 시각 A→B→A는 저장 순서 세대가 막는다.
- 선택 후보 로그인 실패·결과 불명으로 해제되지 않음(§5-1). 해제 뒤 E③가 다시 검증하면 새 검증 줄로 다시 verified가 된다(선택 후보 로그인 성공은 verified를 만들지 않음).

출처 재대조는 verified를 대신하지 않는다. verified 방법의 원본 시도가 지금도 원본 회차 보호 기록과 맞는지 보는 추가 확인이다. 회차 상태에 남은 보호 기록만 다시 읽고 실행 메모리의 E② 감사 조회는 회차 뒤에 쓰지 않는다.

| 원본 시도 | 출처 재대조 조건 | 확인하는 것 / 주장하지 않는 것 |
|---|---|---|
| 진단 단계(`e2_audited`) | 원본 회차 결속·인계 실패 표지 없음·`Select()` 같은 시도·같은 digest(아래와 같음)이고, 원본 회차 E② 감사 저널 사본(`state/events.jsonl`)을 실행 감사 키(pin)로 끝까지 검증해 같은 호출·시도 결과 사건과 `VerifyTransport`(같은 회차·모델 호출·메서드·허용·송신·응답 완료·상태·감사 완료)·`VerifyFieldSources`가 맞음 | 그 로그인 요청이 E② 승인 범위로 실제로 나가 응답을 끝까지 받았다. 경로·계정은 감사 사건에 없어 보호 기록 행의 고정 칸 대조까지만이다. 검증 키 없는 저널 절단(뒤 행 삭제)은 감지하지 못하지만 없는 송신을 만들어 내지는 못한다. |
| 탐색 단계(`exploration_observed`) | 원본 회차(`source.run_ref` = `run-<작업>`)의 결속 정책이 `exploration_login_evidence: required/v2`이고, 인계 실패 표지 없음, 보호 로그인 기록의 `Select()`가 같은 시도·같은 digest, 탐색 경계 근거 v2(작업 ID·원본 digest 일치)와 `VerifyExplorationEvidence`·`VerifyFieldSources` 통과, 원본 회차가 그 계정·자격 판을 결속 | 그 로그인 요청이 경계를 실제로 지났다. 계정 신원·응답 본문 완료·E② 감사는 주장하지 않는다. |

원본 회차 재대조에서는 선택한 시도 참조·방법 digest와 함께 시도 시각도 저장 줄과 정확히 비교한다. 원본 실행 정책의 계정 자격 파일 이름에 현재 대상 ID가 결속됐는지, 로그인 규칙의 origin이 현재 승인 origin인지, 실행 시작 시각이 현재 대상 승인보다 이르지 않은지도 확인한다. 쓰지 않는 것: 탐색 근거 정책이 없는 이전 회차(`exploration_unaudited`), 감사 저널이 없거나 검증되지 않는 진단 단계 출처, 원본 회차 결속·기록·근거 유실·손상(`learned_login_record_invalid`·`learned_login_transport_unverified`).

⑤-B(#996, 병합됨)와의 경계: 읽기 `learnedLoginMethodState`는 #996 저장 상태(`loginLearned.since`) 위에 이 PR이 구현한다. 같은 시각 A→B→A에서 옛 verified가 되살아나지 않도록 이 PR은 저장 재생에서 방법 전환 시 옛 verified를 버리고, 재생 순서 세대를 계산해 단일 잠금 조회·게이트·예약에 결속한다. 이 세대는 계정 저널의 순서에서 다시 계산되며 외부 API에 쓰지 않는다. #996 저장은 인계 실패 표지는 확인하지만 실제 송신 근거 대조 없이 `Select()` 결과를 `learned`로 남긴다(통합 시험 `TestLearnedStoreSkipsTransportProvenanceButSelectedRefuses`). 선택 검증의 출처 재대조는 원본 기록 유실·변경을 보는 추가 확인으로 남긴다.

## 4. 실행 경계 (E②)

- 승인 계획마다 새 task/run과 새 E② 권한을 발급한다(기존과 같음). 원본 회차 세션·권한·모델 예산은 쓰지 않는다.
- 실행 정책 `auth`: `learned_method`(방법 객체), `rule_ref`(로그인 POST 전용 규칙, `purpose: auth_prep`, 방법의 정확한 경로·POST), `prep_rule_ref`(준비가 있을 때만, `purpose: login_prep`, 정확한 준비 경로·GET), 계정 하나, `login` 9칸은 비움, `model_login` 거짓, `selected_account_ref` 필수. 정책 검증이 이 모양만 받는다(`TestSelectedCandidateLearnedPolicyValidation`).
- `login_prep` 규칙은 선택 실행(`SelectedAccountRef`)에만 실린다(E② `NewExecution`이 거부).
- 송신 호출은 `BeginSelectedLoginCall` 하나다: 귀속은 인증 준비(`program: auth_prep`, 영수증·저널 어휘 그대로), `learned_login`(POST)·`login_prep`(GET) 목적만, **계획 전용 규칙만** 맞춘다. 선택 실행의 `auth_prep`·`login_prep` 규칙은 목적별로 각각 최대 하나다(학습 로그인 정책은 `auth_prep` 하나를 요구). Worker 규칙(계획 행동), 확정 몫(E③), 모델·Worker·`refresh_session`·처음 인증 준비 호출은 이 규칙으로 보내지 못한다. E③ 다시 로그인(`BeginE3ReloginCall`)은 지금처럼 Worker 승인 규칙만 쓴다.
- 질의·조각·제외 경로·위험 동작 단어 경로는 보내지 않는다. 실행 예산(`max_requests` = 행동 + 준비 요청 + 대조 요청)을 쓰며 넘으면 `budget_exhausted`로 보내지 않는다. 실행 정책의 요청·시도·호출 상한도 이 값이다(대조 요청은 행동 규칙으로 나가 정책 규칙 수는 늘지 않음).
- 단계 구분(개발 계획 "#950 학습 방법 로그인과 9칸-1 후속"): D단계는 준비 없는 방법(로그인 POST 하나, `auth_prep` 규칙 하나), A단계는 준비 GET + POST(`login_prep` 목적 규칙 추가)다. 이 구현은 두 단계 모두 `BeginSelectedLoginCall` 하나로 보낸다. 그래서 D단계도 "E② 허용 변경 없음"은 아니다: 새 호출 종류(선택 실행 전용, `auth_prep` 귀속)와 그 전용 규칙 대조(`matchSelectedLoginLocked`)가 E② 경계에 더해진다. A단계는 여기에 `login_prep` 목적(GET, 정확 경로, 선택 실행에서만, 목적별 하나)을 더한다. 둘 다 지정 보안 리뷰 대상이다. 기존 처음 인증 준비(`BeginProgramCall auth_prep`)·E③ 다시 로그인·Worker 경로의 허용 범위는 바뀌지 않는다(시험 `e2proxy/selected_login_test.go`).
- 기존 처음 인증 준비 호출을 D단계에 그대로 쓰지 않는 까닭: 그 호출은 로그인 설정(9칸)으로 계정마다 보내고, 계획에 결속한 verified 방법 digest·송신 직전 재검사(`CheckAuthority`)·예약 종료 판정 훅(`SelectedLogin`)과 묶이지 않는다. 선택 실행 전용 호출은 계획 전용 규칙만 맞추고 그 결과 영수증을 예약 종료 판정에 넘긴다. 보안 리뷰 요청 목록(활성화 전): ① `BeginSelectedLoginCall`과 `matchSelectedLoginLocked`(D·A 공통), ② `login_prep` 목적과 그 규칙 모양 검사(A), ③ 선택 실행 정책의 `auth.learned_method`·`prep_rule_ref` 검증, ④ 실행기의 첫 인증 읽기 판정·남은 행동 미송신(§5-1 표). 정식 승인 전에는 공식 제품 실행 권한으로 활성화하지 않는다(측정 뒤 반영).
- 요청 재구성·CSRF·쿠키 경로·응답 판정·세션 추출은 `learnedlogin`(#974·#987)과 E③ 재사용 코드(`e2HTTPLearnedLoginVia`)를 그대로 쓴다. 로그인은 한 번, 자동 재시도 없음, 결과 불명은 다시 보내지 않는다.

### 4-1. 인증 대조 요청

이번 실행에서 로그인이 됐다는 근거는 [모델 로그인 계약](model-login-attempts.md) §4의 `authenticated_contrast` 하나다. 학습 로그인 계획(v2)에만 있고 9칸 계획(v1)은 그대로다.

- **대조 성립**: 경로·질의 값까지 같은 GET URL에서 세션을 실은 응답이 열림이고 세션 없는 응답이 막힘(401·403, 로그인 화면 경로로 가는 3xx)이거나, 세션 없는 응답이 404이고 세션을 실은 응답이 200(로그인 화면 아님)이다.
- **세션을 실은 응답의 분류**: 이 계정 세션을 실은 사실(`request_account_ref`)과 응답 완료가 확인된 계획 GET만 쓴다.
  - 막힘: 401·403, 로그인 화면 경로로 가는 3xx. 로그인 화면 경로는 학습 방법의 로그인 경로, 그리고 준비 GET이 세션 없이 받은 화면에 비밀번호 칸이 있었다면 그 준비 경로다(`learnedlogin.LoginPaths`).
  - 열림: 그 밖의 같은 origin 3xx(§9 Location 경로), 구조 근거가 끝까지 있는 2xx 중 HTML이 아닌 응답, 폼·입력 생략이 없고 비밀번호 칸이 없는 HTML.
  - 어느 쪽도 아님: Location 경로가 없는 3xx, 그 밖의 4xx·5xx, 근거 없음·제한·불완전, 비밀번호 칸이 있는 화면, HEAD. 이런 URL에는 대조 요청을 보내지 않는다.
- **보내는 것**: 세션을 실은 응답이 열림인 GET URL마다 세션 없는 GET 하나. 실행당 계획 `contrast_requests`까지이고, 대조가 서면 더 보내지 않는다. 대조 요청이 실패하거나 결과를 모르면 그 요청만 실패이고 같은 URL에 다시 보내지 않는다. 행동 순서는 바꾸지 않으며, 각 행동을 보낸 직후 그 응답으로 대조 여부를 정한다.
- **E② 경계**: 프로그램 호출 `login_contrast`(모델 로그인 계약 §4와 같은 호출 종류)다. 선택 실행이어도 보호 세션을 붙이지 않고(`SelectedSessionHeaders` 미적용), GET·본문 없음만 받으며 Cookie·Authorization·대상 자격 헤더가 실리면 거부한다. 계획 행동과 같은 승인 규칙(정확한 경로·엄격 헤더)으로만 맞고, 그 행동의 승인 헤더를 그대로 싣는다. 제외 경로·예산·감사·송신 직전 권한 재검사(`CheckAuthority`)는 그대로 받고, 진단 흐름 경계·요청별 승인은 거치지 않는다(이미 승인된 URL을 세션 없이 다시 여는 요청). 응답 본문은 상한(`loginattempt.MaxObservedBodyBytes`)까지 읽고 버린다. 대조 요청 관찰은 실행 결과·판정 근거·모델 입력에 넣지 않고 E② 감사에만 남는다.
- **한계(알고 둠)**: 세션 없는 대조 응답의 본문은 읽고 버리므로, 같은 URL에서 세션 없이 200 로그인 화면(비밀번호 칸)을 주는 앱은 막힘이 되지 않는다. 그 실행은 대조가 서지 않아 '인증 미확인'으로 끝나고 최종 모델 호출 0·판정 없음이다(확정 쪽으로 틀리지 않음). 모델 로그인 계약 §4의 막힘 정의와 판정기(`blocked`)를 그대로 쓴 결과이고, 로그인 폼을 같은 경로에 보이는 앱에서는 선택 검증이 결론을 못 낼 수 있다(#1002 재상 리뷰).
- **로그인 시도가 아님**: 연속 실패(§2, 모델 로그인 §5)에 세지 않는다.
- **대조 성립 뒤**: 같은 대조 URL을 세션으로 다시 열어 막힘이면 `session_ended`다(실패 아님, 실행기 결과 `CandidateAuthCheck.SessionEnded`, 예약 종료는 `authenticated`). 다른 URL의 막힘은 그 요청의 결과다.
- 대조가 서도 이 계정의 결과로 표시하는 관찰은 세션을 실제로 실어 보낸 사실이 확인된 것(`request_account_ref`, §6)까지다. 대조는 대상 내부 주체 ID의 증명이 아니므로 그 구별이 필요한 주장은 계속 `insufficient`다.

## 5. 재검증 시점

| 시점 | 확인 |
|---|---|
| 계획 생성 | §2·§3 선택, 지금 대상 승인으로 `candidateLLMPlanStillApproved`(v2: 준비 경로·메서드·제외·접두·위험 단어·요청 수) |
| 승인 대기 중 재요청 | 같은 판본·같은 `auth_preparation`이 아니면 `409 verification_plan_changed` |
| 실행 권한 발급 전 | 승인 계획 재검사, §2·§3 다시 골라 계획의 `auth_preparation`(`verified_ref` 포함)과 같을 때만 그 계정 하나 결속 → 다르면 송신 0, `failed/candidate_auth_preparation_changed`(진행 중·미해결 예약이면 `candidate_login_in_progress`·`candidate_login_unresolved`) |
| E② 실행 시작 직전 | 그 계정 선택 로그인 예약(§5-1). 예약을 남기지 못하면 송신 0 |
| 매 송신 직전(준비 GET·로그인 POST·행동·대조) | E② 권한 검사 훅(`CheckAuthority`)이 원본 작업 인가·대상 승인·계획 재검사와 §2·§3 재선택 대조를 다시 본다. 이 실행이 잡은 예약이 그대로이고 그 verified가 해제·교체되지 않았을 때만 통과 |

바뀐 방법·새 방법을 자동으로 골라 보내지 않는다. 재승인이 필요하면 새 선택 요청부터 다시 한다.

남는 경쟁: 검사와 실제 송신 사이(E② 권한 확인 뒤 소켓 쓰기까지)에 해제·철회가 일어나면 그 요청 하나는 나갈 수 있다. 이미 보낸 요청은 되돌리지 않는다. 확인한 뒤의 다음 송신부터 막는다. 같은 계정의 해제는 그 계정 예약을 잡은 실행만 쓰므로, 같은 프로세스 안에서 선택 로그인끼리 해제가 엇갈리지 않는다.

### 5-1. verified 해제와 같은 계정 한 번에 하나

계정 저널(`productAccountEvent`)에 줄 셋을 더한다(값 없음, `reservation_ref` = `candidate-<요청 ID>`).

| `action` | 언제 | 칸 |
|---|---|---|
| `candidate_login_reserved` | E② 실행 시작 직전. 그 계정에 열린 예약이 없고 계획의 `verified_ref`가 지금 verified 줄과 같을 때만 | `method_sha256`, `credential_sha256`, 검증 줄의 `run_ref`·`attempt_ref`, `stage: confirmation`, `reservation_ref` |
| `candidate_login_finished` | 로그인 미전송(`not_sent`), 대조 성립(`authenticated`), 인증 미확인(`unconfirmed`), 로그인 POST 5xx·408·429(`request_failed`), 예약 뒤 더 새 검증이 생김(`superseded`) | `evidence`, `reservation_ref` |
| `login_method_verified_cleared` | 아래 해제 조건. 예약의 검증 줄이 지금도 그 방법의 마지막 검증일 때만(늦게 온 실패가 더 새 검증을 지우지 않음, 아니면 `superseded` 종료) | 예약과 같은 칸 + `evidence`(해제 사유) |

로그인 시도 결과와 verified(G13 4, 2026-12-04 합의). 해제와 재사용 보류는 둘 다 해제 줄을 남겨 verified를 끄고 E③ 재검증으로 회복한다. 차이는 기록하는 사유다(보류는 저장된 방법의 유효성을 모른다는 뜻이고, 해제 기록에도 비밀번호가 거부됐다고 쓰지 않는다).

| 상황 | 이번 시도(모델 로그인 §4) | verified | 계정 저널 |
|---|---|---|---|
| 로그인 POST 응답이 로그인 화면 재등장(비밀번호 칸·로그인 화면 경로 리다이렉트)·401 | failed | 해제 | 해제 `candidate_login_failed` |
| 대조 성립 전 첫 세션 읽기가 로그인 화면 경로로 3xx(§4 `login_form`) | failed | 해제 | 해제 `candidate_login_failed`, 남은 행동 미송신 |
| 로그인 POST의 그 밖 4xx(408·429 제외), 2xx·3xx인데 세션 없음 | failed | 재사용 보류 | 해제 `candidate_login_validity_unknown`(404·405면 실행 끝 사유는 `candidate_auth_endpoint_rejected`, 연속 실패에 세지 않음) |
| 로그인 POST의 5xx·408·429 | failed | 유지 | 종료 `request_failed` |
| 로그인 POST 송신 결과 불명(전달 시작했지만 기록이 not_sent인 경우, 결과 훅 누락 포함) | `result_unknown` | 재사용 보류 | 해제 `candidate_login_result_unknown` |
| 예약을 잡은 프로세스가 결과를 남기기 전에 사라짐(재시작 뒤 남은 예약) | `result_unknown` | 재사용 보류 | 해제 `candidate_login_interrupted` |
| 대조 성립(§4-1) | succeeded | 유지 | 종료 `authenticated` |
| 대조 성립 뒤 같은 대조 URL을 세션으로 다시 열어 막힘 | succeeded, `session_ended` | 유지 | 종료 `authenticated` |
| 별도 중단·해제 사유 없이 승인 행동을 모두 보냈으나 대조 미성립 | unconfirmed | 유지 | 종료 `unconfirmed`(§6 인증 미확인 끝) |
| 첫 세션 읽기 200 화면이 학습 방법의 로그인 폼(학습 로그인 경로로 가는 POST 폼, 또는 학습 방법의 아이디·비밀번호 칸이 함께 있는 폼) | 로그인 시도 결과 아님 | 유지 | 종료 `unconfirmed`, 남은 행동 미송신 |
| 후보 페이지의 401·403(응답 완료·세션 귀속 확인), 대조 성립 뒤 다른 URL의 막힘 | 로그인 시도 결과 아님 | 유지 | (그 요청의 결과, 남은 행동 계속) |
| 첫 세션 읽기 확인 불가: 응답 미완료·상태 없음, 이 계정 세션 귀속 불확인, Location 경로가 없거나 읽을 수 없는 3xx, 401·403 밖의 4xx·5xx인데 계획의 `first_read_status`(원본 인증 관찰 상태)와 다름, 첫 행동 HEAD, 응답 구조 근거 없음·제한·불완전·폼/입력 생략 | — | 해제 | 해제 `candidate_auth_unconfirmed`, 남은 행동 미송신(현행 유지, 정리는 후속) |
| 로그인은 됐지만 대조 판단 전에 실행이 다른 사유(감사·E② 장애, 권한 철회, 예산 소진, 취소)로 끝남 | — | 해제 | 해제 `candidate_auth_unconfirmed` |
| 승인 거절·예산 부족·송신 전 권한 철회·송신 전 취소·준비 GET만 보냄 | — | 유지 | 종료 `not_sent` |

첫 세션 읽기(학습 로그인 계획의 가장 앞선 행동)는 세션 귀속·응답 완료를 먼저 보고, 그다음 401·403 → 3xx → 그 밖의 확인 불가 → 로그인 폼 순서로 본다. 첫 읽기 확인 불가 사유가 있으면 대조 미성립보다 우선한다. 승인 철회·예산 소진·감사 실패는 기존대로 새 송신을 멈춘다. 이전 판의 `candidate_first_read_denied`·`candidate_first_read_login_page` 해제 줄은 저장 재생에서 그대로 읽는다(새로 쓰지 않음).

해제·재사용 보류는 선택 후보 실행만 막지 않는다. 해제 줄이 있는 동안 그 계정의 학습 방법은 verified가 아니므로, E③ 확정 항목 후속 이행점검 실행의 로그인(`verifiedFollowupLoginMethod`, [후속 실행 계약](remediation-followup-runtime.md) 실행 경계)도 `login_method_unverified`로 그 계정을 쓰지 않는다. E③가 다시 검증해 새 verified 줄이 생겨야 두 경로가 다시 그 방법을 쓴다.

송신 여부는 E② 학습 로그인 결과(로그인 POST 영수증의 전달 시작·기록 칸)로 정한다. 서버가 실행 시작의 학습 로그인 바로 뒤, 권한 재확인보다 먼저 실행기에 결과를 넘긴다(`SelectedLogin` 훅). 훅이 없으면 미전송 근거가 없으므로 결과 불명으로 해제한다. 과거 verified 줄은 지우거나 고치지 않고 현재 유효성만 바꾼다. 해제 줄이 있으면 계정 목록 API의 상태는 `verified`에서 `learned`로 돌아간다(새 `cleared_reason` 값은 없음).

같은 대상·계정(안정 식별자: 대상 ID + 라벨. 자격 판·방법 digest는 따로 대조)의 선택 로그인은 한 번에 하나다. 열린 예약이 있으면 두 번째 계획·실행은 `candidate_login_in_progress`로 멈춘다. 결과(종료·해제 줄)를 남기지 못하면 예약은 열린 채 남아 그 계정에 `candidate_login_unresolved`를 돌려준다. 쓰기 전에만 실패하고 보호 저널은 계속 정상이라면 다른 계정은 계속 쓸 수 있다. 보호 저널의 실제 append가 실패하면 저널 전체가 poisoned 상태가 되고 레지스트리의 `check()`가 실패하므로 다른 계정도 `candidate_login_unresolved`로 막힌다. 재시작 뒤 이 프로세스가 잡지 않은 열린 예약은 결과 불명으로 보고 해제 줄(`candidate_login_interrupted`)을 남긴 뒤에만 닫는다. 그 기록도 못 남기면 계속 막는다. 계정 저널은 디렉터리 배타 잠금으로 한 프로세스만 쓰므로 "이 프로세스가 잡은 예약" 판단이 다른 프로세스의 예약을 착각하지 않는다.

## 6. 계정 결속과 판정

- 실행은 계획 `account_ref`의 계정 하나만 싣는다. 9칸이 없는 대상(일반 결속이 계정을 싣지 않음)도 그 계정의 보호 자격 파일 하나만 따로 읽어 결속하고, 다른 계정 자격 사본은 메모리에서 지운다.
- 새 세션은 실행 메모리의 보호 세션 저장소에만 있고, 재현 요청에는 E②가 그 세션을 붙인다(`SelectedSessionHeaders`). 실제 송신 헤더가 그 세션과 정확히 하나 맞을 때만 관찰 `request_account_ref`를 남긴다. 학습 방법의 세션 전달 헤더(Cookie·Authorization·지원 사용자 지정 헤더)를 귀속 대조에 쓴다(9칸 `header` 칸 의존 제거).
- 인증 준비가 그 계정을 인증하지 못하면(실패·세션 없음·결과 불명·미전송) 재현 행동을 하나도 보내지 않고 `failed/candidate_auth_failed`·`candidate_auth_result_unknown`·`candidate_auth_not_sent`로 끝난다(로그인 POST가 404·405면 `candidate_auth_endpoint_rejected`). 로그인 응답에서 세션을 받은 것은 인증 성공 확정이 아니다. 이번 실행의 인증 확인은 §4-1 대조뿐이며, 이 경로는 E③ `login_method_verified`를 쓰지 않는다. verified 해제·보류·유지는 §5-1 표를 따른다.
- **인증 미확인 끝**: 별도 중단 사유 없이 승인 행동을 모두 보냈는데 대조가 서지 않으면 최종 모델을 부르지 않는다(추가 호출 0). 단계 7을 `failed/candidate_auth_contrast_missing`으로 끝내고 받은 관찰을 근거(sources, 후속 작업 결속)로 남긴다. 최종 판정은 만들지 않으므로 후보의 기존 판정이 그대로다. 운영자는 검증을 시도했다는 사실과 이번 실행에서 인증을 확인하지 못한 이유를 함께 본다. 연속 실패(§2)에 세지도 되돌리지도 않는다. 이 끝을 저장하지 못하면 일반 실패 `candidate_execution_unavailable`로 끝난다(근거 없이 미확인으로 남기지 않음).
- 로그인 응답 판정: 400 이상과 같은 origin 로그인 경로 리다이렉트는 세션 쿠키가 와도 실패다. HTML은 학습 방법 `learnedlogin.CheckLogin`이 비밀번호 칸을, 9칸 인증 준비 `authExtractor`가 설정된 아이디·비밀번호 칸이 같은 form(또는 form 밖)에 함께 있는지를 실패 신호로 본다. 학습 방법은 배운 세션 이름을 이 응답이 새로 줘야 하고(`set_cookie`), 토큰 자리는 토큰 모양이어야 한다. 이름이 같은 익명 방문자 쿠키는 응답만으로 가르지 못하므로 §4-1 대조로 본다. 신원 확인 요청은 없다.
- 계정 참조는 시험 계정 자격·세션 연속성까지다. 대상 내부 주체 ID의 독립 증명이 필요한 주장은 근거가 없으면 `insufficient`다(#999·#1001 판정 게이트 그대로).

## 7. 고정 사유

아래 표는 활성화 검토 중인 인증 준비·실행의 사유다. 현재 제품은 계정 연결 후보를 공통 사유 `candidate_account_verification_unavailable`로 차단한다.

| 사유 | 뜻 |
|---|---|
| `candidate_auth_preparation_unavailable` | 학습 방법·9칸 모두 없음 |
| `candidate_learned_login_unusable` + `reason` | 학습 방법이 있지만 쓸 수 없음(`learned_login_*`, `login_attempts_exhausted`) |
| `verification_plan_changed` | 승인 대기 중 인증 준비 원천이 바뀜 |
| `candidate_auth_preparation_changed` | 승인 뒤 실행 전에 방법·검증 사건(`verified_ref`, 해제 포함)·계정 결속이 바뀜(송신 0) |
| `candidate_login_in_progress` · `candidate_login_unresolved` | 같은 계정의 다른 선택 로그인이 진행 중 · 앞선 선택 로그인의 결과·해제를 남기지 못함(송신 0) |
| `learned_login_unverified` · `learned_login_verification_unavailable` (`candidate_learned_login_unusable`의 `reason`) | 학습 방법은 있지만 verified가 아님(learned뿐·해제됨) · `since` 읽기 경계가 없거나 읽지 못함 |
| `candidate_auth_failed` · `candidate_auth_result_unknown` · `candidate_auth_not_sent` | 로그인 실패·결과 불명·미전송(재현 송신 0, 재시도 없음) |
| `candidate_auth_endpoint_rejected` | 로그인 POST가 404·405(재현 송신 0, 재시도 없음). 연속 실패에 세지 않고 같은 로그인 경로 거절 수로 따로 셈(§2) |
| `candidate_first_read_login_redirect` | 대조 성립 전 첫 세션 읽기가 로그인 화면 경로로 3xx(§4 `login_form`): 남은 행동 미송신, verified 해제, 연속 실패에 셈 |
| `candidate_first_read_login_page` | 첫 세션 읽기 200이 학습 방법의 로그인 폼: 남은 행동 미송신, verified 유지, 연속 실패에 세지도 되돌리지도 않음 |
| `candidate_auth_unconfirmed` | 첫 세션 읽기 확인 불가(§5-1): 남은 행동 미송신, verified 해제 |
| `candidate_first_read_denied` | 9칸(v1) 계획의 첫 읽기 401·403: 남은 행동 미송신. 학습 로그인 계획은 401·403이어도 남은 행동을 보낸다 |
| `candidate_auth_contrast_missing` | 승인 행동을 모두 보냈으나 대조 미성립: 최종 모델 호출 0, 받은 관찰 저장, 판정 없음(§6) |

첫 읽기 사유(`candidate_first_read_*`·`candidate_auth_unconfirmed`)로 끝난 실행은 받은 첫 읽기 관찰을 실행 결과로 돌려주지만 판정·근거 저장은 하지 않는다.

## 8. 기존 기록 호환

- 저장된 v1 계획·완료 이력·판정 게이트 판본(`evidence_gate`)의 의미는 그대로다.
- 이 경로는 E③ 선언·확정 몫·verified 기록을 만들지 않는다.

## 9. 알려진 한계

- 원본 회차 디렉터리(`runs/<작업>`)를 보관 정책으로 지우면 verified 방법이라도 출처 재대조를 못 해 쓰지 않는다(안전 측).
- 첫 인증 읽기는 E② 실행기가 다음 행동을 보내기 전에 본다(검증된 영수증 + 그 시도의 #999 응답 구조 근거 + 아래 Location 경로, 새 요청 없음). 중단 사유면 남은 행동을 보내지 않고, 이미 받은 첫 읽기 관찰은 실행 결과로 돌려준 뒤 실행을 실패(§7 사유)로 끝낸다. 판정·근거 저장은 하지 않는다.
- E② 관찰은 3xx 응답의 Location이 요청과 같은 origin의 절대 경로일 때만 정리한 경로(`response_redirect_path`, 질의·조각 제외, `path.Clean`, 1024바이트 이하)를 남긴다. 다른 origin·상대 경로·상한 초과·우리 보호 값이 든 경로는 비우고, Location에 보호 값이 들어 있으면 E②가 그 응답을 돌려주지 않는다. 이 관찰이 후보 근거에 저장되면 진단 보고서 HTML·DOCX와 조치 상세에도 원문 그대로 보인다(2026-12-04 보고서 경로 가림 해제). 학습 로그인 계획에서 로그인 화면 경로로 가는 3xx는 막힘, 그 밖의 3xx는 열림(대조 대상), Location 경로가 없는 3xx는 확인 불가다. 상대 경로 Location은 로그인 화면과 비교하지 않으므로(모델 로그인 판정 `learnedlogin.RedirectPath`와 같은 기준) 확인 불가로 남는다.
- 첫 행동 HEAD는 본문이 없어 200 로그인 화면 복귀를 배제할 수 없으므로 학습 로그인 실행에서는 확인 불가이고, 그래서 학습 로그인 계획은 첫 행동이 HEAD인 분석 제안을 계획하지 않는다(실행하면 verified만 해제됨, 순서는 바꾸지 않음). HEAD는 대조 대상도 아니다.
- 2xx가 아닌 응답(404·500·400 등, 401·403 제외)은 완전히 받았고 세션을 실었어도 인증의 근거가 아니므로, 첫 행동이 원본 인증 관찰과 같은 재현(`normal_control` 제외)이고 그 원본 상태(계획 `first_read_status`)와 같을 때만 같은 인증 문맥으로 보고 계속 보낸다(오류 노출·검증 오류 후보의 재현 보존). 다르면 확인 불가다. 이런 URL은 대조 대상이 아니므로 다른 행동으로 대조가 서지 않으면 인증 미확인으로 끝난다.
- 비밀번호 칸만 있는 폼(비밀번호 변경 등)은 로그인 화면으로 보지 않는다. 다만 비밀번호 칸이 있는 화면은 열림으로도 보지 않아 대조에 쓰지 않는다. 응답 구조 근거가 제한(`limited`)되는 첫 읽기는 해제된다(확신이 없으면 해제, E③ 다시 검증으로 회복).
- 공개 페이지만 계획한 경우(세션 없이도 200)는 대조가 서지 않아 매번 인증 미확인으로 끝난다. 로그인이 조용히 실패해도 verified가 남은 채 실행마다 인증 미확인으로 끝날 수 있다(각 실행은 운영자 승인이 있어야 시작). 재사용 보류를 계정 목록 화면에서 따로 보이는 일은 화면 담당과 협의가 필요하다(지금은 해제와 같이 `learned`로 보임).
- 로그인 설정(9칸) 계획(v1)은 학습 방법이 없어 대조·로그인 화면 판정 없이 상태·세션·근거 검사만 하고, 첫 읽기 401·403은 지금처럼 남은 행동을 멈추며(`candidate_first_read_denied`), 첫 행동 HEAD·3xx 처리도 이전과 같다.
- 여러 준비 GET이 필요한 로그인, MFA·OTP·캡차, Basic 로그인은 범위 밖이다.
- 화면 표시(계획의 인증 준비 유형·준비 요청 수·출처 수준, 실패 사유)는 경준님 인계: [합성 fixture](fixtures/selected-candidate-learned-login.json).

## 10. G13 결정 제안 — D·A 공통 선택 로그인 실행 경계

상태: **결정 제안 / 팀 보안 리뷰 대기**(검토: 최민준 `mminjun`, 윤재상 `jsang01`). 3·4(인증 판단·중단 규칙)와 1·2의 허용 범위·실행당 총상한은 2026-12-04 합의([#1002 댓글](https://github.com/ABC2LAB/ABCDEF2LAB/pull/1002#issuecomment-7399541674))대로 고쳤다. 합의 전에는 9칸-2a 가드로 계정 연결 후보의 계획·승인·실행·저장 관찰 판정을 차단한다. G13 합의 뒤에도 제품 활성화에는 이 절 마지막의 조건과 별도 결정이 필요하다.

### 10-1. 기존 계획과 다른 점(숨기지 않음)

개발 계획의 D단계는 "배운 방법을 처음 인증 준비의 POST 한 번 모양으로 바꿔 씀, E② 허용 변경 없음"이다. 현재 구현은 D·A 모두 선택 실행 전용 호출 `BeginSelectedLoginCall`과 전용 규칙 대조 `matchSelectedLoginLocked`를 쓴다. 따라서 D단계도 E② 허용 변경이 있다.

| 구분 | D단계(준비 없음) | A단계(준비 GET + POST) |
|---|---|---|
| E② 호출 | `BeginSelectedLoginCall`(실행당 1개) | 같음 |
| 목적·규칙 | 로그인 POST `auth_prep` 규칙 1개(방법의 정확한 경로) | + 준비 GET `login_prep` 규칙 1개(정확한 준비 경로, 선택 실행에서만) |
| 호출 안 요청 | POST 최대 1 | GET 최대 1 → POST 최대 1(순서 고정) |
| 인증 대조 요청 | 세션 없는 GET, 열림인 계획 GET URL마다 1·실행당 ≤3(`contrast_requests`), 대조 성립 뒤 0 | 같음 |
| 실행 요청 상한 | 행동 ≤3 + 1 + 대조 ≤3 = **7** | 행동 ≤3 + 2 + 대조 ≤3 = **8** (익명 선택 검증은 행동 ≤3 = **3**) |
| 실행 시간 상한 | 90초(계획 `duration_seconds`) | 같음 |
| E③ 확정 몫 | 쓰지 않음(선택 실행은 확정 몫 0) | 같음 |
| 인증 준비 LLM 호출 | 0 | 0 |
| 자동 재시도·재전송 | 0(결과 불명이어도) | 0 |

추가되는 E② 권한은 선택 후보 검증 실행(`SelectedAccountRef`가 있는 실행)에 한정된 프로그램 호출 하나와 `login_prep` 목적 하나, 그리고 선택 실행의 대조 호출(`login_contrast`)에 보호 세션을 붙이지 않는 변경(계획 행동 규칙 안의 세션 없는 GET, §4-1)이다. 기존 처음 인증 준비(`BeginProgramCall auth_prep`), 확정 단계 다시 로그인(`BeginE3ReloginCall`), Worker 일반 진단, `refresh_session`, E③ 신원·데이터 요청의 허용 범위는 바뀌지 않는다.

### 10-2. 공통 경계를 제안하는 기술적 이유

- **재현 코드 하나**: 요청 재구성·CSRF·쿠키·응답 판정·세션 추출을 E③ 다시 로그인과 같은 `learnedlogin`·`e2HTTPLearnedLoginVia`로 한다. D를 9칸 모양으로 바꾸면 9칸(`diagnosisprep.TargetLogin`)이 표현하지 못하는 학습 방법(고정 추가 칸 `other_fields`, `set_cookie`·`json_field`·`continued` 세션 출처, 사용자 지정 세션 헤더)은 D에서 빠지거나 두 번째 변환기가 필요하다.
- **권한 결속 일관성**: 처음 인증 준비 호출은 로그인 설정으로 계정마다 보내고, 계획에 결속한 verified 방법 digest·송신 직전 재검사·예약 종료 판정 훅과 묶이지 않는다. 그것을 쓰려면 일반 인증 준비 경로를 고쳐야 해서 영향 범위가 더 넓다. 전용 호출은 선택 실행에서만 열리고 계획 전용 규칙만 맞춘다.
- **요청 수·시간**: 정상 경로의 대상 요청 수는 분리안과 같다(D: POST 1, A: GET 1 + POST 1). 두 방식의 처리 시간은 직접 비교하지 않았으므로 성능 우위를 주장하지 않는다.
- **시험 재사용**: D·A 정상·반례가 같은 호출 경로를 지나 한 묶음의 시험으로 덮인다(§10-6).

### 10-3. 권한 격리(코드로 확인한 집행 지점)

| 불변조건 | 집행 |
|---|---|
| 모델·Worker는 전용 호출을 열 수 없음 | 모델·Worker 요청은 Runner Bash → 프록시 → `BeginCallForIntent` 경로만 있고 `Execution`을 받지 못한다. 선택 실행에는 모델·Worker가 없다(행동은 프로그램이 낸다) |
| 일반 진단·E③ 회차에서 열 수 없음 | `BeginSelectedLoginCall`은 `SelectedAccountRef`가 없는 실행에서 `ErrConfig`. `login_prep` 규칙은 선택 실행이 아니면 `NewExecution`이 거부 |
| 전용 호출은 학습 로그인 목적만 | `doWithE3`: 선택 호출은 `learned_login`·`login_prep` 목적만, 일반 목적(`purpose==""`)·`auth_prep` 직접 송신 거부 |
| 전용 호출은 계획 전용 규칙만 | `matchSelectedLoginLocked`: POST는 `auth_prep` 규칙, GET은 `login_prep` 규칙과 정확한 경로, 질의·조각·제외 경로 거부. Worker 규칙(계획 행동)으로 보내지 못함 |
| 다른 호출은 학습 로그인 목적을 못 씀 | 학습 로그인 목적은 확정 단계 다시 로그인(`refresh_session`+확정 몫, Worker 승인 규칙)과 선택 호출만 받는다. 처음 인증 준비·Worker `refresh_session`은 `auth_prep`만 |
| 확정 몫을 쓰지 않음 | 선택 호출은 `e3Share=false`, 선택 실행 정책은 `e3_confirmation_requests=0` |
| 대조 요청은 세션 없이 계획 URL만 | `login_contrast` 호출은 GET·본문 없음만, Cookie·Authorization·대상 자격 헤더 거부, 선택 실행에서도 `SelectedSessionHeaders` 미적용, 계획 행동 규칙(정확한 경로·엄격 헤더)으로만 맞음. 진단 흐름 경계·요청별 승인 생략, 제외 경로·예산·감사·권한 재검사 그대로. 실행기는 열림 GET URL마다 1·`contrast_requests`까지만 연다 |
| 요청 횟수·순서 | 실행당 선택 호출 1개(두 번째 `ErrConfig`), 호출당 준비 GET 1·로그인 POST 1, `login_prep` 규칙이 있으면 준비 GET의 응답 해석·감사 성공 뒤에만 POST, POST 뒤 준비 GET 거부. 받아들인 요청 수는 송신·파싱 결과와 상관없이 남는다(실패·결과 불명 뒤 재전송 불가). 실행 전체는 `max_requests`(행동 + 준비 요청 + 대조 요청) 예산 |
| 선택 계정 하나 | 실행 정책 `auth.accounts` 1개, 다른 계정 자격 사본 삭제, 재현 요청에는 그 계정 보호 세션만 붙고(`SelectedSessionHeaders`) 실제 송신 헤더가 그 세션과 맞을 때만 계정 참조를 남김 |
| TLS·네트워크·제외 경로 | 기존 E② 경로 그대로(규칙의 연결 IP·SPKI·origin, 운영자 제외 경로) |

### 10-4. 운영자 승인 한 번

운영자는 로그인 준비를 포함한 계획 하나를 승인한다. 계획에는 대상·승인 판본, 선택 계정 참조, 원본 후보·근거 digest, 학습 방법 digest(`login_digest`), `verified_ref`, 로그인 POST 경로, 준비 GET 경로, 재현·정상 대조 행동, 인증 대조 요청 상한(`contrast_requests`), 요청 예산(`max_requests`), 실행 시간, 만료, 첫 인증 읽기 기준 상태(`first_read_status`)가 들어가고 계획 digest로 묶인다. 승인된 프로그램 인증 준비에 요청별 승인을 다시 묻지 않는다(승인 방식 `preauthorized_scope`). 승인 뒤 계획 내용·verified 사건·방법·자격·대상 판본이 바뀌면 실행하지 않는다(§5).

### 10-5. 인증 대조와 첫 인증 읽기(2026-12-04 합의)

로그인 뒤 별도 신원·로그인 확인 GET과 인증 준비용 모델 호출은 없다. 이전 회차 세션은 쓰지 않고 이번 실행에서 새로 로그인한다. 인증 근거는 §4-1 대조(계획 GET의 검증된 E② 영수증·#999 구조 근거·Location 경로 + 같은 URL의 세션 없는 GET 결과)뿐이다.

- 첫 세션 읽기: 세션 귀속·응답 완료 확인 → 401·403은 계속 보내고 verified 유지 → 로그인 화면 경로 3xx는 중단·해제 → 그 밖의 같은 origin 3xx는 열림 → Location 경로 없는 3xx는 확인 불가(중단·해제) → 원본과 다른 4xx·5xx·HEAD·근거 부족은 확인 불가(중단·해제) → 200 학습 로그인 폼은 중단·verified 유지(§5-1 표).
- 대조 성립: succeeded, verified 유지, 최종 모델이 받은 관찰로 판정한다.
- 대조 미성립(중단 사유 없이 승인 행동을 모두 보냄): 최종 모델 호출 0, 받은 관찰을 근거로 남기고 판정 없음(§6).
- 첫 읽기가 401·403이어도 남은 승인 행동을 보내므로 실제 송신 건수는 이전(첫 읽기 401·403이면 1)보다 늘 수 있다. 실행당 총량은 `max_requests`가 막는다.
- 학습 로그인 계획은 첫 행동이 HEAD인 분석 제안을 계획하지 않는다(행동 추가·순서 변경 없음). HEAD만 있는 인증 검증은 학습 로그인 경로에서 지원하지 않는다.

### 10-6. 시험 근거

- E② 단위(`e2proxy/selected_login_test.go`): 계획 규칙·예산, 계획 밖 거부, 선택 실행 한정, 목적 규칙 모호성, 호출 2개·준비 없이 POST·준비 파싱 실패 뒤 POST와 재시도 거부·준비/POST 중복·POST 뒤 준비·예산 소진(`TestSelectedLoginCountAndOrderGuard`).
- 실제 러너·E²·PG, 학습 로그인(`TestSelectedLearnedContrastRealE2Postgres`, 2026-12-04): 로그인 1회 · 대조 요청은 계획 GET URL로만 · 계획 관찰에 대조 요청 없음. 세션 없는 401 → 대조 성립·대조 1; 세션 없는 404 + 세션 200 → 성립; 첫 읽기 403 → 남은 행동 송신(읽기 3) 뒤 성립; 공개 페이지(세션 없이도 200) → 대조 3·`candidate_auth_contrast_missing`·관찰 3; 첫 읽기 302 `/login` → 읽기 1·대조 0·`candidate_first_read_login_redirect`.
- 실제 러너·E²·PG, 9칸(`TestSelectedCandidateFirstReadStopsRemainingActionsRealE2Postgres`): 첫 읽기 401·403 뒤 대상 수신 1(이전과 같음).
- 대조 단위: `TestSelectedContrastStep`(열림·막힘·404 규칙, 3xx Location 유무, 비밀번호 화면·근거 제한·HEAD·다른 계정 제외, URL마다 1·실패 재전송 없음, 성립 뒤 미송신, 같은 URL 막힘만 `session_ended`), `TestCandidateContrastRequests`(서로 다른 GET URL 수·상한 3·총상한).
- E② 단위: `TestSelectedContrastCallCarriesNoSession`(대조 호출에 보호 세션이 붙지 않음, 세션 헤더를 실으면 거부. 세션 미부착 분기를 지운 변이에서 실패 확인), `TestObservationRedirectPathSameOriginOnly`(같은 origin 절대 경로만·보호 값 미기록).
- 로그인 상한: `TestSelectedCandidateConsecutiveAuthFailures`(404·405 실행은 세지도 되돌리지도 않음), `TestCandidateAuthFailureReasonSeparatesEndpointRejection`(404·405만 따로, 결과 불명·미전송은 그대로), `TestSelectedCandidateRecentAuthFailuresQueryPostgres`(빈 조회 스키마), `TestSelectedCandidateLoginRefusalWithStoredExecutionsPostgres`(실제 결속 실행 10회 이상, 경로별 거절 누적과 건너뜀 뒤 연속 실패 3회).
- 예약 종료 판정: `TestCandidateSelectedLoginClassify`(§5-1 표의 해제·보류·유지·`request_failed`·`unconfirmed`·`authenticated`). 정책 상한: `TestShapeCandidateLLMPolicyWithLearnedLogin`(대조 상한이 요청·호출 상한에만 더해지고 규칙 수는 그대로, 대조 상한이 빠진 계획 거부).
- 첫 읽기·계획 단위: `TestSelectedFirstReadRefusal`(귀속 확인 선행, 401·403 계속, 3xx 로그인 경로·준비 로그인 화면·그 밖 경로·Location 없음, 로그인 화면·비밀번호 변경·404/500/400 원본 대비·HEAD·근거 생략, 9칸 판정 불변), `TestSelectedAuthenticatedPlanFirstReadBinding`.
- 생명주기: verified 전용 선택·since·세대 재대조·같은 시각 재학습, 예약 1개·재시작 고아 예약 해제·해제 저장 실패 fail-closed·늦은 실패가 새 verified를 해제하지 않음·결과 훅 누락은 결과 불명(cmd 시험).
- 아래 제품 확인은 G13 3·4 반영 **전** HEAD 기준이다(대조 요청·새 첫 읽기 규칙은 제품 재확인 필요).
- 제품(2026-11-29, 통합 시험 이미지 `7dc6eac2` = 이 브랜치 + #1003·#1005·#1001, 소유 VAmPI·합성 모델, 유료·외부 0, 9칸 없는 계정):
  - D(준비 없음): 실제 E③ verified → 선택 실행 2회 연속 각 로그인 POST 1·인증 재현 1·승인 전 0, `model_supported`, verified 유지, 승인~종료 1.1초.
  - A(JSON CSRF `/api/csrf`, HTML hidden `/csrf-form`): 각 준비 GET 1 → POST 1 → 재현 1, `model_supported`, 계획 `max_requests` 3, 승인~종료 1.6초.
  - 반례: 첫 읽기 403(D) → `candidate_first_read_denied`, 로그인 화면 복귀(A) → `candidate_first_read_login_page`, 둘 다 첫 읽기 뒤 송신 0·verified 해제.
  - 회귀: 선택 후보 S03(learned만 → 계획 409, 송신 0)·S03A(익명, 자격 헤더 0)·S10(#1001 게이트 v2 `insufficient`) PASS.
  - 처리 시간은 이 HEAD에서만 쟀다(같은 조건의 수정 전 HEAD 비교는 하지 않음). 합성 모델 결과라 실제 LLM 품질 근거가 아니다.

### 10-7. 내부 처리 비용(실측)과 최적화 판단

`candidateLoginChoice`(계획·실행 전 결속·매 송신 직전 재검사가 쓰는 같은 판독, 출처 재대조 포함)를 보호 기록 크기별로 쟀다(2026-11-29, WSL2 14코어, 반복 50회 평균, 측정 전용 시험은 커밋하지 않음).

| 원본 회차 기록 | 1회 비용 | 할당 |
|---|---:|---:|
| 탐색 출처, 시도 행 1 | 0.64ms | 186KB |
| 시도 행 100 / 500 / 2000 | 6.6 / 28.8 / 115ms | 3.4 / 16 / 65MB |
| 진단 출처, E② 저널 1 / 200 / 2000건 | 0.52 / 3.4 / 28ms | 0.2 / 1.6 / 15MB |
| 저널 2000 + 시도 행 2000 | 143ms | 80MB |
| 잠금 안 판독(`learnedLoginMethodState`) | 24µs(크기와 무관) | — |

- 측정된 전체 비용은 탐색 시도 행 수와 진단 저널 사건 수에 따라 각각 증가한다. 잠금 안 판독은 24~26µs였으므로, 이 단독 측정에서는 전체 시간의 주된 부분이 아니다. 엄격 파싱(`learnedlogin.ParseRows`, 중복 키 검사)과 저널 검증의 개별 비율·동시 실행 잠금 경합은 따로 측정하지 않았다.
- 소유 VAmPI 회차의 시도 행은 4~8개였다. 선택 검증은 계획·실행 전 결속·각 송신 직전에 이 판독을 반복하므로 실제 회차의 총 비용은 단일 호출 수치보다 크다. 대상 요청·모델 호출까지 포함한 전후 비교는 하지 않았으며, 수천 행에서 선형 증가하는 비용을 알면서도 지금은 **최적화하지 않는다**(매 송신 직전 재검사와 원본 기록 재대조 유지).
- 후속 후보(미적용): 시도 기록 파일을 매번 읽어 내용 SHA-256이 같을 때만 파싱 결과를 재사용(삭제·손상·교체는 매번 해시로 감지, 인계 실패 표지·verified·예약은 매번 확인). 수천 행 회차가 실제로 생길 때 검토한다. 시간 기반 캐시·재검사 생략은 하지 않는다.

### 10-8. 팀 결정 요청

| # | 결정 | 현재 구현 | 보안 영향 | 성능 영향 | 남은 위험 |
|---|---|---|---|---|---|
| 1 | D·A 모두 선택 실행 전용 `BeginSelectedLoginCall` 사용 | 구현됨(§10-1·10-3) | 선택 실행 한정 새 프로그램 호출 + 전용 규칙 대조. 기존 경로 불변 | 요청 수 분리안과 동일, 시간 미비교 | 개발 계획 D단계 문구와 다름(승인 시 문구 변경 필요) |
| 2 | D: POST 1, A: 준비 GET 1 → POST 1 실행 계약 + 대조 요청 ≤3 | E② 호출 단위로 횟수·순서와 준비 응답 해석 성공 집행, 실행 예산 7/8(12/04 합의, 이전 4/5) | 실패·결과 불명 재전송 불가, 대조 요청도 URL마다 1 | 정상 경로에 대조 요청 1~3 추가 | 여러 준비 요청·MFA·캡차 미지원 |
| 3 | 별도 신원 확인 요청 없이 모델 로그인 §4 `authenticated_contrast`로 인증 판단(12/04 합의) | 구현됨(§4-1·§10-5) | 세션 없는 GET만 추가, 대조는 내부 주체 ID 증명 아님 | 대조 요청 ≤3·모델 0 추가 | 공개 페이지만 계획하면 매번 인증 미확인, 로그인 화면 판정은 학습 방법 폼 모양·같은 origin Location 경로에 의존 |
| 4 | 로그인 시도 결과 표(해제·보류·유지)와 인증 미확인 끝(12/04 합의) | 구현됨(§5-1·§6) | 401·403은 그 요청의 결과(verified 유지), 로그인 실패 신호만 해제 | 첫 읽기 401·403 뒤에도 남은 행동 송신, 미확인 끝은 모델 0 | 로그인이 조용히 실패해도 verified가 남을 수 있음(실행마다 운영자 승인), 첫 읽기 확인 불가 정리는 후속 |
| 5 | 현재 권한·보호 기록 검증을 유지하는 범위에서만 내부 최적화 | 최적화 미적용(§10-7) | 재검사 유지 | 단일 판독 실측 0.52~143ms(기록 크기별) | 수천 행 회차는 선형 증가 |

승인 시 함께 바꿀 문서(제안, 담당자 승인 뒤 반영): 개발 계획(#1003) D단계 문구를 "D: 준비 없는 학습 방법, 선택 실행 전용 호출(`BeginSelectedLoginCall`)로 로그인 POST 한 번(E② 선택 실행 한정 호출 추가)"으로, A단계를 "같은 호출로 준비 GET 한 번(`login_prep`) 뒤 POST 한 번"으로.

제품 활성화 조건: 위 결정 1~5 팀 승인, #987·#1003 병합 뒤 #1002 재통합·base `dev` 정리(G16), 최신 HEAD CI·제품 합성 재확인, 공식 측정 종료.

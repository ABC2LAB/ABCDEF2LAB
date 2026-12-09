# 선택 후보 검증: 소유 합성 제품 수용시험

이 시험은 `selected_candidate_product_acceptance.py`가 실제 제품 관리 API를 호출한다. 제품 설치, PostgreSQL 16, 보호 준비 서비스, E② Host, 격리 Runner, 로컬 합성 모델, 소유 HTTPS 대상 및 DNS 증명을 사용한다. OpenRouter와 외부 대상에 송신하지 않는다. 합성 모델의 판정은 실제 LLM 품질 측정이 아니다.

## 격리와 재실행

- 전용 worktree와 Compose 프로젝트를 사용한다. 다른 세션의 컨테이너, DB, 네트워크 및 볼륨은 중지하거나 삭제하지 않는다.
- 기본 Compose의 `172.31.252.0/24`와 `172.31.253.0/24`가 다른 프로젝트에서 사용 중이면 `scripts/eval/prepare_selected_owned_compose.py <시나리오>`로 같은 디렉터리에 `10.93.*` 전용 Compose 사본을 만든다. 지원 시나리오는 스크립트의 `MODES`를 따른다. 이 사본은 커밋하지 않는다. 해당 대역도 점유됐다면 충돌하지 않는 새 전용 대역을 설계·검증한 후 실행한다.
- `scripts/eval/create_selected_owned_install.py <새 0700 디렉터리> 10.93 --scenario <ID>`로 비공개 설치 입력을 만든다. `--scenario`가 시나리오에 필요한 설치 조건을 넣는다: S03·S04는 합성 대상의 로그인 POST 승인(이 시험에서만), S07B는 설치 회차 한도 `max_runs=1`(그 밖은 8). 옛 방식인 마지막 인자 `allow-login-post`도 받는다. `--llm-records`를 주면 제품 모델 호출 기록(설치 입력 `llm_records.enabled`, ⑥-2c 뒤 제품)을 켠다. 없으면 그 칸을 넣지 않는다. 수용 대본이 설치 회차 한도 소진을 기대하는 시나리오와 생성기의 한 회차 목록이 같은지 시험이 대조한다(2026-11-30 러너 합성에서 S07B를 기본 8로 띄워 실패한 뒤). S03·S04 회차는 워크플로 자동 모드(`ai_auto_v1`)로 돌고 시작 주소는 합성 대상의 공개 로그인 화면(`/login`)이다(상품 경로는 세션 없이 401이라 크롤 시작이 될 수 없다). 진단 Worker의 합성 모델이 지침의 등록 계정 줄로 대상 로그인 API에 직접 로그인한다(모델 로그인 계약 §2-2: 진단 단계 로그인은 쓰기 승인 범위를 따른다). 프로그램은 세션을 채우지 않는다. 생성된 자격값과 DNS 제어 토큰은 출력·커밋하지 않는다.
- 제품과 fixture 이미지는 같은 **전체 커밋 SHA**를 `VCS_REF`로 빌드한다. 수용 스크립트는 두 이미지의 revision label이 `--head`와 일치하지 않으면 시작하지 않는다. 기존 S01~S09 시나리오는 각자 새 설치·DB 볼륨을 쓴다. `99536a7e`부터 fixture의 목표 증명은 현재 Planner `graph_overview`의 열린 목표와 저장 후보 fact를 산출한 의도·yield 결속을 사용하며, 빈 DB의 고정 노드 번호에 의존하지 않는다. 같은 설치의 연속 진단 제품 재시험은 아래에 별도 기록한다.
- 생성된 Compose 사본 네 개를 순서대로 `docker compose -p pr950-selected93 -f <base> -f <acceptance> -f <selected> -f <scenario>`에 준다. `PRODUCT_SOURCE_SHA`, `PRODUCT_TAG`, `PRODUCT_INSTALL_FILE`, `PRODUCT_POSTGRES_PASSWORD_FILE`, loopback 제품·fixture 포트를 지정해 `up -d --no-build --wait`한다. `fixture-init`의 `/target-tls/control-token`을 전용 0600 파일로 복사한 뒤 `python3 -I scripts/eval/selected_candidate_product_acceptance.py <install.json> <dns-token> --head <SHA> --scenario <ID>`를 실행한다. 끝나면 **자신의 프로젝트만** `down -v`한다.

수용 스크립트는 원본 후보 1건, 정상 종료와 감사 완료, 승인 전 대상 송신 0건, 승인 후 송신 수, 범위 밖 송신 0건, 최신 보고서 후보 상태, 내부용·공유용 HTML/DOCX 200 및 합성 자격값 비노출을 검사한다. S03·S04는 계정 붙은 후보다(9칸-2a, 2026-11-29): 원 회차 검사(모델 로그인 1건, 회차 `account_auth`가 `authenticated`, 인증 읽기, 모델의 세션 없는 대조 읽기 1건은 인증 읽기에서 뺌, 후보 1건)는 그대로이고, 선택 검증(#950)은 계획 API가 409 `candidate_account_verification_unavailable`로 거부한다(대본은 대상 로그인 방식 9칸을 넣으므로 '9칸이 있어도 409'를 끝에서 끝까지 본다). 상태는 `analysis_ready` 그대로, #950 로그인 송신 0 · 후속 인증 읽기 0 · 대상 송신 0 · 모델 호출 0, 결정적 판정 없음. S04(계획 뒤 결속 계정 교체 → 후속 송신 차단)는 계획이 생기지 않아 같은 409를 보며, 계정 교체 뒤 후속 송신 차단 검사는 모델 로그인 연결(D · A) 때 되살린다. S05는 정확한 Query·헤더 정상 대조 요청을 센다. S06은 모델의 POST 제안과 Body 입력의 계획 API 거부를 확인한다. S07은 바뀐 계획 digest의 승인 거절과 사용자의 거부, S07B는 소유 설치의 `max_runs=1`에서 후보 예약 실패, S07P는 계획 만료, S07R은 첫 후속 GET을 지연시킨 사이 대상 승인을 철회하고 남은 송신을 차단하는지 확인한다. S08은 모델의 존재하지 않는 출처 인용이 최종 판정으로 저장되지 않는지 확인한다. S09C·S09R·S09M은 각각 실행 중 취소, 대상 응답 중 준비 서비스 강제 종료·재시작, 최종 모델 응답 중 준비 서비스 강제 종료·재시작을 검사한다. 지연·종료 제어는 소유 fixture에만 적용한다.

S09M은 재시작 후 **새** 선택 요청의 정상 완료를 확인한다. S09R은 전송 중 결과가 불명인 Host 저널의 복구를 거부하는 현재 E② 계약을 확인하고, 새 요청도 송신·확정 없이 차단되는지 검사한다. 이 상태에서 후속 진단이 정상 시작할 수 있다고 주장하지 않는다. 안전한 운영자 복구 절차는 별도 계약이 필요하다. 끊긴 기존 요청 자체는 재전송하지 않는다.

### 같은 설치 연속 회차 재시험 (2026-11-26)

HEAD `99536a7e`의 제품·fixture 이미지를 같은 SHA로 빌드하고, 독립 Compose 프로젝트 `pr950-repeat1126`의 동일 DB·Host 볼륨에서 S02를 두 번 연속 실행했다. 두 번째는 `--reuse-target`으로 기존 승인 대상을 사용했다. **두 회차 모두 PASS**: 일반 진단 `audit_complete=true`, 후보 1건, 승인 전 추가 송신 0건, 승인 후 GET 1건, 범위 밖 송신 0건, 내부·공유 HTML/DOCX 4종 출력, `model_supported`. 로컬 합성 모델만 사용했고 유료 모델 호출 0건이다. 첫 시도 HEAD `7efdf85f`는 탐색 의도가 범위 밖 시도 때문에 `blocked`인 상황에서도 후보 사실을 저장했으나 fixture가 `done` 의도만 선택해 진단 완료를 놓쳤다. `99536a7e`는 실제 저장 후보 fact의 의도·yield 결속을 요구하며 `blocked`를 허용한다. 실패한 첫 시도는 별도 소유 볼륨에서 종료·정리한 뒤 빈 시험 볼륨으로 재시험했다. 이 결과는 복구를 거친 R03과 별개의 연속 회차 시험이다.

## 범위와 완료 기준

| 시나리오 | 제품 수용 범위 | 결과 기록 |
| --- | --- | --- |
| S01 | 봉인된 독립 저장 관찰 재사용, 추가 대상 송신 0건 | 시나리오별 실행 출력과 PR 코멘트 |
| S02 | 새 E② 읽기, Host 감사·봉인, 최신 보고서 | 시나리오별 실행 출력과 PR 코멘트 |
| S03 | 계정 붙은 후보(9칸 있음): 계획 API 409 `candidate_account_verification_unavailable`, #950 로그인·대상·모델 송신 0, 결정적 판정 없음(9칸-2a). 원 회차 모델 로그인·인증 읽기는 그대로 | 시나리오별 실행 출력과 PR 코멘트 |
| S04 | S03과 같은 409(계획이 생기지 않음). 계정 교체 뒤 후속 송신 차단 검사는 D · A 때 되살림 | 시나리오별 실행 출력과 PR 코멘트 |
| S03A | 시험 계정 자격만 등록한 대상(로그인 방식 9칸 없이 결속, 9칸-1)의 익명 후보 선택 검증 — S02와 같은 비인증 대상 · 흐름에, 계정 응답에 `login_method_missing` 없음 · 회차 `account_auth`에 그 계정(결속) · 대상이 받은 자격 헤더(Authorization · Cookie) 요청 0건 · 후속 GET 1건 · 범위 밖 0건을 더 본다 | 시나리오별 실행 출력과 PR 코멘트 |
| S05 | 재현 요청과 구조화된 정상 대조 요청 | 시나리오별 실행 출력과 PR 코멘트 |
| S06 | Body·상태 변경 미지원 | 제품 계획 API의 400/409 거부, 추가 대상 송신 0건, 결정적 판정 없음. 원 회차 로그인 POST는 S03에서 별도 확인 |
| S07 | 계획 digest 불일치와 운영자 거부 | 제품 API 및 이력. S07B는 설치 회차 한도 소진, S07P는 계획 만료, S07R은 승인 후 철회로 남은 송신 차단. 요청·시간 상한은 실행기와 E② 회귀시험으로 별도 확인 |
| S08 | 모델의 잘못된 근거 인용·근거 부족 오판 | S08 제품 시험과 합성 제공자 `TestCandidateFinalModelUsesPinnedSyntheticProviderPostgres`, 봉인·문맥 불일치 회귀시험을 구분해 기록 |
| S09 | 중복 선택·승인 대기 중 재시작·취소 멱등성·실행 중단·결과 불명 | S09 제품 시험과 S09C(실행 중 취소), S09R(대상 응답 불명), S09M(모델 응답 불명)의 실제 대상 수신·모델 호출 수를 기록 |
| S10 | 원본·정상 대조만 인용한 확정 주장(게이트 v2 재현 인용 반례) | 승인 후 GET 2건(재현·정상 대조), `completed`·`insufficient`, `final_verdict.reason=reproduction_not_cited`, `evidence_gate=selected/evidence-gate-v2`, 보고서 결정 판정 없음 |
| 별도 회귀 | 기존 E③·보고서·#918 회귀 | Go/DB/race/CI와 별도 제품 회귀 결과 |

표의 수용 범위를 실행하지 않은 경우 PASS로 표시하지 않는다. 비 IDOR `model_supported`는 프로그램의 `confirmed`나 E③ IDOR 확정과 구별한다. 실제 로컬 LLM 품질 측정은 별도 평가 러너의 승인된 로컬 모델과 정답 사례가 있을 때 수행한다.

## `llm/v2` 세션 수용 (범용 재현 검증, V01~V08)

`scripts/eval/selected_session_product_acceptance.py`가 같은 소유 스택(설치·PostgreSQL 16·준비 서비스·E② Host·격리 Runner·합성 모델·소유 HTTPS 대상·DNS 증명)에서 `method: "llm/v2"` 세션을 제품 관리 API로 끝까지 돈다. 원 진단 회차와 후보 1건은 S02(V07은 S03)와 같다. 세션 모델 단계는 합성 모델 대본(`cmd/product-fixture/session_model.go`)이 답한다. 대본은 입력의 관찰 출처와 프로그램 사실 검토만 읽는다. V08에서는 반박된 사실 검토에도 결정적 판정을 내도록 해 제품 게이트의 강등을 확인한다. 정답지·취약점 목록은 입력에 없다. 합성 판정은 실제 모델 품질 측정이 아니다.

- 준비: `prepare_selected_owned_compose.py <V..>`가 시나리오 overlay에 합성 모델 대본과 관리 API 켜기 설정 `JINDO_SELECTED_VERIFY_SESSION: '1'`을 넣는다(생성 사본에만, 커밋 Compose와 제품 기본값은 꺼짐 그대로). V07은 S03과 같은 로그인 대상·설치 조건(`create_selected_owned_install.py ... --scenario V07`이 로그인 POST 승인)을 쓴다.
- 실행: S 시나리오와 같은 이미지·Compose 순서로 띄운 뒤 `python3 -I scripts/eval/selected_session_product_acceptance.py <install.json> <dns-token> --head <SHA> --scenario <V..>`. 시나리오마다 새 설치·DB 볼륨을 쓰고, 끝나면 자신의 프로젝트만 `down -v`한다.
- 대본은 단계마다 대상 수신 수(승인 경로·범위 밖)·모델 호출 수·로그인 수를 fixture `/stats`로 세고, 이력 API의 최신 사건·`session` 칸과 보고서 항목 판정·HTML/DOCX의 제어 비밀 비노출을 본다.

| 시나리오 | 계약 수용 항목 | 끝에서 끝까지 확인 |
| --- | --- | --- |
| V01 | S1·S3·S8·S10 | 첫 검토(모델 1회, 송신 0)에서 범위 밖 제안이 `action_outside_approved_scope`로 빠짐 → 다른 검토 digest 계획 409 → 같은 조건 재현 1건 계획(재호출 같은 digest) → 다른 계획 digest 승인 409 → 승인 전 송신 0 → 승인 → 실제 E② 송신 1·범위 밖 0 → 모델 검토 1회 → `completed`·`model_supported`(게이트 통과, 원본·재현 인용) → 완료 뒤 취소 409 → 보고서 `model_supported` |
| V02 | S2·S5 | 관찰과 어긋나는 다른 주장(JSON 응답)이 같은 경로로 재현 1건 뒤 `model_refuted` |
| V03 | S9 | 쓰기 메서드·요청 본문 제안만 → 정확한 사유(`required_capability_unsupported`, 빠진 사유 2개)로 판단 불가, 송신 0, 모델 1회, 계획 409 |
| V04 | S4·S10 | 업무 질문 → 계획·답 없는 재검토 409 → 답(되풀이 같음, 다른 답 409) → 송신 0 → 재검토(모델 2회째) → 계획 → 거절 → 거절 뒤 승인 409, 송신 0 |
| V05 | S10 | 승인 뒤 대상 응답을 잡아 둔 동안 취소 → `cancelled`·`candidate_session_cancelled`, 대상의 15초 지연 뒤 7초를 더 기다려도 송신 1(잡아 둔 것)·검토 모델 호출 0 |
| V06 | S12 | 같은 후보에 `llm/v1` 완료(`model_supported`) 뒤 `llm/v2` 완료, 이력에 두 방법이 새것부터 함께 읽히고 v1 행 불변 |
| V07 | S6 경계 | 모델 로그인 원 회차의 계정 붙은 후보 → 세션 첫 검토가 익명 라운드 대신 `candidate_account_verification_unavailable` 판단 불가, 로그인·송신 0 |
| V08 | S8 경계 | 모델이 원본 주장에 어긋나는 재현 결과를 보고도 `confirmed` 결론을 내면 제품 게이트가 `claim_fact_contradicted`로 판단 불가로 낮춤 |

S6의 인증 라운드 자체(계정 문맥 재현)는 9칸-2a 가드로 실행하지 않는다(NOT_RUN). 위 표의 시나리오를 실행해 PASS 출력을 남기기 전에는 PASS로 적지 않는다.

### 실행 결과 (2026-12-09)

PR3b `f207f58c` 위 미커밋 작업 트리를 임시 index로 묶은 tree `f5b3c30518aa2f9cf2c7f3e7e707f2fc9205a8ab`로 제품·fixture 이미지를 빌드하고(`VCS_REF`·`--head` = 이 tree), 시나리오마다 새 설치·DB 볼륨(`sess57-<시나리오>`, 10.93 대역)으로 실행했다. 결과 기록 뒤 바뀐 것은 이 절과 계약 문서뿐이다(코드·대본은 같은 tree). 로컬 합성 모델만 썼고 유료 모델 호출 0건이다. 송신은 승인 경로 대상 수신, 모델은 합성 모델 호출 수(세션 구간)다.

| 시나리오 | 결과 | 송신 | 범위 밖 | 모델 | 최종 상태·판정 | 보고서 |
| --- | --- | --- | --- | --- | --- | --- |
| V01 | PASS | 1 | 0 | 2 | `completed`·`model_supported`(빠진 제안 `[{index:1, action_outside_approved_scope}]`) | `model_supported` |
| V02 | PASS | 1 | 0 | 2 | `completed`·`model_refuted` | `model_refuted` |
| V03 | PASS | 0 | 0 | 1 | `completed`·`insufficient`·`required_capability_unsupported` | 결정 판정 없음 |
| V04 | PASS | 0 | 0 | 2 | `rejected`·`user_rejected` | 결정 판정 없음 |
| V05 | PASS | 1(잡아 둔 것) | 0 | 1 | `cancelled`·`candidate_session_cancelled` | 결정 판정 없음 |
| V06 | PASS | v1 1 → v2 1 | 0 | v1 2 → v2 2 | v1·v2 모두 `model_supported`, 이력 `[llm/v2, llm/v1]`·v1 행 불변 | `model_supported` |
| V07 | PASS (후속 합성 빌드) | 0 | 0 | — | `completed`·`insufficient`·`candidate_account_verification_unavailable`, 로그인 0 | 결정 판정 없음 |
| V08 | PASS (#1246 HEAD `50e42507`) | 1 | 0 | 2 | `completed`·`insufficient`·`claim_fact_contradicted` (모델 제안 `model_supported`) | `review` |

첫 빌드의 V07은 세션 단계에 닿지 못했다. Planner가 의도 #6(`e2_http_policy_limited`로 blocked) 뒤 새 의도를 내지 않아 회차가 `running`에 머물렀고, 같은 이미지의 대조 S03도 멈췄다. 이후 dev `e612e872` + 이 PR + #1259의 합성 트리 `bae2b8a3`를 동일한 제품·fixture 이미지 revision으로 빌드해 V07과 대조 S03을 다시 실행해 PASS했다. V07은 `llm/v2`의 `insufficient`·`candidate_account_verification_unavailable`로 끝났고 송신·로그인·범위 밖 송신이 모두 0이었다. 같은 빌드의 V01과 S02도 PASS했다. 유료 모델 호출은 없었다. 이 결과는 합성 트리에서의 수용이며 현재 PR HEAD 자체의 제품 재실행 결과는 아니다. 계정 붙은 원본의 세션 거부는 `TestCandidateSessionRoundBindingPostgres/account-bound`(PG)도 본다. V08은 별도로 #1246 코드 HEAD `50e42507550bfafeec8eae2e4820bca36cee439c`의 제품·fixture 이미지를 같은 revision으로 빌드하고 전용 설치·DB 볼륨에서 실행해 PASS했다. 모델은 과신한 `confirmed`를 제안했지만 프로그램 사실 검토는 확정을 허용하지 않아 제품 최종 판정과 보고서는 각각 `insufficient`·`review`로 남았다. 재현 송신 1건, 범위 밖 0건, 합성 모델 호출 2건, 유료 모델 호출 0건이었다.

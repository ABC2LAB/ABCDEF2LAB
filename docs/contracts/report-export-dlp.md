# 보고서 내보내기 — 가림 없음

상태: 2026-11-30 DLP 폐기 ⑥-2a로 이 문서의 이전 정책('공유용 리포트 export DLP', 자유문장·URL·원문 전체 마스킹)을 걷었다. 제품 기록(보고서·로그·근거 파일·화면)은 내부 담당자만 보므로 대상 응답과 시험 계정 자격·세션 값을 가리지 않는다(CLAUDE.md 절대규칙 2, 2026-11-26). 보고서의 독자는 내부 담당자 하나이고 공유용 사본은 없다(사용자 결정 A4, 2026-11-26).

## 적용 경계

- 제품(첫 진단) 보고서: 종합 보고서 `GET /api/report/diagnostic`(HTML·Word·`format=review-json`), 조치 자료 `GET`·`POST /api/report/diagnostic/remediation`, 프롬프트 복사 `GET /api/report/diagnostic/remediation/prompt`. 공개 범위는 내부 상세 하나다. `audience`는 비우거나 `internal`이다. `audience=shared`는 고정 400("공유용 사본은 없습니다. 보고서는 내부 상세 하나입니다…")이고, 그 밖의 값은 전처럼 400이다. 캡처 이미지 `GET /api/report/diagnostic/image`는 전처럼 `audience=internal`만 받는다. 화면의 내려받기는 내부 상세 하나라 공개 범위를 이름에 붙이지 않은 'HTML 보고서'·'Word 보고서' 두 버튼이다.
- 엔진(원본 ARTEX) 모드: 그래프 보고서 `report.Markdown`·`GET /api/report`, 취약점 내보내기 `GET /api/exploration/findings/export`(`md-single`·`md-zip`·`csv`·`json`), `FindingsMarkdown`·`SingleFindingMarkdown`·`FindingsCSV`·`FindingFilename`. 제품 모드는 이 경로를 열지 않는다.

조회 화면의 일반 DTO, 원본 트래픽 열람·내려받기 API, archive/restore, DB 저장, 모델 입력, `llm_records`(⑥-2c)는 이 문서의 범위가 아니다. E② 실행 통제와 권한 검사는 별개다.

## 그대로 나가는 칸

| 칸 | 출력 |
|---|---|
| 작업 제목·목표·설명, 취약점 이름·유형·요약·증거·상세 보고서·PoC, 후보·판정 글, 등급 근거 | 저장된 글 그대로(HTML·Word는 이스케이프) |
| 재현 단계(경로·전제·관찰), 업무 규칙 질문·답, 선택 검증 최종 판정 근거, 판정 사유 | 그대로 |
| 조치 번들(맥락·단계별 관찰·기술·예시·AI 프롬프트) | 그대로. 출력 사본은 중첩 문자열의 UTF-8·NUL만 검사한다 |
| 승인 범위(대상·경로·메서드·모델), 모델 사용량·단계별 정산, 워크플로·승인 이력 경로, 제품 판정 자원 종류 | 그대로 |
| URL, 트래픽 note·content type·요청/응답 헤더, 스냅샷·원본 트래픽 ID, 본문 hash | 그대로 |
| `md-zip` 요청·응답 | 증거마다 `request.http`·`response.http`(머리 + 빈 줄 + 본문)와 `request.bin`·`response.bin`(본문). 내보내기 시작 때 증거 결속(버전·binding)을 굳히며 본문을 개인 임시 디렉터리에 복사하고, 묶을 때 해시·길이를 다시 확인한다. 본문이 없거나 손상되면 묶지 않는다(오류 응답) |
| `json` 자산 | 자산 ID·종류·이름(원본 자산을 조회해 채움) |
| 심각도·상태·역할·메서드 | 저장 값 그대로. 정렬·집계·파일 이름에서는 정해진 심각도(`critical`·`high`·`medium`·`low`·`info`) 밖의 값을 미분류로 센다 |
| 파일 이름 | 정해진 심각도 + `finding` + 숫자 ID(제목 글자는 파일 이름에 넣지 않는다) |

보고서에서 '자격 값 N건을 가렸다'는 요약 줄과 공유용 문구(`[공유용 경로 비공개]`, `shared_omitted` 캡처 상태 등)는 더 생기지 않는다.

## 남는 검사

- 구조: 음수 참조·버전·길이·순서, 다른 finding 소유 binding, HTTP 상태(미관측 `0` 또는 `100..599` 밖), 표현할 수 없는 시각, 건수·크기 상한(finding 10,000건, binding·자산 참조 10,000개, 그래프 payload 합계 8 MiB, 종합 보고서 출력 상한)은 고정 오류로 막는다(`report.ErrExportBlocked`). 그래프 payload가 JSON 객체가 아니거나 칸 타입이 틀리면 막는다. 일부만 성공한 사본은 내지 않는다.
- 종합 보고서의 저장 결속·판정 일관성 검사(후보·확정·E③ 판정·조치 번들 digest·재현 단계·캡처 PNG 검증)는 그대로다.
- HTML 자동 이스케이프와 보안 헤더, Word 문서의 외부 관계·스크립트 없음은 그대로다.
- 보고서는 저장 원본을 읽기만 한다. DB 행·증거 파일·조치 artifact와 해시를 바꾸지 않는다.

## 제어 비밀

우리 제어 비밀(LLM API 키, E② 권한 토큰, 감사 키, 러너 서명 키, CA 개인키, 관리 API 토큰, 관리자 비밀번호)은 보고서에 넣지 않는다(절대규칙 2). 보고서가 읽는 저장 자료(대상 응답, 모델 출력, 판정·조치 기록)에는 이 값이 들어가는 길이 없다. 모델 입력은 보내기 전 검사([모델 입력 보내기 전 검사](./model-input-presend-check.md))가 지키고, 대상은 이 값을 모른다.

⑥-2a가 걷은 것은 보고서 경로의 형식 가림(`dlp.DiagnosticText`: 인증 헤더·쿠키·비밀번호·토큰·JWT·개인키 모양)과 엔진 내보내기의 전체 마스킹이다. 이것은 대상 응답과 시험 계정 값을 가리던 장치이고 제어 비밀을 골라 가리던 장치가 아니다. 다른 곳의 제어 비밀 가림은 그대로다: LLM 연결시험 출력([LLM 연결시험 출력 DLP](./llm-connection-output.md)), E③ 선언 칸 자격 모양 거부(`e3contract.CredentialField`), 429 진단 기록의 API 키 가림.

`md-zip`이 다시 싣는 요청·응답 원문은 엔진 모드 기록 프록시(`traffic`)가 남긴 것이다. 그 자료에 제어 비밀이 들어갈 자리를 코드로 확인했다(2026-11-30):

- 제품(첫 진단) 모드는 기록 프록시를 열지 않는다(`server.NewFirstDiagnosisManager`에 traffic 없음). 제품 보고서의 근거는 E② 저널의 구조화 관찰이고 `.http`가 없다.
- 전역 상위 프록시 자격(`user:pass`)은 net/http가 상위 프록시로 보낼 때 붙인다(CONNECT·전송 단계). 기록 프록시가 남기는 요청 머리(`f.Request.Header`)에는 없다. 기록 프록시 자신은 프록시 인증을 쓰지 않는다.
- 평가 엔진의 원격 E② 권한 토큰은 `e2RemoteClient`(`Proxy: nil`)로만 간다. 환경 프록시가 기록 프록시를 가리켜도 그 프록시를 타지 않는다.
- 관리 API 토큰·`jwt.key`는 대상 요청에 실리지 않는다(관리 API는 기록 프록시를 지나지 않는다). LLM 제공자 호출은 프로필 프록시가 없으면 환경 프록시를 따르지 않고 바로 간다.
- 한계: 도구가 스스로 `Proxy-Authorization` 같은 머리를 실어 보내면 기록 프록시(go-mitmproxy)는 그 머리를 그대로 대상에 넘기고 기록한다. 그 값은 도구(모델)가 가진 값이고, 모델 입력에는 제어 비밀을 넣지 않는다(제품은 보내기 전 검사가 막음). 운영자가 LLM 프로필 프록시를 기록 프록시 주소로 설정하면 제공자 요청이 기록될 수 있다(설정 실수, 막지 않음).
- 시험 `TestReportExportCarriesNoControlSecrets`(server, PG): 실제 기록 프록시를 띄우고 자격이 필요한 상위 프록시를 거쳐 대상에 보낸 요청을 finding에 묶은 뒤 `md-zip`(.http·.bin·manifest·md)·`json`·`md-single`로 내보낸다. 상위 프록시 비밀번호·자격 문자열, 원격 E② 권한 토큰(같은 시험에서 환경 프록시를 기록 프록시로 두고 호출), `jwt.key`가 0건이고 기록 프록시에 E② 호출 기록이 0건이며, 대조로 대상에 보낸 시험 계정 세션과 대상 응답은 원문 그대로인지 본다.

선택 후보 수용 대본(`scripts/eval/selected_candidate_product_acceptance.py`)은 종합 보고서 HTML·Word에 제품 관리자 비밀번호와 관리 API 토큰이 없는지 본다(`report_control_secret_exposure`). 시험 계정 자격·세션 값은 보여도 된다.

## 조치·복사용 프롬프트 경계

기술별 조치 artifact는 자유 증거 원문이 아니라 닫힌 기술/유형 메타데이터에서 생성한다. 조회·복사·종합 HTML은 같은 저장 bundle의 원본 fingerprint와 생성기 버전을 검증한다. stale bundle의 본문은 내보내거나 복사하지 않는다. 관리자 인증이 필요하며 외부 개발 AI에 대한 실행 권한을 부여하지 않는다. 세부 API·잔여 범위는 [저장된 기술별 조치 계약](../llm-adoption-and-improvement-plan.md#저장된-기술별-조치와-ai-수정-프롬프트)을 따른다.

### 독립 수정 작업 맥락

생성 API는 선택적 `context` 객체를 받는다. 필드는 `component`, `component_role`, `endpoint`, `prerequisites`, `observation`, `expected_behavior`, `prohibited_behavior`, `source`다. 서버는 사용자 입력의 source를 `user_provided`로 강제하고 생성기가 길이·지시문 방어 정규화한 값만 저장한다. 원본 실행의 digest와 사용자 맥락의 입력 digest는 별도로 결속되며 사용자 요약을 자동 검증 관찰로 승격하지 않는다.

목록의 `context`는 현재 원본에서 구조화 가능한 상태 요약이다. 저장된 작업 맥락은 `record.bundle.context`에 있다. 종합 HTML과 복사 프롬프트는 저장된 같은 맥락을 사용한다. 기존 Bash/E3 자료에 구조화된 영향 위치가 없으면 이를 추측하거나 원문 전체를 옮기지 않고 미확인으로 표시한다. 개발용 AI는 실제 저장소에서 해당 처리 경로와 컴포넌트 기술을 확인해 코드·설정을 수정하고 정상/취약 동작 회귀시험 및 남은 확인 사항을 보고해야 한다. 생성 자체는 코드 수정·배포 승인이나 해결 완료가 아니다.

## 검증 기준

- `report/export_test.go`·`report/diagnostic_test.go` 외 보고서 시험: 합성 canary가 Markdown·CSV·종합 HTML·Word에 그대로 남고 `[REDACTED]`가 없는지, 구조 오류는 막히는지, 원본이 바뀌지 않는지.
- `server/report_export_test.go`·`server/report_export_pg_test.go`·`server/finding_traffic_test.go`: 네 형식에 글·자산 이름이 남고, `md-zip`에 요청·응답 원문(`.http`·`.bin`)이 들어가며, 본문이 없거나 손상되면 묶지 않는지.
- 서버 보고서·조치 시험: `audience` 없음 = 내부 상세, `audience=shared` = 400.

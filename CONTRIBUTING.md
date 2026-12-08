# ABC2LAB 기여 안내

작업 순서와 역할 분담은 [개발 계획](docs/development-plan.md), 세부 구현 경계는 [문서 목차](docs/README.md)를 먼저 확인합니다.
변경은 ABC2LAB의 목표와 현재 지원 범위를 기준으로 검토합니다.

## 변경 범위

- 현재 핵심은 온프레미스 AI DAST의 읽기 전용 일반 HTTP 진단·전송 통제·후보·보고서 연결과 별도의 조회형 IDOR 근거 판정입니다. 구현과 실제 모델 수용 상태는 [첫 진단 기동 안내](docs/first-diagnosis-launch.md)를 확인합니다.
- 담당자가 다른 모듈과 만나는 부분은 입출력·신뢰 입력·실패 처리를 계약으로 맞추고 해당 담당자에게 리뷰를 요청합니다.
- 구현된 코어, 실제 연결, 시험한 범위, 후속 계획을 구분합니다.
- 실행·저장 허용을 모델의 설명만으로 결정하지 않습니다. 필수 근거가 없으면 판단불가나 차단 상태를 유지합니다.
- 대상 URL·계정·엔드포인트·모델 이름을 제품 코드에 고정하지 않습니다.

## 개발 환경

[로컬 개발 안내](docs/local-dev-ko.md)에 소스 실행·DB·모델 연결과 내장 UI 빌드 절차를 모았습니다.
Go 버전은 [go.mod](go.mod), 프런트엔드 명령은 [package.json](web/package.json)을 따릅니다.

## 검증

Go 코드를 바꿨다면 변경 패키지의 테스트와 `gofmt`, 다음 검사를 수행합니다.

```bash
go test ./...
go vet ./...
go build ./...
git diff --check
```

DB 관련 변경은 소유한 전용 시험 DB에서 검증합니다. `ARTEX_PG_DSN`과 `ARTEX_TASK_MODE_TEST_DSN` 등 시험별 입력은 해당 테스트·계약을 확인합니다.
명시한 DSN이 실패하면 실패로 처리하고, 필요한 DB 시험의 SKIP은 통과로 간주하지 않습니다. 실제 실행 건수·경합·rollback과 실패 경로를 기록합니다.

PR과 `dev` push는 [CI](.github/workflows/ci.yml)가 자동으로 검사합니다.
- Go: `go build`·`go vet`, darwin·windows 크로스빌드(`./...`·`./cmd/...`), PR이 바꾼 Go 파일의 `gofmt`와 `git diff --check`
- 1회용 PostgreSQL 16으로 loopback만 있는 망에서 패키지마다 `go test -race`를 돌립니다. DB는 시험 DSN 변수마다 따로 두고 패키지마다 새로 만듭니다. 시험 단위 PASS/FAIL/SKIP 수와 SKIP 목록을 요약에 남깁니다. **DB 사유로 건너뛴 시험(SKIP 메시지가 PostgreSQL·DSN·database를 말함)이 하나라도 있으면 실패**입니다(`scripts/ci/go-test.sh`). 브라우저·Docker·root·실제 대상 같은 선택 실행 시험의 SKIP은 해당하지 않습니다. 선택 실행 시험의 SKIP 메시지에는 PostgreSQL·DSN·database 같은 낱말을 쓰지 말고 `NOT_RUN: ... opt-in 필요`처럼 씁니다(판별은 SKIP 직전 메시지로 합니다).
- 평가 스크립트 unittest와 E② 배치 검사기(`deploy/e2-network-boundary`) unittest를 돌립니다. 배치 쪽은 합성 inspect·Compose 렌더링 시험만이고 SKIP은 실패로 봅니다. 실제 Docker를 띄우는 `*_docker.py`는 CI에서 돌지 않습니다.

로컬에서는 `scripts/ci/pg-up.sh <빈 디렉터리> > pg.env`로 같은 DB를 만들고, 시험은 `scripts/ci/pg-run.sh pg.env go test ...`(또는 `scripts/ci/pg-run.sh pg.env scripts/ci/go-test.sh ...`)로 돌립니다. `pg-run.sh`는 env 파일을 줄마다 그대로 `export`하고, 파일의 DSN이 모두 들어갔고 접속되는지 확인한 뒤에만 명령을 실행합니다. env 파일을 `source`·`.`로 읽지 마세요. DSN의 `&` 때문에 값이 잘려 PG 시험이 조용히 SKIP되고 통과처럼 보입니다. 웹 검사는 변경 범위에 따라 같은 CI의 Web job에서 수행하거나 명시적으로 생략합니다([Web CI 안내](docs/vercel-ci.md#actions-검증)). CI 성공은 실제 모델·대상 진단이나 UI 실연동 수용 완료가 아닙니다.

프런트엔드 변경은 영향받은 테스트와 변경 파일의 Biome 검사, 정적 빌드·타입 검사를 수행합니다.

```bash
cd web
npm test -- --run
npm run build:static
```

문서 변경은 상대 경로·이미지·헤딩 앵커와 들어오는 링크를 검사하고 명령을 현재 코드·설정에 대조합니다.
등록되지 않은 CI나 저장소에 없는 검사 스크립트를 검증 근거로 적지 않습니다. 문서만 바꾸었다면 제품 실행·스캔을 완료했다고 기록하지 않습니다.

## 프롬프트와 표시 문구

사용자용 설명은 이해하기 쉽게 작성하고 명령·도구 이름·JSON 키·템플릿 변수·실제 응답 원문을 보존합니다.
모델이 읽는 프롬프트·도구 설명 변경은 도구 선택, 승인·중단, 근거 판정에 영향을 줄 수 있으므로 동작 변경으로 검토합니다.
소스 기본값을 바꾸어도 DB에 이미 저장된 사용자 프롬프트가 자동으로 교체되지는 않습니다. 기존 편집 내용을 보존하는 적용·버전 관리 방법을 함께 설명합니다.

## 커밋과 PR

1. 최신 `dev`에서 `feature/<이름>` 계열의 독립 작업 브랜치(예: `feature/dongchan-docs`)를 만들고, 열린 PR의 변경 파일·계약·선행 조건을 확인합니다. `main` 직접 push는 금지하며 다른 사람의 작업 트리와 미커밋 변경은 보존합니다.
2. 한 PR에는 완결된 변경 한 단위를 담습니다. 계약이 정해지지 않은 다른 영역을 추정 구현하지 않습니다.
3. 커밋 제목은 `태그: 요약` 형태로 50자 이내로 작성합니다. `feat`, `fix`, `refactor`, `docs`, `test`, `style`, `chore`를 사용합니다.
4. PR의 base는 `dev`이며, 무엇을 바꿨는지·왜 필요한지·어떻게 확인했는지를 적습니다. 본인 외 리뷰어를 한 명 이상 요청합니다.
5. 검토가 끝나기 전에는 병합하지 않습니다. 병합은 merge commit 방식이며 `dev`에서 `main`으로의 통합은 저장소 관리자가 진행합니다.
6. 병합은 리뷰어가 합니다. 필요한 승인이 모두 현재 head에 있고, CI가 모두 통과하고, 열린 변경 요청이 없을 때 head를 고정해(`--match-head-commit`) merge commit으로 병합합니다. 어떤 승인 뒤 바뀐 것이 문서뿐이면 그 승인을 인정하고, 병합 코멘트에 "○○ 승인(커밋) 뒤 바뀐 것은 문서만"이라고 적습니다. 코드가 한 줄이라도 바뀌었으면 그 리뷰어의 재승인을 받습니다.
7. 아래 실행 경로의 파일을 바꾼 PR도 CI가 모두 통과하고 필요한 승인이 현재 head에 있으면(6번) 병합합니다. 실제 제품을 끝까지 한 번 돌리는 확인(무료 합성 회차)은 PR마다 하지 않고 `dev`에서 합니다.
   - 두 테스터(최민준·이동찬) 누구나 자기 PC에서 `dev` 합성을 돌리고, 결과를 그 `dev` 커밋 코멘트로 남깁니다. 대본과 준비는 `scripts/eval/runner-chain/README.md` 3절(`synth/dev_synth.sh`)을 따릅니다.
   - 비교·발표 숫자에 쓰는 실제 회차는 최민준 PC에서만 돌립니다(같은 기계에서 잰 숫자끼리만 비교합니다). 다른 PC의 실제 회차는 흐름 확인용이고 숫자에 넣지 않습니다.
   - 실행 경로 PR 병합이 몇 개 쌓이면, 그리고 실제 회차 전에는 반드시 최신 `dev`에서 무료 합성 회차를 돌립니다. 결과는 그 `dev` 커밋 기준으로 기록합니다(어느 커밋에서 통과·실패했는지).
   - 기록 자리는 합성한 `dev` 커밋의 커밋 코멘트입니다. 첫 줄은 `dev 합성 통과` 또는 `dev 합성 실패`이고, 실패면 그 아래에 원인 PR(찾은 경우)을 적습니다. 실행 경로 PR을 병합하기 전에 합성 코멘트가 있는 가장 최근 `dev` 커밋을 봅니다. 그 코멘트가 실패면 병합하지 않습니다.
   - `dev` 합성이 실패하면 원인 PR을 찾아 고치는 것이 최우선입니다. 고칠 때까지 실행 경로 PR 병합을 멈춥니다.
   - 유료 실제 회차는 합성을 통과한 `dev` 커밋에서만 돌립니다.
   - 이 확인은 단위 시험은 통과했는데 실제 회차에서 깨진 일이 반복돼 생겼습니다. 처음에는 PR마다 `합성 통과` 라벨을 요구했고, 2026-12-01부터 확인 시점을 PR에서 `dev`로 옮겼습니다. 확인을 없앤 것이 아니라 병합 뒤 `dev`에서 묶어서 합니다.
   - 실행 경로:
     - E②(실제 전송 통제): `e2proxy/`, `e2runner/`, `e2host/`, `e2sandbox/`, `e2config/`, `e2checkpoint/`, `transmit/`, `agent/e2_*`, `server/e2_*`, `cmd/e2-*/`, `deploy/e2-network-boundary/`
     - E③(증거 판정): `e3contract/`, `e3binding/`, `e3record/`, `oracle/`, `server/e3_*`, `cmd/first-controlled-diagnosis/product_e3*`
     - 준비 서비스: `diagnosisprep/`, `diagnosis/`, `server/first_diagnosis_*`, `server/diagnosis_*`, `cmd/first-controlled-diagnosis/url_preparation*`, `cmd/first-controlled-diagnosis/product_runtime*`, `cmd/first-controlled-diagnosis/product_targets*`, `cmd/first-controlled-diagnosis/product_policy*`, `cmd/first-controlled-diagnosis/product_preflight*`, `cmd/first-controlled-diagnosis/product_exploration*`
     - 인증: `server/auth.go`, `server/*auth*`, `cmd/first-controlled-diagnosis/product_accounts*`
     - 진단 흐름: `diagnosisflow/`
     - 엔진: `server/engine*.go`
     - 탐색 경계: `exploreboundary/`, `exploresandbox/`, `exploration/`
     - 설치: `cmd/first-controlled-diagnosis/product_install*`, `deploy/product/`, `deploy/engine-isolated/`, `install.sh`, `update.sh`, `reset-password.sh`, `docker-compose.yml`, `Dockerfile*`
     - DB 스키마: `db/*.sql`
8. 보고서 내보내기 경로(`report/`, `server/diagnostic_*`, `server/report_*`, `cmd/first-controlled-diagnosis/report.go`)는 합성 회차 대신 큰 회차 고정 시험으로 확인합니다. 지금 합성 회차는 보고서를 내보내지 않기 때문입니다. 고정 시험은 `report` 패키지 `TestWorkflowReportEndpointLimits`(엔드포인트 58·256개로 내부용·공유용 HTML·Word 생성, 257개 거부)와 `server` 패키지 `TestDiagnosticWorkflowReportManyStoredEndpoints`(엔드포인트 58개가 저장된 흐름 기록으로 보고서 조회 API의 내부용·공유용 HTML·Word와 검토 목록 `review-json`이 모두 200이고 행 수가 맞음)입니다. 이 경로를 바꾼 PR은 이 시험이 CI에서 통과해야 하고, 보고서 상한·형식을 바꾸면 고정 시험도 같은 PR에서 함께 고칩니다.

루트 설정·CI·Compose·라이선스 변경은 저장소 관리자와 조율합니다.
자동 도구 서명이나 개인 작업 세션 링크를 커밋·PR 본문에 넣지 않습니다.

## 자료와 보안

[사용 범위](README.md#사용-범위)와 [행동 강령](CODE_OF_CONDUCT.md)을 따릅니다. 보안 결함은 [보안 신고 절차](SECURITY.md)로 전달합니다.
비밀번호·쿠키·토큰·키·대상 원문·실행 로그·DB 덤프·빌드 산출물과 개인 작업 지침·세션 기록은 커밋하지 않습니다.

## 기존 탐지 자료

[탐지 규칙](detections/README.ko.md)은 참고 자료로 유지합니다. 이 영역을 수정할 때는 소스 지표·규칙·ATT&CK 레이어·내보내기·재현 시험을 함께 맞춥니다.
규칙별 검증과 한계는 [탐지 시험 안내](detections/tests/README.ko.md)를 따릅니다. 기존 규칙 시험의 성공을 현재 제품 전체의 통제·탐지 성능으로 해석하지 않습니다.

<details>
<summary>기반 프로젝트에서 이어받은 라이선스·이용 고지 원문</summary>

## 라이선스

이 프로젝트는 **GNU Affero General Public License v3.0(AGPL-3.0)** 으로 배포됩니다.
기여물을 제출하면, 그 기여물도 **AGPL-3.0 으로 공개된다는 데 동의**하는 것으로 봅니다.
특히 이 프로젝트를 수정해 네트워크를 통해(예: 온라인 서비스로) 사용자에게 제공한다면,
그 사용자에게 대응하는 완전한 소스 코드를 공개해야 합니다. 전체 조항은 [LICENSE](LICENSE)
파일에 있습니다.

</details>

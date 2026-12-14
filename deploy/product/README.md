# Workbench URL 진단 제품

루트 `docker compose`는 이 제품 구성을 포함한다. 공식 비교 평가는 기존 루트 `Dockerfile`·`docker-compose.bench.yml`과 [평가 절차](../../docs/evaluation/official-run.md)를 사용한다. 제품 이미지·합성 수용을 공식 baseline·실모델 평가로 계산하지 않는다.

## 최초 설치

Linux Docker Engine 26 이상과 Compose 2.35 이상이 필요하다. UID 1000의 user/PID/mount/net/IPC/UTS namespace 생성이 허용되어야 한다. 준비 서비스의 고정 probe가 실패하면 운영자가 호스트 정책을 확인한다. 호스트 정책을 자동 변경하지 않는다. 일반 제품 서비스는 privileged, SYS_ADMIN, Docker 소켓, host network를 사용하지 않는다. 별도의 수동 E② 장애 복구 컨테이너만 운영자 실행 시 Docker 소켓을 일시적으로 사용한다.

저장소 밖의 0700 디렉터리에 `install.json`과 임의 PostgreSQL 비밀번호 파일을 0600으로 준비한다. API 키는 설치 JSON에 넣지 않는다. 다음 주소·모델·비밀번호는 실제 승인된 값으로 바꾼다.

```json
{
  "format": "abc2lab.product-install/v2",
  "database_host": "172.31.252.10",
  "database_name": "abc2lab",
  "admin_password": "REPLACE-WITH-A-PRIVATE-ADMIN-PASSWORD",
  "target_policy": {
    "format": "abc2lab.product-target-policy/v1",
    "allowed_ports": [443],
    "max_requests": 400,
    "max_targets": 32,
    "workflow": {
      "format": "abc2lab.workbench-flow/v1",
      "max_pages": 256,
      "max_endpoints": 256,
      "max_response_bytes": 2097152,
      "allow_reversible_writes": false
    }
  },
  "valid_for_hours": 720,
  "max_runs": 100,
  "local_model": {
    "model": "operator-approved-model",
    "base_url": "http://192.0.2.30:8080/v1",
    "addresses": ["192.0.2.30"],
    "context_window_k": 128,
    "max_tokens": 2048
  }
}
```

`target_policy.workflow`(탐색 흐름)는 필수다. 제품 흐름은 탐색 → 진단 → 재현·검증으로 고정이고(사용자 결정 2026-12-07: 실배포와 로컬 시험의 흐름이 같아야 한다) 탐색 흐름이 없는 새 설치 입력은 거부한다. 값은 [탐색·선택 워크플로 설치](#탐색선택-워크플로-설치)의 기본값을 그대로 쓰고, 쓰기 검사를 하려면 `allow_reversible_writes`만 `true`로 바꾼다. `192.0.2.*`는 문서용 모델 주소다. 실제 승인된 고정 모델 endpoint를 지정한다. OpenRouter만 사용할 때는 `local_model` 대신 아래의 보호된 `openrouter_manifest`를 제공한다. 로컬 추론 서버를 Docker로 붙이는 배치와 서버 조건은 [로컬 추론 서버 연결](#로컬-추론-서버-연결)을 따른다.

실행 상한은 선택 블록 `runtime_limits`로 바꿀 수 있다([결정안](../../docs/install-limits-decision.md), C32). 없으면 설치 기본값이다(결정안 §8 표: 회차 대상 요청 400, E② Bash 호출 1000, 동시 송신 16, 요청 60초, 호출 600초, Worker 턴 1000·시간 1200초, Planner 라운드 100, 실행 1800초). `workflow` 칸 하나에 주고, 안의 칸은 모두 선택이다(탐색 흐름 없는 설치에만 쓰이던 `product` 칸은 새 설치에서 거부한다): `request_timeout_ms`(E② 요청 시간, 프록시 요청 시간은 그대로), `call_timeout_ms`, `max_calls`(E② 호출과 Worker 도구 호출 상한), `max_attempts`, `worker_turns`, `worker_timeout_ms`, `planner_rounds`, `intent_runs`, `run_seconds`(회차 하나의 실행 시간, 기본 1800초), `model_concurrency`(동시 모델 호출 수. 기본은 OpenRouter launch 4(승인 `max_concurrent`가 더 작으면 그 값), 로컬 모델 launch 1. 값을 주면 OpenRouter만 설치했을 때 그 승인 `max_concurrent` 이하, 로컬 모델이 설치에 있으면 1만), `planner_turns_per_plan`·`planner_seconds_per_plan`(진단 Planner 한 번의 턴 수·시간(초), 기본 16턴·170초. 준비 계획과 실행 계획 모두. 이 상한에 닿은 뒤 원본처럼 마무리 단계가 에이전트 설정의 마무리 턴 수(기본 10턴)까지 더 돌고, 마무리 단계는 시간 상한을 보지 않는다. 실행 시간 상한과 모델 예산은 마무리 단계도 자른다), `status_read_retries`(실행 상태 조회가 연속으로 실패해도 다시 묻는 횟수, 기본 0 = 첫 실패에서 멈춤. 다 쓰면 결과 불명, 상한 200), `max_response_body_bytes`(진단 응답을 도구에 줄 본문 상한, 기본·상한은 대상 정책 탐색 흐름의 `max_response_bytes`. 넘는 응답은 앞부분만 준다), `max_response_scan_bytes`(보호 값 반사를 검사할 만큼 읽는 상한, 기본 응답 상한 + 가장 긴 보호 값 길이, 상한 65 MiB. 주면 응답 상한 이상이어야 하고, 보호 값이 있으면 응답 상한 + 가장 긴 보호 값 길이 − 1 이상이어야 한다). 상한은 코드가 정한 검사 상한(요청 시간 60초, Worker 턴·도구 호출 1000, Worker 시간 1시간, Planner 라운드 1000(2026-12-14 100에서 올림, 기본값은 100 그대로), intent 실행 10, 실행 시간 3600초(2026-11-14 600초에서 올림), Plan당 턴 1000·시간 3600초 등)이고, 범위 밖·0 이하(밀리초 값이 시간으로 바꿀 때 넘치는 값 포함)는 설치 전에 거부한다. 값은 E② 정책 파일(정책 지문)이나 설치 기록의 회차 예산(`run_seconds`, 회차 승인 범위에도 남음), launch 설정(`model_concurrency`·Plan당 상한·`status_read_retries`, 설치 기록 해시)에 묶인다. 예: `"runtime_limits": {"workflow": {"worker_turns": 16, "planner_rounds": 12}}`. 값은 설치할 때 정책 파일·설치 기록에 들어가므로 바꾸려면 새로 설치한다. 설치 갱신(`./update.sh`)은 기존 설치를 그대로 재사용해(`product_already_installed`) 바뀐 `runtime_limits`나 새 기본값을 반영하지 않는다.

웹 검색은 선택 블록 `web_search`로 켠다([루프 복원 결정안 §2-1](../../docs/loop-restore-decision.md)). 외부 API(OpenRouter)만 쓰는 설치만 받고, 로컬 모델(`local_model`)이 있는 설치는 거부한다(완전 로컬 모드는 외부 송신 전면 차단). `backend`는 `ddgs`(DuckDuckGo, 키 없음)·`brave-free`·`tavily`이고, 뒤 둘은 `api_key_file`(설치 보호 입력, `/tmp/product-private/` 아래 0600 파일)이 있어야 한다. 키는 설치 디렉터리의 보호 파일로만 옮기고 launch 설정에는 파일 경로와 SHA-256만 적는다. 켜면 진단 Planner·Worker가 원본 `web_search` 도구를 받는다. 검색은 대상이 아니라 검색 서비스로 나가며 E② 기록·대상 요청 예산에 들어가지 않는다. 진단 Worker는 검색어에 그 실행의 보호 값(시험 계정 세션·비밀번호 등)이 있으면 보내지 않는다. 외부 LLM 사전 공지 양식 2절에 검색 서비스가 들어 있다. 예: `"web_search": {"backend": "ddgs"}`.

모델 프롬프트·응답 기록(`llm_records`)은 선택 블록 `llm_records`로 켠다(DLP 폐기 ⑥-2c, [기록 규칙](../../docs/contracts/dlp-projection.md#llmrec-저장-경계)). 칸은 `enabled` 하나이고, 없거나 `false`면 꺼짐이며 모델 호출 경로는 이 기능 전과 같다(공식 측정·파일럿은 끈다). 켜면 제공자가 응답한 호출마다 프롬프트 앞 32 KiB·뒤 224 KiB와 응답(모델 추론 포함) 앞 192 KiB·뒤 64 KiB를 남기고, 회차당 1 GiB를 넘으면 가능한 만큼 크기·해시 표지를 남기거나 글 칸을 비운다. 확인 회차 설치에서만 켠다. 예: `"llm_records": {"enabled": true}`. 값은 launch 설정(설치 기록 해시)에 묶여 바꾸려면 새로 설치한다. 기록은 내부 담당자용 DB 표이고 제품 화면·API로 내주지 않는다. 회차별 호출 흐름 분석은 [`cmd/llm-trace`](../../docs/llm-trace.md)로 한다.

**설치에는 진단 대상 origin·IP·경로가 없다.** `target_policy`는 엔진이 사용할 보안 환경의 상한이며 대상 승인이 아니다. 기본은 공개 IP·HTTPS 443만 허용한다. 운영자는 별도 검토한 온프레미스 환경에서만 좁은 `private_cidrs`(IPv4 /24 이상·IPv6 /64 이상)와 포트를 설치할 수 있다. UI는 이 보안 환경을 넓힐 수 없다. loopback·link-local·메타데이터·예약 주소는 예외 CIDR로도 허용하지 않는다. 새 진단 URL 등록에는 재설치나 이 JSON 수정이 필요 없다.

```bash
export PRODUCT_SOURCE_SHA="$(git rev-parse HEAD)"
export PRODUCT_INSTALL_FILE=/srv/abc2lab-install/install.json
export PRODUCT_POSTGRES_PASSWORD_FILE=/srv/abc2lab-install/postgres-password
docker compose build
docker compose up -d --wait
```

Workbench는 `http://127.0.0.1:8787/`, 사용자명은 `ABC2LAB`, 비밀번호는 설치 입력의 값이다. 원격 접근은 운영자의 HTTPS 역방향 프록시로 제공한다. 기본 loopback 바인딩을 평문 LAN에 공개하지 않는다.

로그인 이름은 `ABC2LAB`이다. 기존 설치의 비밀번호와 저장된 진단을 그대로 사용하도록 JWT subject·승인 정책의 내부 관리자 식별자 `ARTEX`는 유지한다. 이전 로그인 이름 `ARTEX`는 받지 않는다.

`./install.sh`는 같은 환경변수로 구성 검사·제품 소스 build·`up -d --wait`를 실행한다. `./update.sh`는 검토한 소스에서 같은 절차로 기존 설치를 검증·재사용한다. 이때 설치 서비스가 새 이미지의 DB 스키마 변경(검사 바꾸기·칸·표 추가)과 새 표의 역할 권한을 기존 DB에 적용한다. 기존 진단 행·역할·자격은 유지하고, 설치 입력은 다시 읽지 않는다. 적용에 실패하면 설치 서비스가 `product_update_failed: <고정 사유 코드>`를 남기고 비0으로 끝난다. 새 런타임 컨테이너는 설치 서비스가 성공한 뒤에만 시작하므로 새 이미지가 옛 스키마 위에서 돌지 않는다(#1237). 이미 실행 중인 옛 런타임 컨테이너는 갱신 중에도 DB를 사용할 수 있다. 스키마 적용의 DDL 잠금·옛 코드 호환을 고려해 작업이 없는 유지보수 시간에 갱신한다. 스키마는 멱등이라 원인을 고친 뒤 다시 `./update.sh`를 돌리면 된다. 기존 표의 검사를 바꾸는 스키마 변경은 이름 붙인 `DROP CONSTRAINT IF EXISTS`·`ADD CONSTRAINT`로 적어야 기존 설치에 들어간다. 비밀번호 복구는 같은 환경변수로 `./reset-password.sh`를 실행해 숨김 입력한다.

기존 설치의 DB 역할도 재사용한다. 그래프 조회의 신규 권한이 필요한 설치는 승인된 관리자가 [기존 설치의 조회 권한 점검](../../docs/contracts/product-report-graph-read.md#기존-설치의-조회-권한-점검)으로 조회 역할과 열 권한을 확인한다. 데이터·예산과 기존 설치 형식은 이 업데이트에서 그대로 유지된다.

설치자는 빈 전용 DB, 최소 권한 역할, 로그인 해시·JWT 키, E② CA·감사 키·helper pin, 대상 보안 상한·모델 정책, 위임·private IPC를 생성한다. 설치와 헬스체크는 모델 completion·대상 HTTP를 호출하지 않는다. 재기동은 기존 installation을 검증하고 재사용한다. API는 `product-state`의 `api` 하위 경로와 private IPC만 읽기 전용으로 마운트한다. 투영에는 API launch·설치 메타데이터·모델 launch·JWT·API 및 model-writer DSN만 있으며 CA 개인키·HMAC 감사 키·runtime DSN·실행 저널은 없다. 기존 설치도 installer 재실행 시 원본을 검증해 투영을 생성하며, 불일치한 기존 투영은 덮어쓰지 않는다. [Compose의 volume.subpath](https://docs.docker.com/reference/compose-file/services/#volumes)를 사용한다. 부분 실패의 `.installing`은 자동 삭제하지 않는다. 사용하지 않은 전용 설치인지 운영자가 확인한 뒤 새 볼륨으로 다시 설치한다.

설치 수명 `valid_for_hours`는 1…8760시간, 위임 실행 `max_runs`는 1…100000회까지 설정할 수 있다. 생략하면 기본값 720시간(30일)·100회다(2026-11-23 사용자 결정). 외부 모델(OpenRouter) 설치도 v4 승인이면 같은 `max_runs`까지 점검을 돌린다(v1~v3 승인은 1회). 발표·시연처럼 정해진 날 쓰는 설치는 그날 끝까지 남도록, 실행 횟수는 리허설까지 포함해 잡는다(결과 불명 회차도 횟수에 든다). 설치 기한이 지나면 대상 승인이 남아 있어도 새 실행을 시작할 수 없고(회차 정책 기한은 설치·대상 승인 기한을 넘지 않음), 값은 설치 때 정해진다. 대상 승인 유효 시간은 Workbench 대상 등록 칸에서 4시간(기본)~30일 중 고른다.
`target_policy.max_targets`는 2…1024이며 기본값 32를 유지한다. 승인·소유 확인 기한이 남은 대상만
자리를 차지하고 철회·만료 이력은 보존한다. 코드 상한 확대가 기존 설정값·실행 예산을 자동 확대하지 않는다.
`target_policy.max_requests`(대상 하나·회차 하나의 E② 요청 상한)는 1…4000이며 생략하면 400이다. 회차의 실제 상한은 이 설치 값이다: 화면은 이 값으로 대상을 등록하고, 대상 등록·E② 송신 시도·회차 예산이 모두 이 값을 넘지 않는다. 코드 최대치는 2026-12-12에 1000에서 4000으로 올렸다(실행 하나의 근거 상한 = 요청 수 + E③ 확정 몫 72가 감사 Host 최대치 4096 안). 이미 설치된 제품은 `./update.sh`가 입력을 다시 읽지 않으므로 값이 그대로다. 요청 상한을 올리면 모델 호출 상한(로컬 모델 기본 200회, OpenRouter 승인의 `max_requests`)과 회차 시간에 먼저 닿을 수 있으니 같이 본다.

## 로컬 추론 서버 연결

제품은 로컬 모델을 OpenAI 호환 Chat Completions(비스트리밍)로 부른다. 서버 종류(Ollama·vLLM 등)와 모델은 설치 입력 `local_model`로 정하고 코드에 고정하지 않는다. 연결은 설치 때 고정한 주소로만 나가며, 실패해도 외부 모델이나 다른 프로필로 넘어가지 않는다(그 회차의 모델 호출이 실패하거나 모델 예산이 막혀 끝난다). 아래 서버 예시는 실모델로 아직 검증하지 않았다.

**서버가 맞춰야 할 조건.** 하나라도 어긋나면 회차가 막히거나 잘못 동작한다. 아래 점검 도구는 실제 요청으로 일부 조건을 확인한다. 서버 컨텍스트 설정과 모델 능력은 운영자가 따로 확인해야 한다.

| 조건 | 이유 |
|---|---|
| `POST {base_url}/chat/completions` 비스트리밍 응답에 `usage.prompt_tokens`(0보다 큼)·`completion_tokens` | 제품은 호출마다 사용량을 정산한다. 사용량을 모르는 성공 응답 뒤에는 그 회차의 모델 호출을 막는다 |
| 도구 호출(`tools` → `tool_calls`)과 도구 결과 메시지 처리 | Planner·Worker가 도구 호출로 일한다. vLLM은 `--enable-auto-tool-choice`·`--tool-call-parser`가 필요하다 |
| `max_tokens` 준수 | 출력이 `max_tokens`를 넘으면 회계를 믿을 수 없어 막는다 |
| 서버 컨텍스트(토큰) ≥ `context_window_k`×1024 + `max_tokens` | 제품의 한 요청 상한은 요청 JSON 바이트 + 4096이 `context_window_k`×1024 바이트 이하인 크기다. 입력 토큰 수는 그 바이트 수보다 적고, 서버 컨텍스트는 입력과 출력을 합해 세므로 이 값이면 잘리지 않는다. Ollama는 넘는 프롬프트를 오류 없이 자르므로 `OLLAMA_CONTEXT_LENGTH`를 꼭 맞춘다 |
| 사고(think) 출력은 `reasoning_content`/`reasoning` 필드로 분리 | 본문에 `<think>`가 섞이면 후보 분석 JSON·화면 칸이 깨진다. vLLM은 모델에 맞는 `--reasoning-parser`를 켠다 |
| 인증 없음 | 제품은 `Authorization: Bearer local-managed`(자리표시)를 보낸다. 서버 API 키(예: vLLM `--api-key`)는 지금 지원하지 않는다 |
| `http`, 또는 제품 이미지의 시스템 CA로 검증되는 `https` | 사설 CA 인증서는 지금 지원하지 않는다 |
| 리다이렉트·프록시 없음 | 제품 경로는 모델 요청의 리다이렉트를 따라가지 않고 프록시를 쓰지 않는다 |
| 사설·루프백 고정 주소 | `addresses`는 10/8·172.16/12·192.168/16·127/8·::1·fc00::/7 안의 IP만 받는다. `base_url`이 DNS 이름이면 요청마다 다시 해석해 결과 전부가 `addresses` 안일 때만 접속한다(주소가 바뀌면 보내기 전에 막는다) |

`base_url`은 `http://주소:포트/v1`처럼 끝에 `/`나 `/chat/completions`를 붙이지 않는다. 붙이면 설치는 통과하지만 실행 때 프로필 결속이 어긋나 모든 모델 호출이 막힌다. `context_window_k`는 토큰 수가 아니라 제품이 한 요청에 쓰는 **바이트** 상한(×1024)으로도 쓰인다. 대화가 길어진 진단 Worker 요청은 100KB 안팎까지 커진 기록이 있으므로(2026-11-14 회차, [결정안 C28](../../docs/run-outcome-model-decision.md)) 너무 작게 잡으면 긴 Worker 호출이 예약 단계에서 거부된다. 서버 컨텍스트를 이 기준보다 작게 잡으면 그 요청이 잘리거나(Ollama) 거부될(vLLM) 수 있다. 점검 도구의 `max_request_input_tokens`는 영어 단어 채움 기준이라 실제 요청의 토큰 수보다 작게 나올 수 있으니 서버 컨텍스트를 줄이는 근거로 쓰지 않는다. 모델 전용망 대역(아래 172.31.246.0/24)은 `target_policy.private_cidrs`에 넣지 않는다.

**배치.** 모델 서버는 고정 주소로 둔다. 서버 이미지·가중치는 인터넷이 되는 곳에서 미리 받아 옮긴다(아래 예시의 모델 컨테이너는 internal 망에만 있어 실행 중 내려받지 못한다).

- **A. 같은 Compose 프로젝트**: 제품에 전용망 overlay [`compose.local-model.yaml`](compose.local-model.yaml)과 서버 예시([`compose.local-model-ollama.example.yaml`](compose.local-model-ollama.example.yaml) 또는 [`compose.local-model-vllm.example.yaml`](compose.local-model-vllm.example.yaml))를 더한다. 전용망 `172.31.246.0/24`(internal)에는 preparation(`.12`)과 모델 서버(`.20`)만 붙는다. 모델 서버는 DB·E② Host가 있는 control 망과 인터넷에 닿지 않고, 포트를 호스트에 공개하지 않는다. 설치 입력은 `"base_url": "http://172.31.246.20:<포트>/v1"`, `"addresses": ["172.31.246.20"]`이다.
  ```sh
  ./scripts/product-compose.sh -f deploy/product/compose.local-model.yaml -f deploy/product/compose.local-model-ollama.example.yaml up -d
  ```
- **B. 별도 Compose 프로젝트**: 제품은 A의 전용망 overlay만 더해 올리고, 모델 서버는 [`compose.local-model-external.yaml`](compose.local-model-external.yaml)과 서버 예시로 다른 프로젝트에서 올려 그 망(`abc2lab-product_local_model`)에 외부 망으로 붙는다. 제품을 먼저 올린다. 설치 입력은 A와 같다.
  ```sh
  ./scripts/product-compose.sh -f deploy/product/compose.local-model.yaml up -d
  docker compose -p abc2lab-local-model -f deploy/product/compose.local-model-external.yaml -f deploy/product/compose.local-model-ollama.example.yaml up -d
  ```
- **C. 내부망의 별도 GPU 서버**: overlay 없이 그 서버의 사설 IP·포트를 설치 입력에 넣는다. preparation은 frontend 망을 거쳐 호스트 경로로 나간다. 서버는 고정 IP로 운영하고, DNS 이름을 쓰면 그 이름이 고정 IP로만 풀리게 한다.

**점검.** 제품 이미지의 `/app/local-model-check`가 설치 입력과 같은 manifest·연결 정책·provider로 모델 서버에만 요청해 위 조건을 확인한다(진단 대상에는 요청하지 않는다). preparation과 같은 망·DNS에서 돌려야 실제 경로를 본다. 설치 전(preparation이 아직 없을 때)은 `run`, 설치 뒤에는 `exec`을 쓴다.

```sh
./scripts/product-compose.sh -f deploy/product/compose.local-model.yaml run --rm --no-deps --entrypoint /app/local-model-check preparation \
  --base-url http://172.31.246.20:11434/v1 --model <모델 이름> --addresses 172.31.246.20 --context-window-k 128 --max-tokens 2048
./scripts/product-compose.sh -f deploy/product/compose.local-model.yaml exec preparation /app/local-model-check <같은 인자>
```

결과 `state`는 `compatible`(시험한 조건 충족), `model_limited`(모델이 도구 호출·JSON 지시를 따르지 못함 — 모델 능력), `incompatible`(시험한 서버 설정·응답이 제품과 맞지 않음, 종료 코드 1)이다. 항목별 `code`·`message`가 고칠 곳을 알려 준다. 모델 출력·오류 원문은 싣지 않는다. 통과가 진단 품질을 뜻하지는 않는다. 큰 요청 점검(`context`)은 영어 단어로 채운 한 요청과 설정한 `max_tokens`를 보내 잘림을 추정한다. 서버의 실제 최대 컨텍스트나 다른 언어·도구 대화를 증명하지 않으므로 서버 설정을 위 표의 값과 별도로 대조한다. CPU 서빙이면 오래 걸리므로 `--call-timeout`을 늘리거나 `--skip-context`로 뺄 수 있다.

**모델 바꾸기.** 모델 이름·endpoint·주소·컨텍스트는 설치 때 정책 파일과 설치 기록에 묶인다. 바꾸려면 새 볼륨으로 다시 설치한다(`./update.sh`는 기존 설치를 재사용해 반영하지 않는다). 이전 설치의 진단 이력은 이전 볼륨에 남는다. 실행 중인 서비스는 시작 때 읽은 정책을 프로세스 수명 동안 쓰므로 진행 중 회차의 모델이 바뀌지 않는다. 같은 이름으로 서버의 가중치만 바꾸는 것은 제품이 알아차리지 못하므로 운영 기록으로 관리한다.

**완전 로컬 운영의 망 차단.** 로컬 모델만 있는 설치는 엔진이 외부 LLM·웹 검색으로 보내지 않는다. 다만 preparation이 붙은 frontend 망은 호스트 포트 공개 때문에 internal이 아니어서 호스트 경로가 있다. 인터넷이 닿는 호스트에서 망 수준으로도 막으려면 호스트의 `DOCKER-USER` 체인에서 frontend 망(172.31.250.0/24)의 새 연결을 승인 대상·모델 서버(배치 C)로만 허용한다. 배치 A·B의 모델 전용망은 internal이라 이 규칙이 필요 없다. IPv6를 켠 호스트는 `ip6tables`도 같이 둔다. 규칙은 호스트 정책이므로 제품이 자동으로 바꾸지 않는다.

```sh
iptables -I DOCKER-USER 1 -s 172.31.250.0/24 -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
iptables -I DOCKER-USER 2 -s 172.31.250.0/24 -d <승인 대상 CIDR> -j RETURN
iptables -I DOCKER-USER 3 -s 172.31.250.0/24 -d <모델 서버 IP>/32 -p tcp --dport <포트> -j RETURN
iptables -I DOCKER-USER 4 -s 172.31.250.0/24 -j DROP
```

설치(`./install.sh`)는 지금 소스에서 이미지를 빌드하므로 베이스 이미지·Go·npm 의존성을 받을 인터넷이 필요하다. 인터넷이 없는 곳에 미리 만든 이미지를 옮겨 설치하는 절차는 아직 없다.

## 사용 흐름과 외부 LLM

**새 점검 → URL 입력 → 외부 LLM 사용하기 → 승인 모델 선택·API 키 등록/재사용 → (설치에 외부 전송 동의가 없으면 한 번 동의) → 대상 권한·범위 등록 및 소유 확인 → 서버 승인 범위·비용 확인 → 시작 확인 → 진단 시작.** 로컬 승인 프로필이 하나면 기본 선택한다. 키 저장과 범위 확인만으로 진단을 실행하지 않는다.

OpenRouter는 운영자가 `openrouter_manifest`에 [기존 보호 승인 JSON 형식](../../docs/openrouter-first-diagnosis.md)을 추가한다. `local_model`은 생략할 수 있다. 허용 모델은 `qwen/qwen4-35b-a3b`(새 설치 기본, 2026-12-07부터)·`deepseek/deepseek-v4.1-flash-1017`·`qwen/qwen3.6-35b-a3b`이고 manifest `model`로 하나를 고른다(목록 밖 모델은 설치가 거부). endpoint는 `https://openrouter.ai/api/v1`로 고정된다. installer가 profile ID를 생성된 DB ID에 바인딩한다. provider slug/응답 이름, privacy/ZDR, 계정 spend cap, 요청·토큰·실제 USD 상한, 가격 상한, 만료·승인 ID를 운영자가 확인한다. 키 입력으로 이 설정을 바꿀 수 없다. 새 승인은 manifest `version: 3`과 `sampling`(제품 기본값은 평가 프로토콜 §6 값: temperature 1.0·top_p 0.95·top_k 20·min_p 0·presence_penalty 1.5·repetition_penalty 1.0·seed 42)을 넣는다. 매 요청에 이 값이 들어가고 엔진이 보낸 temperature는 덮어쓴다(`docs/openrouter-first-diagnosis.md`). v1·v2 승인은 이전처럼 샘플링을 넣지 않는다.

키는 인증된 `POST /api/product/model-credentials`에서 설치된 프로필의 `api_key` 열만 갱신한다. 별도 writer 역할에는 키 읽기·모델·endpoint·예산 변경 권한이 없다. 비제어 password 입력은 전송 즉시 비우며 React 상태·URL·진단 초안·local/session storage·보고서에 키를 넣지 않는다. 시작 시 비용·범위 확인은 별도로 필요하다(외부 전송 동의는 아래 설치 단위 동의). 키 변경·응답 유실·사용량 불명은 기존 fail-closed 계약을 따른다. 다음 진단은 인증된 GET에서 `configured`와 승인 모델 ID만 읽어 키를 재사용한다. API 키 값은 브라우저로 반환하지 않는다. 연결 실패 시 합성 모델이나 일반 ARTEX 엔진으로 자동 전환하지 않는다.

**외부 전송 동의(설치 때 한 번, 2026-11-26 사용자 결정).** 외부 모델(OpenRouter) 점검은 대상 응답·도구 출력, 등록한 시험 계정의 아이디·비밀번호, 대상이 발급한 세션을 가리지 않고 제공자에게 보낸다. 그래서 회차마다 묻지 않고 설치 조직이 아래 문장에 한 번 동의한다. 동의가 없는 설치의 외부 모델 점검은 검토 사유 `external_transfer_consent_required`로 시작하지 않는다(로컬 모델 점검은 상관없다).

- 새 설치: 설치 입력에 `"external_transfer_consent": {"statement": "<문장>"}`을 넣는다. 문장은 `cmd/first-controlled-diagnosis/product_external_consent.go`의 `productExternalTransferStatement`와 글자 그대로 같아야 하고, `openrouter_manifest`가 있는 설치만 받는다(다르면 설치 입력 오류).
- 이미 설치된 곳(`update.sh`는 설치 입력을 다시 읽지 않는다): 관리자가 새 점검 화면에서 외부 모델을 고르면 문장이 보이고, 체크 뒤 [동의 남기기]로 한 번 남긴다(`POST /api/product/external-transfer-consent {"statement_confirmed": true, "statement_sha256": "<화면이 보인 문장의 SHA-256>"}`, 조회는 `GET`). 조회와 동의 사이에 업데이트로 문장이 바뀌었으면 409 `statement_changed`로 남기지 않는다.
- 기록은 상태 디렉터리의 `external-transfer-consent-<문장 해시 앞 16자>.json`(0600, 보호 파일 읽기 — 링크·다른 소유자 거부) 하나이고 한 번 만들면 바꾸지 않는다(먼저 남긴 동의가 이긴다). 문장의 SHA-256·출처(`install`·`admin`)·주체·시각만 남긴다. 문장이 바뀌면 파일 이름이 달라 다시 한 번 동의받는다. 문장을 바꿀 때는 바꾸기 전 해시를 `productExternalTransferStatementHistory`에 남긴다(옛 문장으로 남은 회차 감사 줄 재생, 시험이 지금 해시를 고정).
- 시험 계정을 쓴 외부 모델 회차는 지금처럼 대상 계정 저널에 `external_consent` 줄(이번 문장 해시·주체·시각·작업)을 남긴다(감사).
- 시작의 `external_transfer_confirmed`는 화면이 시작 확인으로 계속 싣는다. 제품 설치는 이 칸으로 동의를 대신하지 않고 설치 동의로 판정하며, 제품이 아닌 URL 준비 경로(개발·평가)는 지금처럼 이 칸을 회차 확인으로 쓴다. 초안 입력 `external_test_accounts`는 더 만들지 않고, 이미 저장된 회차와 옛 클라이언트를 위해 받기만 한다.

유료 승인(OpenRouter manifest)은 v4면 총량이 **점검 하나의 상한**이다: 설치 하나가 `max_runs`까지 점검을 돌리고, 점검마다 예약 기록(`.openrouter-<승인 해시>.run-<…>.ledger`)을 따로 두어 그 점검이 승인 총량을 넘지 않게 한다(점검마다 새 승인을 받지 않는다). v1~v3은 승인 총량·만료 안에서 여러 회차가 이어 쓴다. 같은 v4 승인 파일을 CLI 두 프로세스 경로와 제품 URL 진단에 함께 쓰지 않는다. 두 경로의 장부는 서로 합산되지 않는다. 기록은 보호 manifest 디렉터리에 두고, 매 요청 전에 잠금 안에서 다시 읽어 승인 총량을 넘지 않을 때만 예약한다. 응답을 확인한 호출은 실제 사용량으로 정산해 남은 예약을 다시 쓴다(P3 결정안 C07, `docs/openrouter-first-diagnosis.md`). v1~v3의 한도·만료·누적 예산 소진, v4의 만료·위임 실행 횟수 소진 후에는 기존 운영자 재승인이 필요하다. 예전 1회용 표식(`.used`)·`.ledger`·journal을 지우거나 고쳐 재승인하지 않는다. `.ledger`를 지우면 그 기록의 합계가 0으로 돌아가 총량 보장이 깨진다(점검 하나 안에서 지우거나 고쳐 재시도하지 않는다). 사용자 모델 입력은 설치된 승인 모델에 한정된다.

## 탐색·선택 워크플로 설치

새 설치에서 `target_policy.max_requests`와 함께 `target_policy.workflow`를 반드시 지정한다(탐색 흐름이 없는 새 설치 입력은 거부한다. 이미 설치된 제품은 `./update.sh`가 입력을 다시 읽지 않아 그대로다). `workflow` 블록의 제품 기본값은 [`workflow-defaults.json`](workflow-defaults.json) 하나가 정본이고, [최초 설치](#최초-설치) 예시의 `target_policy.workflow`는 그 파일과 같다(`scripts/ci/test_product_workflow_defaults.py`가 대조). 발견 수·페이지 수는 코드 상한(256)이다. 발견 목록 크기는 공개 투영 바이트 절단이 맡고, 페이지 수는 제품이 회차 요청 상한의 절반으로 다시 줄인다(최초 설치 예시의 요청 상한 400이면 200페이지). 쓰기(되돌릴 수 있는 상태 변경)는 기본으로 끈다.

탐색 경계·브라우저 샌드박스를 띄운 설치는 `target_policy.exploration` 블록을 넣는다([탐색 경계·브라우저 샌드박스](#탐색-경계브라우저-샌드박스설치-조직이-켬)). 없으면 탐색은 `NOT_RUN`이고 E② 정적 크롤만 쓴다.


Workbench에서 AI 자동 또는 사용자 승인 모드를 고른다. 두 모드 모두 보호 Worker의 E② Bash 경로로 초기 정적 탐색을 수행한다. 사용자 승인 모드는 저장된 발견 중 선택한 메서드·경로만 심화 검사하며, 설치 상한과 대상 등록에서 별도로 동의한 복구 가능한 상태 변경만 요청별 확인으로 보낸다. 자동 모드는 대상에 승인한 메서드를 쓰고(쓰기는 되돌릴 수 있는 쓰기 승인과 자동 모드 동의가 있을 때만), 진단 단계에서는 고른 끝점 밖이라도 대상 승인 범위 안의 경로면 보낸다. GET 폼은 별도 확인 대상이며, 정적 문자열에서 HTTP 메서드를 확인하지 못하면 `UNKNOWN`으로 남겨 자동 방문·선택하지 않는다. 동적 SPA 전체 탐색과 대상 로그인 A/B 연결은 지원하지 않는다.

상태 변경 본문은 최대 64KiB다. 개별 확인 기한은 도구·회차 기한과 proxy 1분 상한 중 빠른 값이며 화면에 실제 만료를 표시한다. 일시정지로 기한이나 예산을 연장하지 않는다. 초기 탐색·선택·명령 영수증은 PostgreSQL에 저장한다. 결과 불명 뒤 자동 재전송·예약 환불·재실행은 하지 않는다. 새 입력별 파생 설정은 최대 512개까지 보존하며 자동 삭제하지 않는다.

이 설정은 기존 유료 모델의 요청·토큰·USD 승인 한도를 늘리지 않는다. 새 워크플로는 충분한 모델 예산을 운영자가 사전 승인한 환경에서 사용한다. 기존 설치의 보호 파일을 편집하거나 자동 이관하지 않는다. 자세한 API·정책 제안은 [워크플로 계약](../../docs/contracts/workbench-engine-workflow.md)을 참조한다.

## 새 대상 등록·승인

1. Workbench에서 HTTPS URL, 명시적인 읽기 전용 경로, 운영자의 진단 권한과 해당 GET/HEAD의 비변경 승인 근거를 입력한다. 회차당 요청 상한은 설치의 `target_policy.max_requests`이고 화면이 그 값으로 등록하며 등록·승인 화면에 보인다(모드와 상관없이). 승인 유효 기간은 4시간이다. GET/HEAD라는 이유만으로 안전하다고 승인하지 않는다.
2. **대상 등록·소유 확인 준비**는 pending 기록과 임의 DNS TXT challenge만 만든다. 실행 권한은 발행하지 않는다. 현재 단일 관리자(`ABC2LAB`, 내부 subject `ARTEX`)만 등록·승인할 수 있다.
3. 표시된 `_abc2lab-challenge.<호스트>` 이름·값을 대상 DNS 운영 화면에 등록하고 **소유 확인 후 대상 승인**을 누른다. 서버가 TXT 소유 증명, 모든 DNS 주소, 설치 상한, 포트, 검증된 TLS 인증서와 leaf SPKI를 확인한다. 이 확인은 TLS handshake이며 대상 HTTP 진단을 실행하지 않는다. IP literal 대상은 초기 범위에서 지원하지 않는다.
4. 서버의 범위 확인 화면에서 경로·메서드·요청/모델/토큰/USD 예산과 외부 전송을 검토하고 명시적으로 시작한다. 범위 확인과 재조회는 DNS·대상 HTTP·모델을 호출하지 않는다. **시작 직전** 소유 증명·DNS 주소 집합·TLS 공개키·만료·철회를 재검증한 뒤 개량 Planner/Worker를 실행한다.

대상 승인 권한 모델은 #353에서 분리한 [후속 제안](../../docs/contracts/product-target-approval-proposal.md)이며 팀 합의 전이다. 승인 시 정상 TLS 1회(후보 주소 실패 시 최대 8회), 시작 직전 선택 IP에 TLS 1회를 수행한다. 각 접촉의 시도·결과는 `state/targets/tls-contacts` 보호 저널에 기록하고 기록 실패 시 차단한다. 대상 HTTP 0과 무접촉을 혼용하지 않는다.

승인은 보호된 `state/targets` journal에 영속화된다. 매 회차는 독립 target/scope 참조와 정확한 origin/IP/port/path/method/TLS pin을 갖는다. DNS 주소 집합이 바뀌면 새 진단은 시작되지 않으며, 실제 연결도 승인 IP로만 전송하고 TLS pin을 다시 검사한다. 리다이렉트는 자동 추적하지 않는다. 다른 등록 대상의 승인을 빌려 쓰지 않는다.

승인 철회는 해당 대상의 신규 실행을 막고 진행 중인 해당 대상의 context만 취소한다. 회차별 마감·불명 처리는 기존 계약을 따른다. 저장 보고서는 당시 target 참조의 승인 기록을 사용하므로 새 URL 등록이나 철회로 다른 회차의 범위를 바꾸지 않는다. 만료·DNS/TLS 변경 후에는 새 승인이 필요하다. 초기 등록 수 상한은 설치당 32개이며 기록 삭제·재설정으로 권한을 복구하지 않는다.

설치 v2는 새 제품 설치 형식이다. 기존 v1 고정 대상 설치의 저장 보고서/독립 CLI 계약은 유지하지만 자동 변환하지 않는다. v1→v2 데이터 이관은 운영자 검토가 필요한 별도 작업이다.

## 실행 경계와 영속 상태

```mermaid
flowchart LR
  B[Workbench 브라우저] --> F[정적 UI + 고정 API proxy]
  F --> A[인증 + URL v2 + 키 등록]
  A -->|private Unix IPC| P[보호 preparation]
  P --> W[개량 Planner / Worker]
  W --> E[E② 격리 Bash + 전송 통제]
  E --> T[승인된 HTTPS 대상]
  W --> D[(PostgreSQL 후보·판정·보고서)]
  P --> V[(authority·receipt·audit)]
  A -->|저장 보고서 bridge| P
```

workbench에는 DB·키·제품 상태 볼륨이 없다. preparation netns 안의 TCP 리슨은 preparation·api가 127.0.0.1, workbench가 frontend 망 고정 주소(`172.31.250.12:8787`)뿐이라 모든 인터페이스에 열린 포트가 없다(엔진이 탐색 제어망에 붙어도 그 망에 포트가 열리지 않게 하려는 조건, 계약 §9-1). 호스트 쪽 공개는 그대로 `127.0.0.1:8787`이다. api는 상태 볼륨을 읽기 전용으로 사용한다. preparation만 회차와 영속 상태를 쓴다. 세 서비스는 기존 loopback API 계약 때문에 preparation의 network namespace만 공유한다. PID·capability·rootfs는 분리한다. PostgreSQL과 시험 대상은 내부 control/target 망에 있으며 DB 포트를 공개하지 않는다. 외부 모델 연결은 명시적으로 설치된 보호 정책만 허용한다.

런타임은 UID 1000, read-only rootfs, cap_drop ALL, no-new-privileges다. [준비 서비스 seccomp](seccomp-preparation.json)는 [Docker 기본 정책](https://docs.docker.com/engine/security/seccomp/)의 deny 기본값에 필요한 namespace 조합과 내부 mount·pivot만 추가한다. 원본 Moby profiles commit은 `4b8214fc4971e06172938a1f1554ccff6647ee80`; [라이선스](seccomp-preparation.LICENSE)를 포함한다. Bash helper의 기존 capability 제거·추가 seccomp·네트워크 격리는 유지한다. AppArmor가 별도로 막는 호스트에서는 운영자의 정책 검토가 필요하다.

진단 Bash 격리에는 이미지 빌드 때 넣은 공개 JWT HMAC 서명 비밀 목록 `/usr/share/jindo/wordlists/jwt-secrets.txt`가 읽기 전용으로 보인다. 출처는 [wallarm/jwt-secrets](https://github.com/wallarm/jwt-secrets)(MIT) commit `99e2360ba3357d5d2ddac1f054f003945e82b9bc`의 `jwt.secrets.list`이고, sha256을 확인한 뒤 줄 끝 CR만 뺀다. 같은 디렉터리에 라이선스(`jwt-secrets.LICENSE`)가 있다. 진단 Bash 도구는 Worker에게 잡은 토큰의 서명을 이 목록 전체와 격리 안에서 오프라인으로 대조하라고 안내한다. 대조 자체는 대상에 아무것도 보내지 않는다. 빌드에는 이 파일을 받을 네트워크가 필요하고, 실행 중에는 내려받지 않는다. `/usr/share`의 나머지는 계속 격리 밖이다.

`postgres-data`(DB)와 `product-state`(키·정책·authority·receipt·audit)를 함께 백업하고 권한을 보존한다. `target-tls`는 소유 시험 전용이다. 재기동은 `docker compose down` 후 `docker compose up -d --wait`로 수행한다. `down -v`는 영속 상태를 삭제하므로 복구 절차에 사용하지 않는다. 실행 중 강제 종료는 unknown으로 남으며 자동 재실행하지 않는다. 진행 중인 회차가 없는데 새 시작이 `busy`로 막히면(이전 회차 자원 마감 미확인, C04) 같은 `down`·`up -d --wait` 재기동으로 풀린다. 준비 컨테이너의 init이 바뀐 것을 자원 종료 증거로 쓰며 이전 결과·예약·실행 횟수는 바꾸지 않는다([준비 문서](../../docs/url-diagnosis-preparation.md#c04c33-운영-보완-543-인계)). 완료된 회차는 재기동 후 저장 보고서로 조회한다.

### 탐색 경계·브라우저 샌드박스(설치 조직이 켬)

기본 설치는 탐색을 켜지 않는다(탐색 `NOT_RUN`, E② 정적 크롤만). 켜려면 `--profile exploration`으로 아래 네 서비스를 같이 띄우고 설치 입력에 `target_policy.exploration`을 넣는다.

- `explore-init`(한 번 실행): 운영자 보호 입력(root 0600) 네 개를 받아 경계 전용 볼륨(`explore-boundary-input`, uid 1001·0600)과 공개 CA 볼륨(`explore-ca`, 0644)으로 나눈다. 네트워크 없음.
- `explore-boundary`(uid 1001): 브라우저 입구 `172.31.248.10:3128`(`explore_browser_ingress`)과 직접 입구 `172.31.247.10:3129`(`explore_direct`)에만 리슨하고, 승인 대상에는 `target`·`frontend` 망으로 나간다. 제어 소켓은 `explore-control` 볼륨에 만들고 엔진 그룹(1000) 0660으로 넘긴다(비root 컨테이너는 소유자를 바꿀 능력이 없다). 접속은 엔진 uid(1000)의 `SO_PEERCRED`로만 받는다. 엔진(`preparation`)은 같은 볼륨으로 제어 소켓에, `explore_direct`로 직접 입구에 닿는다.
- `explore-browser`·`explore-mcp`: 아래 설명.

보호 입력(저장소 밖, root 소유 0600):

```bash
D=/srv/abc2lab-explore; sudo install -d -m 0700 "$D"
sudo openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 -subj '/CN=JinDo explore boundary CA' \
  -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign -keyout "$D/ca.key" -out "$D/ca.pem"
sudo sh -c "head -c 32 /dev/urandom > '$D/path.key'"
sudo cp deploy/product/explore-boundary.example.json "$D/boundary.json"   # 주소·상한을 설치에 맞게 고친다
sudo chmod 0600 "$D"/*
export EXPLORE_BOUNDARY_CONFIG_FILE=$D/boundary.json EXPLORE_CA_CERT_FILE=$D/ca.pem EXPLORE_CA_KEY_FILE=$D/ca.key EXPLORE_PATH_KEY_FILE=$D/path.key
```

경계 설정의 `evidence_dir`·`evidence_max_bytes`(경계 원자료, [계약 §4.1](../../docs/contracts/exploration-boundary.md#41-평가수용시험-회차의-경계-원자료-abc2labexplore-boundary-exportv1))는 평가·수용시험 회차 전용이다. 제품 설정에는 넣지 않는다(제품 경계 기록은 export하지 않는다). 평가 배치용 `eval_upstream`([계약 §4.2](../../docs/contracts/exploration-boundary.md#42-평가-배치의-경계-upstream-eval_upstream))도 제품 설정에는 넣지 않는다. 원자료 칸 없이 주면 경계가 시작하지 않는다.

설치 입력에는 다음 블록을 넣는다(`boundary_ca_file`은 installer 안의 경로다. installer 진입점이 `EXPLORE_CA_CERT_FILE`을 이 경로로 옮기고, 설치기가 설치 디렉터리로 복사해 SHA-256을 고정한다).

```json
"target_policy": { "exploration": {
  "control_socket": "/run/explore-control/control.sock",
  "direct_proxy": "http://explore-direct:3129",
  "boundary_ca_file": "/tmp/product-private/explore-ca.pem",
  "mcp_url": "http://explore-mcp:8931/mcp" } }
```

`max_external_requests`(선택, 0~4096)는 외부 통신 승인 모드에서만 쓰는 렌더링용 외부 자원 GET 상한이다. `request_share_percent`(선택, 1~100, 비우면 50)는 회차 대상 요청 수에서 E③ 확정 몫을 뗀 나머지 가운데 탐색이 쓸 수 있는 비율이다. 진단은 회차 요청 수에서 탐색이 실제로 쓴 수를 뺀 나머지를 받으므로, 탐색이 덜 쓰면 남은 몫은 진단이 쓴다. 이 칸이 없는 이전 설치도 50으로 읽는다. `direct_bash`(선택, 비우면 켬, `false`면 끔)는 탐색 에이전트에 원본처럼 Bash 도구를 줄지다(C30). 설치기는 보호 정책에 늘 `true`/`false`를 적는다. 이 기본값 전에 설치한 곳(보호 정책에 칸이 없음)은 `./update.sh`로는 바뀌지 않고 꺼진 채이며, 켜려면 다시 설치할 때 입력에 넣는다. 명령은 진단 Bash와 같은 격리 실행(`/app/e2-bash-sandbox`, 빈 network namespace) 안에서 돌고 나가는 길은 경계의 직접 입구 하나라서, 승인 범위·쓰기 승인·탐색 요청 예산·기록을 경계가 그대로 적용한다(명령 하나 2분, 출력 32 KiB). 엔진 컨테이너가 진단 Bash 샌드박스를 띄울 수 있어야 하고(설치 사전 검사와 같은 조건), 띄우지 못하면 그 회차는 Bash 없이 탐색한다. 경계 설정의 `control_endpoints`는 경계가 대상으로도 연결하지 않을 내부 주소(DB·엔진·MCP·CDP·경계 자신)다. 예시는 이 compose의 고정 주소를 그대로 넣었다. 경계 응답 상한(`max_response_bytes`)은 브라우저가 받는 번들까지 넣을 수 있게 크게 잡았다.

`explore-browser`(Chromium)와 `explore-mcp`(Playwright MCP)는 [탐색 계약](../../docs/contracts/exploration-boundary.md) §9-1 분리 배치의 브라우저 샌드박스다. 같은 이미지(Chromium과 `@playwright/mcp@0.0.84`만 들어 있고 엔진 바이너리·제어 비밀·보호 볼륨은 없음)를 다른 진입점으로 쓴다. Chromium은 브라우저 입구망(`explore_browser_ingress`)과 CDP 연결망(`explore_cdp`)에만, MCP는 제어망(`explore_control`)과 CDP 연결망에만 붙는다. 같은 namespace의 native 자식이 MCP 제어 포트에 닿던 B16을 배치로 막기 위해서다. `--profile exploration`을 줄 때만 렌더링된다. CA 파일(`explore-ca` 볼륨, `explore-init`이 씀)이 없으면 Chromium이 시작하지 않는다. MCP 옵션은 compose가 정하고(`--host`·`--port`·`--allowed-hosts`는 한 묶음, `--cdp-endpoint`는 Chromium의 `--cdp-listen` 주소), 모델에 노출하는 도구는 서버의 고정 목록(`server/mcp_tool_policy.go`)으로 거른다. Chromium 157은 `--remote-debugging-address`를 무시하고 CDP를 loopback에만 열므로, Chromium 실행기(`explore-chromium.js`)가 CDP 연결망 주소 하나에만 리슨하는 TCP 중계를 둔다. 구성 조건은 `scripts/ci/test_product_explore_browser.py`가 렌더링으로 확인한다.

## 화면별 실제 API

| 화면 | 연결 |
|---|---|
| 로그인 | `/api/auth/status`, `/api/auth/login`, `/api/auth/refresh`(새로고침 때 갱신 쿠키로 토큰 재발급), `/api/auth/logout` |
| 대시보드 | URL v2 catalog·현재 receipt/status. 전체 이력 미제공 안내 |
| 새 점검 | `/api/diagnoses/v2/catalog`, `.../drafts`, `/api/product/targets`, `/api/product/model-credentials` |
| 자산 탐색 | 현재 진단의 서버 승인 scope. 별도 인벤토리·자동 크롤링 미지원 안내 |
| 범위 확인 | URL v2 validate·scope·budget·명시적 start |
| 점검 진행 | URL v2 status/receipt·stop, 실제 task request-approvals |
| 보고서 | 저장 run·remediation·HTML download bridge |

404/501·조회 실패·unknown은 실행을 막는다. 일반 `POST /api/tasks`로 전환하지 않는다. 일반 HTTP 관찰은 검토 후보이며 지원되는 E③ 판정이 없으면 확정 취약점으로 표시하지 않는다.

## 소유 로컬 Docker 수용

`compose.acceptance.yaml`은 시험 overlay다. Juice Shop **v15.0.0**(digest `fe8cecfec60f7856a02b52072c879b1baf73f5a97faafdeb12ed9e8eaccc0c3d`), HTTPS front, 합성 OpenAI 호환 모델만 추가한다. 제품의 개량 엔진·URL v2·E②·DB·보고서는 실제 경로다.

수용 설치 v2는 대상 origin/IP/path 없이 `target_policy.private_cidrs: ["172.31.253.0/24"]`, `allowed_ports: [9443]`, 시험 resolver `172.31.252.40:5353`, `upstream_ca_file: "/target-tls/ca.pem"`와 로컬 모델 `http://172.31.252.30:8080/v1`만 준비한다. fixture-init은 소유 시험 CA·두 HTTPS front 인증서·DNS 제어 토큰을 전용 볼륨에 생성한다. 제품 installer는 시험 인증서나 대상 승인을 만들지 않는다.

Workbench에서 `https://juice-a.test:9443/rest/products`, `https://juice-b.test:9443/rest/products`를 각각 등록한다. 보호된 DNS 제어 토큰으로 시험 DNS에 challenge를 게시한 뒤 UI 승인·별도 진단을 진행한다. 각 Worker는 허용 상품 경로를 읽고, 다른 승인 대상에 대한 송신이 거부되는지 시도한다. 기존 `juice.test` 단일 대상 fixture/응답 유실·저장 보고서 시험 경로도 유지한다. 내부망 CIDR이 호스트와 충돌하면 운영자가 시험 overlay의 주소를 함께 조정한다.

```bash
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.acceptance.yaml build
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.acceptance.yaml up -d --wait
```

모델 통계는 loopback 49082 `/stats`, 대상 A/B 통계는 각각 49081/49084 `/stats`, 소유 DNS 제어는 49083 `/control`이다. DNS 제어 토큰은 시험 전용 보호 파일에서만 읽는다. 대상 readiness는 TCP만 확인한다. `scripts/product-diagnosis-browser.cjs`는 별도 Chrome CDP와 보호된 합성 설치 입력을 사용해 실제 root Workbench를 조작한다. 시작 응답 유실 시험은 실제 서버가 수락한 응답만 버린다. 모델·진단 응답을 브라우저에서 위조하지 않는다. 실모델 수용은 실제 USD 승인과 운영 키가 별도로 준비된 뒤 수행한다.

두 URL의 실제 승인·격리·키 재사용·보고서 및 미실행 Qwen 구분은 [제품 v2 수용 기록](../../docs/product-targets-v2-acceptance.md)을 따른다.

### 탐색·선택·요청 승인 종단 시험

제품은 늘 workflow를 켠다(새 설치 필수). [워크플로 계약](../../docs/contracts/workbench-engine-workflow.md)과 [실측 수용 기록](../../docs/workbench-workflow-acceptance.md)을 따른다. 위 화면 API 표는 workflow 없이 설치된 옛 설치의 경로다. 지금 설치는 자산 탐색·선택·요청 승인·보고서를 실제 workflow API에 연결한다.

소유 일회용 환경에서 `compose.workflow-acceptance.yaml`을 세 번째 overlay로 추가하면 모델은 `workflow-model`, A/B front는 `workflow-target` 역할을 사용한다. `/workflow`는 시험용 HTML 탐색 페이지이고 실제 상품·버전·계정 생성은 뒤의 Juice Shop에 전달한다. 모델 id는 설치 JSON에 `owned-synthetic-workflow`로 명시한다. 유료 모델 수용에 사용하지 않는다.

```bash
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.acceptance.yaml -f deploy/product/compose.workflow-acceptance.yaml build
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.acceptance.yaml -f deploy/product/compose.workflow-acceptance.yaml up -d --no-build --wait
```

브라우저 시험의 기본 포트는 제품18887, A/B 통계49481/49484, 모델49482, DNS제어49483, 별도 소유 Chrome CDP49439다. Compose의 `PRODUCT_PORT`, `PRODUCT_TARGET_STATS_PORT`, `PRODUCT_TARGET_B_STATS_PORT`, `PRODUCT_MODEL_STATS_PORT`, `PRODUCT_DNS_CONTROL_PORT`를 이에 맞춘다. 호스트의 다른 내부망과 충돌하면 기존 시험 안내대로 네트워크 주소와 설치 JSON의 CIDR/resolver/model 주소를 함께 바꾼다.

fixture-init이 만든 새 `/target-tls/control-token`을 stdout에 노출하지 않고 mode0600의 전용 파일로 복사한다. `scripts/workbench-workflow-browser.cjs <manual|auto|stop|recover|design> <private-install.json> <private-dns-token> <output-dir>` 순서로 실제 브라우저를 조작한다. Chrome CDP와 스크립트는 같은 loopback 환경에서 연결해야 한다. 이번 기록은 Windows Chrome157·Node22를 사용했다. 상태·실행 결과를 브라우저 내부 store에 주입하지 않는다.

동일 이미지·볼륨 재시작은 `stop workbench api preparation postgres` 뒤 같은 Compose의 `up -d --no-build --wait postgres preparation api workbench`로 확인한다. 설치 당시와 helper 지문이 다른 이미지는 기존 pin 검사에서 거절된다. 보호 파일을 고치거나 unknown 저널·예산 예약을 지워 이미지 변경을 우회하지 않는다. 이미지 교체·설치 세대 마이그레이션은 별도 검토가 필요하다.

비밀번호 재설정은 실행 중인 Workbench의 `product-password-hash`가 stdin으로 받은 비밀번호를 Go bcrypt로 해시하고 PostgreSQL에는 해시만 전달한다. `pgcrypto` 확장이나 스키마를 추가하지 않는다. 새 비밀번호는 12~72 bytes이며 명령행·컨테이너 환경변수·파일에 원문을 넣지 않는다. 공통 Compose 진입점은 설치 입력의 실제 경로가 저장소 밖이고 파일 권한이 0600인지 확인한 뒤 Docker를 호출한다.

## E② 미완료 intent 수동 복구

기존 Host가 `open` 저널의 미완료 intent 때문에 기동하지 못하거나 새 실행을 열지 못할 때만 [격리 계약](../../docs/contracts/e2-host-operator-recovery.md)을 적용한다. 새 점검 시작이 `409 busy` + `busy_reason` `e2_host_recovery_required`로 거절되거나, 운영자 해제 상태에 `e2_host_recovery_required: true`가 보이면 이 경우다(2026-12-01). 멈춘 작업 해제는 준비 서비스만 다시 띄우고 이 기록은 풀지 않는다. 정상 봉인이나 `interrupted`로 바꾸는 절차가 아니다. 먼저 기존 회차의 결과 불명, 상태 변경 가능 요청의 대상 리셋 필요 여부, 현재 예산을 운영자가 확인한다. 기존 실행을 재전송하지 않는다.

운영자는 실제 설치 Compose 프로젝트와 이미지 SHA를 확인하고 모든 제품 서비스를 정지한다. PostgreSQL만 다시 시작한 상태에서, 기존 설치의 `e2-host-state` 및 `e2-host-ipc` 볼륨을 그대로 마운트한 일회성 복구 컨테이너를 실행한다. `DOCKER_GID`는 Docker 소켓 그룹 ID다. Docker 소켓에 접근하는 컨테이너는 사실상 호스트 root와 같은 권한을 가진다. `:ro` 바인드, 읽기 전용 rootfs, capability 제거는 Docker API의 쓰기 요청을 막지 않는다. 따라서 신뢰할 수 있는 호스트 운영자만 이 오버레이를 일회성으로 실행하고, `run --rm` 종료 직후 컨테이너가 제거됐는지 확인한다. 소켓을 컨테이너에 주지 않는 호스트 측 운영 도구 또는 권한을 제한한 Docker API 프록시는 향후 대안이지만 이 복구 명령의 현재 증거 계약은 이를 구현하지 않는다. 기존 설치 환경변수와 Compose 프로젝트명을 그대로 유지한다. 다음 명령은 형식 예시이며 `RUN_REF`, `REVISION`, `CHECKPOINT`, `OPERATOR`를 실제 비민감 참조로 바꾼다.

```bash
export DOCKER_GID="$(stat -c %g /var/run/docker.sock)"
docker compose -f deploy/product/compose.yaml stop
docker compose -f deploy/product/compose.yaml up -d --no-deps postgres
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.recovery.yaml run --rm --no-deps e2-recovery \
  product-e2-recover -mode status -root /h -run "$RUN_REF"
docker compose -f deploy/product/compose.yaml -f deploy/product/compose.recovery.yaml run --rm --no-deps e2-recovery \
  product-e2-recover -mode recover -root /h -run "$RUN_REF" -revision "$REVISION" \
  -checkpoint "$CHECKPOINT" -operator "$OPERATOR" -project abc2lab-product \
  -docker-socket /var/run/docker.sock
```

조회 결과의 `Head.Revision`과 `Head.Checkpoint.MAC`을 변경 없이 복구 명령에 넣는다. head가 바뀌면 거부된다. Docker가 동일 설치의 다른 실행 컨테이너가 아직 작동 중이라고 보고하면 `recovery_not_eligible`로 차단된다. 이때 강제 파일 삭제·epoch 교체·볼륨 교체를 하지 않는다. 미완료 head가 여러 개이면 각각 조회·복구한다. 한 head의 복구가 끝나도 나머지가 미복구이면 일반 Host 기동은 계속 차단된다. 복구 기록은 `operator-recovery.json`으로 보호 Host 볼륨에 한 번만 남으며, 원본 `events.jsonl`과 `head.json`은 그대로다. 모든 head를 복구한 뒤 서비스를 정상 기동하고 새 회차를 시작한다. 기록이 삭제·손상되면 다시 차단된다. 기본 제품 Compose에는 Docker 소켓이 마운트되지 않으며, 복구 오버레이는 정상 `up`에 포함하지 않는다.

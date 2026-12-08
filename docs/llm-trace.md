# 모델 호출 흐름 분석 (`cmd/llm-trace`)

회차(task) 하나에서 모델이 **무엇을 보고(새 입력) 무엇을 생각하고(추론) 무엇을 했는지(답 글·도구 호출)**를
호출 순서대로 펼쳐, 헤매는 지점을 찾는 분석 도구다. 진단 성능 개선의 출발점으로 쓴다(사용자 요청 2026-12-08).
평가 러너·공식 지표·판정을 대체하지 않는다. 표시는 실마리이고 판정이 아니다.

## 기록 켜기

분석할 회차는 모델 호출 기록(`llm_records`)을 켠 설치에서 돌린다. 설치 입력에 `"llm_records": {"enabled": true}`를
넣고 새로 설치한다(값이 설치 기록 해시에 묶임, [제품 README](../deploy/product/README.md)). 러너 회차는
`split.llm_records: true`([러너](evaluation/runner.md)). 켜면 역할(Planner·Worker·목표 분해·압축·후보 검증 등)과
관계없이 제공자가 응답한 호출마다 한 행이 남는다. 칸 규칙은 [llmrec 저장 경계](contracts/dlp-projection.md#llmrec-저장-경계):

- 프롬프트: 앞 32 KiB·뒤 224 KiB. 이전 턴 추론은 빼고(그 턴 행의 응답 칸에 있음), 도구는 이름만.
- 응답: 끝난 까닭·도구 호출·답 글·**추론 글(`reasoning`)**. 앞 192 KiB·뒤 64 KiB.
- 회차당 1 GiB. 넘으면 본문 대신 가능한 만큼 크기·해시 표지를 남기고, 남은 공간이 없으면 글 칸도 비운다(`body_missing` 표시).

## 실행

DB에서 고정 SELECT만 하고(읽기 전용 트랜잭션, `public.llm_records`), DSN은 `ARTEX_LLM_TRACE_DSN` 환경 변수로만
받는다. 결과물에는 대상 응답·시험 계정 값이 그대로 들어가므로 **저장소 밖**에만 쓴다(`--out`이 git 작업 트리 안이면
거부, 이미 있는 경로도 거부). 다 쓴 뒤에만 `--out` 이름으로 옮겨서 실패하면 반쯤 쓴 결과가 남지 않는다.

```sh
go run ./cmd/llm-trace --list                          # 기록이 있는 최근 회차(task_id·호출 수·시각)
go run ./cmd/llm-trace --task-id 42 --out ~/trace/42   # 분석 파일 만들기
```

제품 Postgres는 호스트에 포트를 열지 않고 내부 `control` 망의 고정 주소(`172.31.252.10`)에만 있다. 그래서 같은
postgres 이미지로 일회성 컨테이너를 그 망에 붙여 정적 빌드한 도구를 돌린다(제품 컨테이너는 건드리지 않음). 컨테이너
안에서는 호스트 저장소의 `.git`이 보이지 않으므로 `OUT`은 반드시 저장소 밖 디렉터리로 잡는다.

```sh
BIN=$(mktemp -d) OUT=~/llm-trace-out          # 둘 다 저장소 밖
mkdir -p "$OUT"
CGO_ENABLED=0 go build -o "$BIN/llm-trace" ./cmd/llm-trace
( umask 077; printf 'ARTEX_LLM_TRACE_DSN=host=172.31.252.10 user=postgres dbname=abc2lab sslmode=disable password=%s\n' \
    "$(cat "$PRODUCT_POSTGRES_PASSWORD_FILE")" > "$BIN/dsn.env" )
NET=<제품 compose 프로젝트 이름>_control      # docker network ls 로 확인(설치마다 프로젝트 이름이 다름)
IMG=postgres:16-bookworm@sha256:5264710be20f409750ac6dc4e5706dcef929c87e241605463f0f9aefa932a8d9   # deploy/product/compose.yaml과 같은 이미지
run() { docker run --rm --network "$NET" --env-file "$BIN/dsn.env" -v "$BIN/llm-trace:/llm-trace:ro" -v "$OUT:/out" \
    --user "$(id -u):$(id -g)" --entrypoint /llm-trace "$IMG" "$@"; }
run --list
run --task-id 42 --out /out/task-42
rm -rf "$BIN"                                  # DSN 파일(비밀번호) 지우기
```

2026-12-08에 같은 구조(내부 망 + 같은 이미지의 postgres + 일회성 컨테이너)로 `--list`와 분석 파일 생성을 확인했다.
실제 제품 설치에서는 아직 돌려 보지 않았다.

## 결과물

| 파일 | 내용 |
|---|---|
| `overview.md` | 호출·세션 수, 역할별 호출, 토큰 합, 표시 개수, 세션 표(`s1`·`s2`… 이름·역할·호출 번호·시각·토큰·표시), 표시별 호출 목록 |
| `timeline.md` | 호출마다 한 줄: 번호·시각·세션·역할·끝난 까닭·입력/출력 토큰·도구 호출(입력 앞부분)·표시 |
| `sessions/NNN-<세션>.md` | 세션별 상세: 호출마다 새 입력(도구 결과·라운드 입력), 추론, 답 글, 도구 호출. 긴 글은 앞뒤만 |
| `calls.jsonl` | 호출마다 한 줄, DB 봉투에서 복원한 새 입력·추론·도구 입력을 추가로 줄이지 않은 값. DB 기록 자체가 잘린 부분은 복원할 수 없다. 호출 번호(`id`)로 찾는다 |

**새 입력**은 그 호출 직전 모델 답 뒤에 들어온 메시지다(세션 첫 호출이면 대화 전체). 그보다 앞의 대화는 같은 세션의
이전 호출에 있으므로, 세션 파일을 위에서 아래로 읽으면 대화가 이어진다. 프롬프트가 잘렸어도 새 입력이 뒤 224 KiB
안에 있으면 온전히 읽는다.

표시:

| 표시 | 뜻 |
|---|---|
| `repeat_tool_call` | 같은 세션에서 같은 도구를 같은 입력으로 다시 부름(첫 호출 번호를 같이 적음) |
| `tool_error` | 직전 도구 결과가 오류(`is_error`)로 돌아옴 |
| `call_error` | 모델 호출 자체가 실패함(상태·오류 코드) |
| `max_tokens` | 출력 토큰 상한에 걸려 답이 끊김 |
| `no_action` | 도구 호출도 답 글도 없음 |
| `input_clipped` | 새 입력이 기록 한도보다 커서 뒤쪽만 남음 |
| `reasoning_clipped` | 추론이 기록 한도보다 길어 가운데가 잘림 |
| `body_missing` | 응답한 호출인데 본문을 온전히 읽지 못함(회차 상한·다른 형식·긴 답 글이나 도구 입력의 잘림 등) |

## 한계

- 보내기 전 검사(예산 등)에서 막힌 호출은 행이 없다.
- 대상에 실제로 무엇이 나갔는지의 정본은 E② 저널이다. 여기서 보이는 것은 모델이 받은 도구 결과까지다.
- 기록을 켜기 전(또는 2026-12-08 이 변경 전)에 쓴 행에는 추론 글이 없고 `thinking_bytes`만 있다.

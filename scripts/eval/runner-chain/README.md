# 러너 체인 대본 — 설치·시작 전 검사·실제 회차

연습 대상(VAmPI·crAPI·NodeGoat)을 제품 설치 하나에 띄우고, 실제 회차를 처음부터 이행점검까지 돌리는 대본이다.
회차 하나의 흐름은 다음과 같다.

1. 최초 회차
2. 후보 고르기
3. 후속 검토(E③)
4. 조치 저장
5. 이행점검

공식 비교 평가(`docs/evaluation/official-run.md`)와는 별개다. 개발 중 회차와 흐름 확인에 쓴다.

- 이 폴더: `install/`(설치), `chain/`(회차·뒤처리), `gates/`(시작 전 검사), `config/`(설치 입력 틀·고정 값)
- 합성 회차 대본(`synth/`)과 원본 대 우리 대본은 다음 PR에서 들어온다.

## 0. 준비물과 경로

- Docker(compose v2), Go, Python 3.12, git
- 화면 자동화용 venv: `python3 -m venv ~/jindo-venv && ~/jindo-venv/bin/pip install playwright && ~/jindo-venv/bin/playwright install chromium`
- 경로는 환경변수로 정한다(`paths.sh`). 기본값을 그대로 써도 된다.

| 변수 | 기본 | 뜻 |
|---|---|---|
| `JINDO_RUNS` | `~/jindo-runs` | 결과·설치 상태(저장소 밖이어야 한다) |
| `JINDO_SECRETS` | `~/jindo-secrets` | 키·관리자 비밀번호(0700) |
| `JINDO_WORKTREES` | `~/jindo-worktrees` | 커밋별 빌드 작업 트리 |
| `JINDO_PY_BROWSER` | `python3` | 위 venv의 python(`~/jindo-venv/bin/python`) |
| `JINDO_PROJECT` | `jindo-runner` | 설치의 compose 프로젝트 이름 |
| `JINDO_PRODUCT_PORT` | `48787` | 제품 화면·API 포트 |
| `JINDO_WIN_DRIVE` | `D` | WSL에서 디스크 여유를 볼 Windows 드라이브 글자 |

- JINDO_WIN_DRIVE는 WSL 디스크가 있는 드라이브로 맞춘다(예: C).
- `JINDO_RUNS`·`JINDO_SECRETS`(그리고 따로 덮어쓴 `JINDO_STATE`·`JINDO_CHAIN_OUT`·`JINDO_CRAPI_KEYS`)는 저장소 밖이어야 한다. 상대 경로·심볼릭 링크를 풀어 본 뒤 저장소 안이면 시작하지 않는다.

한 기계에는 설치를 하나만 띄운다. 제품 compose의 망 주소와 포트가 고정이라, 두 설치를 띄우면 겹친다.

## 1. 키 넣기

```bash
install -d -m 700 ~/jindo-secrets
printf '%s' '<OpenRouter API 키>' > ~/jindo-secrets/openrouter.key && chmod 600 ~/jindo-secrets/openrouter.key
printf '%s' '<관리자 비밀번호 12자 이상>' > ~/jindo-secrets/admin-password && chmod 600 ~/jindo-secrets/admin-password
```

- 키와 비밀번호는 저장소·채팅·PR에 붙이지 않는다.
- 관리자 비밀번호는 시험 계정 비밀번호와 달라야 한다(같으면 회차가 시작하지 않는다).
- OpenRouter 키의 남은 한도가 $6보다 적으면 체인이 시작하지 않는다.
- 회차용 키에는 한도를 걸어 둔다. 한도가 없는 키는 남은 한도를 읽을 수 없어서, 회차마다 하는 한도 검사에서 멈춘다.

### NodeGoat 시드 비밀번호

NodeGoat 시드 계정(user1·user2) 비밀번호는 NodeGoat 소스의 공개 기본값이지만 저장소에 두지 않는다(CLAUDE.md 절대 규칙 2).
값은 `prepare_targets.sh`가 받아 둔 NodeGoat 고정 커밋 소스의 `artifacts/db-reset.js`에서 확인한다. 둘 중 하나로 넣는다.

```bash
# (가) 환경변수(둘 다)
export JINDO_NG_USER1_PASSWORD='<user1 비밀번호>' JINDO_NG_USER2_PASSWORD='<user2 비밀번호>'
# (나) 비밀 폴더 파일(틀: config/nodegoat-accounts.example.json)
cp config/nodegoat-accounts.example.json ~/jindo-secrets/nodegoat-accounts.json && chmod 600 ~/jindo-secrets/nodegoat-accounts.json
# 그다음 파일을 열어 user1·user2 값을 채운다
```

NodeGoat를 돌리지 않으면(`E3F_TARGETS=vampi`) 넣지 않아도 된다.

## 2. 대상 셋 띄우기

```bash
bash install/prepare_targets.sh            # 처음 한 번: NodeGoat 빌드(고정 커밋), crAPI 이미지(고정 digest)·서명 키
```

- VAmPI는 설치 때 저장소 compose가 빌드한다. 같은 VAmPI 이미지로 여러 번 비교하려면 `CHAIN_VAMPI_IMAGE=<이미지 ID>`로 고정한다.
- 설치는 체인이 올리고 내린다(`install/up.sh`·`install/down.sh`).
- 설치만 띄워 대상 등록·선언까지 확인하려면(회차 없음, 모델 키 안 넣음):

```bash
CHAIN_SETUP_ONLY=1 CHAIN_TARGETS=vampi bash chain/real_multi3.sh <dev 커밋> 65
bash install/down.sh                       # 끝나면 내린다(볼륨·보호 입력까지 지움)
```

- 화면: `http://localhost:48787`, 관리자 아이디 `ABC2LAB`, 비밀번호는 `~/jindo-secrets/admin-password`.
- 시험 계정 값은 `$JINDO_RUNS/install/private/login.txt`(0600)에 있다.

## 3. 합성 회차

유료 회차는 dev 합성(기본·동시 두 회차)을 통과한 커밋에서만 돈다.

- 합성 대본은 다음 PR(`synth/dev_synth.sh`)이다. 그 전에는 다른 곳에서 합성을 통과한 커밋에서만 `E3F_SYNTH_PASSED=<그 커밋>`을 주고 체인을 돌린다.
- 이 값은 `run-meta.json`에 "운영자 진술"로 남는다.

## 4. VAmPI 한 회차

```bash
export JINDO_PY_BROWSER=~/jindo-venv/bin/python
E3F_TARGETS=vampi bash chain/chain_e3flow.sh <dev 커밋>
```

- 시작 전 검사는 하나라도 걸리면 돈 드는 호출 전에 멈춘다.
  - 디스크 50GB
  - 시계 어긋남 70초에 0.5초 이하
  - 키 한도 $6
  - 메모리 4GB: 못 미치면 30초마다 다시 보며 최대 60분 기다린다
  - 다른 컨테이너 없음
  - 합성 통과
- 메모리·디스크는 WSL이면 Windows 값(PowerShell)으로 읽는다.
  - 메모리: 커밋 여유와 WSL 안 여유
  - 디스크: `JINDO_WIN_DRIVE` 드라이브(기본 D). WSL 디스크가 있는 드라이브로 맞춘다(예: C). 없는 드라이브면 '못 읽음'으로 시작하지 않는다.
- WSL이 아니면 리눅스 값으로 읽는다.
  - 메모리: `/proc/meminfo` MemAvailable
  - 디스크: Docker 데이터 폴더의 df
- 둘 다 못 읽으면 시작하지 않는다.
- 조건: Qwen4(PrimeIntellect 고정), 요청 800, 3600초, 회차 비용 상한 $4, 체인 상한 $10.
- VAmPI가 이행점검까지 못 가면 다른 대상으로 넘어가지 않고 멈춘다. 설치는 남겨 두니, 원인을 본 뒤 `install/down.sh`로 내린다.
- 끝난 뒤 정답 비교·보고서: `bash chain/after_chain.sh <결과 폴더> <dev 커밋>`. 설치가 떠 있을 때만 된다.
- 세 대상을 다 돌리려면 `E3F_TARGETS`를 빼면 된다(VAmPI → crAPI → NodeGoat, 2시간 안팎).

## 5. 흐름 확인용과 비교 회차

| | 비교 회차 | 흐름 확인용 |
|---|---|---|
| 지정 | 기본(`CHAIN_PURPOSE=compare`) | `CHAIN_PURPOSE=flowcheck` |
| 결과 폴더 | `$JINDO_RUNS/chain/compare-<시각>/` | `$JINDO_RUNS/chain/flowcheck-<시각>/` + `PURPOSE.txt` |
| 숫자 | 비교·발표 숫자에 쓴다 | 쓰지 않는다(기능이 끝까지 도는지만 본다) |

- 비교할 회차는 전부 같은 커밋에서 돌린다.
- 흐름 확인용에서 이행점검 계획이 알려진 한계로 거절될 때 기록만 하고 넘기려면 `CHAIN_FOLLOWUP_PLAN_UNAVAILABLE_OK=1`을 준다.
  - 넘어가는 사유는 `original_request_unavailable`·`class_not_supported`·`object_id_not_supported`뿐이다.
  - 다른 사유는 그대로 멈춘다.
- 시계 어긋남이 0.5초를 넘으면 시작하지 않는다. 흐름 확인용에서만, 사람이 이유를 적어 넘길 수 있다:
  `CHAIN_CLOCK_OVERRIDE_NOTE="<이유>"`(앞서 잰 값은 `CHAIN_CLOCK_PRIOR`). 잰 값·이유가 `run-meta.json`에 남는다(시계가 기준 안이라 넘길 필요가 없었어도 이유는 남는다, `override: false`). 비교 회차는 넘길 수 없다.

## 6. 결과 폴더에 남는 것

모든 결과 폴더에 `run-meta.json`이 생긴다.

- 빌드 커밋
- 대본 커밋과, 커밋 안 한 대본 변경이 있었는지
- 기계 이름
- 돌린 사람(`git config user.name`, 없으면 OS 사용자)
- 시작 시각
- 목적
- 시작 전 검사 결과: 메모리·디스크를 어느 방식(`wsl_powershell_*` / `linux_*`)으로 읽었는지 포함

결과 폴더에는 대상 응답과 모델 기록이 들어 있다. 저장소에 올리지 않는다.

## 7. 대본 시험

네트워크·Docker·모델 호출 없이 돈다. 대본을 고치면 같이 돌린다.

```bash
bash tests/test_paths.sh        # 결과·비밀 경로가 저장소 안이면 거절(상대 경로·링크·하위 경로 덮어쓰기)
bash tests/test_run_checks.sh   # 역할 진술·키 한도 검사가 실패·빈 값·모르는 값에서 멈추는지
bash tests/test_clock_gate.sh   # 시계 검사 통과·넘김·멈춤과 기록 줄이 늘 JSON인지(넘김 이유에 따옴표·역슬래시·줄바꿈)
```

## 8. 같이 쓰는 기계에서

- 체인이 도는 동안 `$JINDO_RUNS/MEASURING` 파일이 있다.
- 그 사이 같은 기계의 다른 사람은 Docker·빌드·무거운 시험을 쉰다.
- 회차 컨테이너에 `docker exec`·`inspect`·`logs`를 하지 않는다(회차 경계 기록이 무효가 된다).

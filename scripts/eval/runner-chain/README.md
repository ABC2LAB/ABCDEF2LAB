# 러너 체인 대본 — 설치·시작 전 검사·실제 회차

연습 대상(VAmPI·crAPI·NodeGoat)을 제품 설치 하나에 띄우고, 실제 회차를 처음부터 이행점검까지 돌리는 대본이다.
회차 하나의 흐름은 다음과 같다.

1. 최초 회차
2. 후보 고르기
3. 후속 검토(E③)
4. 조치 저장
5. 이행점검

공식 비교 평가(`docs/evaluation/official-run.md`)와는 별개다. 개발 중 회차와 흐름 확인에 쓴다.

- 이 폴더: `install/`(설치), `chain/`(회차·뒤처리), `gates/`(시작 전 검사), `synth/`(dev 합성), `config/`(설치 입력 틀·고정 값)
- 원본 대 우리 대본은 다음 PR에서 들어온다.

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

### crAPI 검증 전용 특권 계정(D3)

crAPI의 검증 전용 특권 계정(§5-0-2)은 crAPI 시드 정비사 계정 하나다. 값은 crAPI 고정 판 소스의 공개 기본값이지만 저장소에 두지 않는다.
값은 crAPI v1.1.6 `services/workshop/core/management/commands/seed_database.py`(`create_mechanics`)에서 확인한다.

```bash
cp config/crapi-verification-admin.example.json ~/jindo-secrets/crapi-verification-admin.json && chmod 600 ~/jindo-secrets/crapi-verification-admin.json
# 그다음 파일을 열어 username(정비사 이메일)·password를 채운다
```

crAPI를 돌리지 않거나 `CHAIN_VERIFICATION_ADMIN=0`이면 넣지 않아도 된다. 파일이 없으면 체인이 crAPI 계정 준비에서 멈춘다(`secret_file_missing`, 유료 회차 전).

## 2. 대상 셋 띄우기

```bash
bash install/prepare_targets.sh            # 처음 한 번: NodeGoat 빌드(고정 커밋), crAPI 이미지(고정 digest)·서명 키
```

- VAmPI는 설치 때 저장소 compose가 빌드한다. 같은 VAmPI 이미지로 여러 번 비교하려면 `CHAIN_VAMPI_IMAGE=<이미지 ID>`로 고정한다.
- 설치는 체인이 올리고 내린다(`install/up.sh`·`install/down.sh`).
- crAPI 준비 점검에 쿠폰 시드 확인이 있다(`chain/crapi_coupon.py`, 설정 `config/crapi-coupon-check.json`): A로 시드 쿠폰 하나를
  validate-coupon에 보내 200·같은 코드가 아니면 체인이 멈춘다. 없는 임의 코드는 원본 crAPI가 500으로 답하므로 상태만 기록한다.
- `up.sh`는 빌드 전에 제품 compose의 고정 서브넷이 이미 있는 Docker 망과 겹치는지 본다(`gates/subnet_overlap.py`, 읽기만).
  겹치면 겹친 망 이름·붙은 컨테이너 수를 찍고 멈춘다. 망·컨테이너는 지우지 않는다 — 주인을 확인하고 사람이 정리한 뒤 `down.sh`로 `private/`를 치우고 다시 올린다.
- 비교 회차(`CHAIN_PURPOSE=compare`)는 `down.sh`가 내리기 전에 설치의 PG·Mongo DB를 회차 폴더 `db-dump/`에 덤프한다(`chain/db_dump.py`:
  PG는 DB마다 `pg_dump -Fc`와 비밀번호 뺀 globals, Mongo는 `mongodump --archive --gzip`). 덤프에는 DB 내용(자격·대상 응답)이 그대로 들어가므로
  폴더 0700·파일 0600이고, 덤프 밖(`manifest.json`·출력)에는 서비스·DB 이름·크기·sha256·종료 코드만 남는다. 덤프가 실패하면 내리지 않는다
  (볼륨 그대로, 원인은 `db-dump/manifest.json`). 덤프 없이 내리려면 사람이 정해서 `JINDO_DOWN_WITHOUT_DUMP=1 bash install/down.sh`.
  체인이 앞 대상 서비스를 멈춰 두므로 멈춘 DB 컨테이너도 잠깐 켜서(준비 기다림 상한 `JINDO_DB_DUMP_START_WAIT`, 기본 120초) 뜨고 다시 멈춘다
  (manifest 항목에 `was_state`·`restopped`). 켜지 못하거나 준비가 안 되면 실패다.
- 설치만 띄워 대상 등록·선언까지 확인하려면(회차 없음, 모델 키 안 넣음):

```bash
CHAIN_SETUP_ONLY=1 CHAIN_TARGETS=vampi bash chain/real_multi3.sh <dev 커밋> 65
bash install/down.sh                       # 끝나면 내린다(볼륨·보호 입력까지 지움)
```

- 화면: `http://localhost:48787`, 관리자 아이디 `ABC2LAB`, 비밀번호는 `~/jindo-secrets/admin-password`.
- 시험 계정 값은 `$JINDO_RUNS/install/private/login.txt`(0600)에 있다.

### Juice Shop(넷째 대상, 감독 D-62·D-64 — 고를 때만 들어감)

`CHAIN_TARGETS`·`E3F_TARGETS`에 `juiceshop`을 넣을 때만 설치에 들어간다(`up.sh`에 `JINDO_MULTI_JUICESHOP=1`). 안 넣으면 합친 overlay가
넣기 전과 바이트까지 같다(VAmPI·crAPI·NodeGoat 경로 그대로).

```bash
docker pull bkimminich/juice-shop:v15.0.0@sha256:fe8cecfec60f7856a02b52072c879b1baf73f5a97faafdeb12ed9e8eaccc0c3d   # 처음 한 번
CHAIN_SETUP_ONLY=1 CHAIN_TARGETS=juiceshop bash chain/real_multi3.sh <커밋> 65   # 설치만(등록·계정·선언 확인, 모델 키 없음)
```

- 이미지는 digest로 고정(`install/compose.rehearsal-juiceshop.yaml`, 수용시험과 같은 값). 앞단 `juiceshop.test`(합친 설치 172.31.253.60)·앱 .61, 대상 망은 내부 망.
- **리셋**: Juice Shop은 시작할 때마다 DB를 새로 채운다(가입 계정도 사라짐). 체인은 대상 회차 직전에 컨테이너를 새로 만들고
  (`install/reset-juiceshop.sh`) 계정을 다시 가입시킨다. 실패하면 대상 송신 0에서 멈춘다.
- **시험 계정**: `$JINDO_SECRETS/juiceshop-accounts.json`(0600, `juiceshop_a`·`juiceshop_b`의 email·password·security_answer). 없으면
  `install/prep_juiceshop.py`가 처음에 난수로 만든다. 가입은 화면 가입과 같은 두 요청(`POST /api/Users` → `POST /api/SecurityAnswers`),
  확인은 `install/juiceshop_js.py`(로그인 200·토큰 → 비밀번호, `GET /rest/2fa/status`·토큰의 email → 이메일, 토큰 role → `customer`).
  원본(B)의 계정이 든 이미지도 같은 파일·같은 확인 대본을 쓴다(§5-1).
- **선언**(`chain/juiceshop_declaration.py`, 대상 문서·라우트·실제 응답 기준 — 정답지는 안 봄): 신원 `GET /rest/2fa/status`(헤더 토큰으로
  사용자를 읽음, email) + 종류 `users` 하나(`GET /api/Users/{id}`, 소유자 칸 `data.email`, 소유자 전용 칸 `createdAt`·`lastLoginIp`, 조회 전용).
  거절되면 되돌려 넣지 않고 멈춘다. 넣은 뒤 `chain/juiceshop_shapes.py`가 계정 A·B·세션 없음으로 선언 경로를 한 번씩 읽어 모양만 본다
  (상태·Content-Type·소유자 칸 일치·소유자 전용 칸이 비었는지, 값 없음 → `juiceshop-shapes.json`). 어긋나면 `JUICESHOP_SHAPES_MISMATCH` 줄만 남기고 계속한다.
- **한계(감독 D-64)**: 장바구니(`/rest/basket/{id}`)·카드·주소·장바구니 항목·재활용 같은 자원은 응답의 소유자 칸이 숫자 `UserId`인데,
  헤더 토큰으로 그 숫자 id를 돌려주는 고정 신원 경로가 없다(`/rest/user/whoami`는 쿠키 토큰만 읽어 헤더 세션에선 빈 사용자). 신원 값은
  email 하나라 숫자 소유자 칸과 맞출 수 없어 선언에 넣지 않는다. 그래서 **E③ 확정 길은 `users` 종류뿐**이고, 장바구니 IDOR 등은 후보로만 센다
  (비교표 Juice Shop 행 각주). 준비 객체(주소·카드)도 만들지 않는다. 검증 전용 관리자 계정은 없다.
- 대상 범위는 `install/ui-plan.juiceshop.json`(`https://juiceshop.test:9443/`, 경로 `/`). 제외 경로는 계정·로그인 상태를 바꿔 회차가
  스스로 막히는 것들(비밀번호 바꾸기·재설정, 2FA 켜기·끄기, 데이터 지우기 요청)이고 근거는 그 파일 `_exclusions_note`.
- 비교 회차 DB 덤프는 SQLite 파일을 `docker cp`로 받는다(`chain/db_dump.py` — 켜면 DB가 새로 채워져 회차 상태가 지워지므로 켜지도 exec하지도 않는다).

## 3. 합성 회차

유료 회차는 dev 합성(기본·동시 두 회차)을 통과한 커밋에서만 돈다. 합성은 무료다(스크립트 모델, 모델 키·외부 송신 없음).
두 테스터(민준·동찬) 누구나 자기 PC에서 돌리고, 결과를 그 dev 커밋 코멘트에 남긴다(CONTRIBUTING 7번).

```bash
# 1) 기계마다 처음 한 번: 기준선 만들기(합성이 통과한 커밋 또는 지금 dev)
bash synth/dev_synth.sh --make-baseline <커밋>
# 2) dev 커밋마다: 기본 회차(기준선과 비교) + 동시 실행 회차
bash synth/dev_synth.sh <dev 커밋> | tee "$JINDO_RUNS/synth/dev_synth-<커밋 8자>.out"
```

- 끝 줄 `exit=0`이고 `pass ` 줄이 둘이면 통과다. 체인(`chain_e3flow.sh`)은 이 기록이 있으면 합성을 건너뛰고, 없으면 직접 돌린다.
- 준비(`synth/prepare_synth.sh`, 커밋마다 한 번, 이미 있으면 건너뜀):
  - 보호 입력 `$JINDO_SECRETS/synth/`(0600): 러너 서명 키(`e2-audit-keygen`), 경로 가림 키(32바이트), 비밀 env(합성 전용 무작위 관리자·DB 비밀번호, 모델 키 없음).
  - 작업 트리 `$JINDO_WORKTREES/synth-<커밋 12자>`(분리 HEAD). 합성 계획·러너 코드는 그 커밋 것을 쓴다.
  - 이미지(태그 `synth-<커밋 12자>`): 제품·탐색 브라우저·준비 fixture·계측기. 대상은 `abc2lab-practice-vampi:synth`(저장소 `deploy/eval/practice/vampi.Dockerfile`, 한 번만).
- 판정:
  - 기본 회차: 러너 `complete` + 제품 `completed` + 기준선과 비교(`synth/compare_runs.py`, 종료 0) 전부 SAME. 비교하는 칸은 러너 결과·목표 상태·구간 사유·전후 검사·E③ 확인값·E③ 상한·격리 행·E③ 흔적 수와 E② 저널·선언이다.
  - 판정은 그 호출이 새로 만든 회차 폴더 하나만 본다(같은 이름으로 다시 돌려도 이전 회차를 읽지 않는다).
  - 동시 회차: 그 커밋의 `scripts/eval/synthetic_concurrency_check.py` 종료 0.
  - 실패 회차만 진단 로그·Host 저널·컨테이너 로그 사본을 `$JINDO_RUNS/synth/vref/<이름>/keep/`에 남긴다(`synth/keep_wrapper.py`).
- 기준선은 합성 계획이나 제품 흐름을 일부러 바꾼 PR이 머지되면 새로 만든다. 새로 만들었으면 합성 코멘트에 적는다.
- 리눅스 PC는 `JINDO_HOST_LISTEN`을 그 PC의 호스트 리슨(예: `127.0.0.53:53`)으로 맞춘다. 기본값은 WSL DNS 리졸버(`10.255.255.254:53`)다. 비우면 허용 없음.
- 합성 중에는 다른 설치·회차가 떠 있으면 시작하지 않는다(`containers_running`).
- 합성 대본이 없는 옛 커밋을 다른 곳에서 합성했으면 `E3F_SYNTH_PASSED=<그 커밋>`을 주고 체인을 돌린다. 이 값은 `run-meta.json`에 "운영자 진술"로 남는다.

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
- 조건: 기본 Qwen4(PrimeIntellect fp8), 요청 800, 3600초, 회차 비용 상한 $4, 체인 상한 $10. 확인 회차는 `E3F_MODEL_ID`·`E3F_PROVIDER_SLUG`·`E3F_PROVIDER_NAME`으로 모델·제공자를 바꾼다(제공자 두 값은 함께 지정).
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
- 비교 회차는 최민준 PC에서만 돌린다(같은 기계에서 잰 숫자끼리만 비교한다). 다른 PC는 흐름 확인용(`CHAIN_PURPOSE=flowcheck`)과 dev 합성만 돌린다.
- 흐름 확인용에서 이행점검 계획이 알려진 한계로 거절될 때 기록만 하고 넘기려면 `CHAIN_FOLLOWUP_PLAN_UNAVAILABLE_OK=1`을 준다.
  - 넘어가는 사유는 `original_request_unavailable`·`class_not_supported`·`object_id_not_supported`뿐이다.
  - 다른 사유는 그대로 멈춘다.
- 시계 어긋남이 0.5초를 넘으면 시작하지 않는다. 흐름 확인용에서만, 사람이 이유를 적어 넘길 수 있다:
  `CHAIN_CLOCK_OVERRIDE_NOTE="<이유>"`(앞서 잰 값은 `CHAIN_CLOCK_PRIOR`). 잰 값·이유가 `run-meta.json`에 남는다(시계가 기준 안이라 넘길 필요가 없었어도 이유는 남는다, `override: false`). 비교 회차는 넘길 수 없다.

후속 검토의 첫 고르기(`chain/select_candidates.py`)는 정답지를 보지 않고 후보마다 정책 조회를 읽는다. 기본값은 `verification_ready`가 참인 후보만 id 오름차순으로 `e3/v1`에 보내며, 제품이 받은 요청만 대상마다 `SELECT_CAP`(기본 3)개까지 센다. 미준비 후보는 보내지 않고 `select.json`의 `summary.readiness`에 상태·대기 사유별 수로 남긴다. 이전처럼 준비된 후보 뒤에 미준비 후보도 id 순으로 보내려면 `SELECT_INCLUDE_UNREADY=1`을 준다. 선언 정책 답 단계는 후보 목록과 정책 상태를 다시 조회하므로, 첫 고르기에서 미준비 후보의 요청 기록이 없어도 답할 조건을 검사한다.

### 5-0. 정책 질문 대본 답 — 선언 있는 대상의 '인증 없이 열림'

결정안 `docs/unauthenticated-owner-data-decision.md` §6의 러너 몫이다.
- 12/10(최민준): 비교 회차는 답하지 않고 crAPI 흐름 확인용에서만 켰다.
- D2(감독 D-29, 12/11): 비교 회차에서도 켠다. 기본이 켬(`CHAIN_ANSWER_DECLARED_POLICY` 기본 1)이고, 끄려면 0을 준다.
  선언이 활성인 대상 전부(VAmPI·crAPI)에 쓴다. 조건·답은 12/10 그대로다. 기능 수준 질문·선언 없는 대상(NodeGoat)에는 답하지 않는다.

```bash
bash chain/chain_e3flow.sh <커밋>                                 # 비교 회차, 대본 답 켬(기본)
CHAIN_ANSWER_DECLARED_POLICY=0 bash chain/chain_e3flow.sh <커밋>  # 대본 답 끔(12/10 이전 비교 회차와 같은 조건)
```

- 합성·그 밖 목적에서는 `run_meta.py`가 대본 답 표시를 받지 않는다(멈춤).
- 설치 준비가 끝나면(회차 전) 대상마다 `chain/declaration_dump.py <계획의 대상 URL>`로 제품 선언 API에서 저장된 선언을 읽어
  `<결과 폴더>/<대상>-declaration-api.out`에 둔다(값 없는 구조: 종류·공유 방식·조회 칸 이름). 활성 선언이면 종료 0, 선언 없음·무효면 3,
  대상을 못 찾거나 API가 실패하면 9다. 체인 기록에 `declaration_dump <대상> rc=` 줄이 남는다.
  대상은 등록 목록에서 origin이 계획의 대상 URL과 스킴·호스트·포트까지 같은 것 하나만 고른다(`chain/target_origin.py`, 기본 포트는 생략과 같게 봄).
  이름이 비슷한 다른 호스트나 같은 호스트의 다른 포트·스킴 대상은 고르지 않고, 맞는 것이 없거나 둘 이상이면 9다.
- 종료 0인 대상만 후속 검토의 첫 고르기 뒤 `chain/declared_policy_answer.py`가 돈다(나머지는 `declared_policy_answer <대상> skipped` 줄만).
  답하는 건 다음이 다 맞는 후보뿐이다.
  - 정책 상태가 `policy_needed`, 객체 수준, 대기 사유에 `anonymous_open_policy_needed`(제품이 '인증 없이 열림'으로 정책 질문을 다시 엶), 관찰 메서드 GET.
  - 관찰 경로가 그 대상의 선언(`<대상>-declaration-api.out`)의 종류 **하나에만** 맞고, 그 종류의 공유 방식이 `owner_only`.
- 답은 선언과 같은 `owner_only` 하나다. 메모에 "러너 대본 답"이라고 적는다. 그 후보를 다시 고른다(새 요청 키 `rh-e3a-<작업>-<후보>`). 한 회차 상한은 `DECLARED_POLICY_ANSWER_CAP`(기본 3)이다.
- 다음이면 종료 9다. 체인은 자료를 받은 뒤 멈춘다(설치는 둔다).
  - 첫 고르기(`select_candidates.py`)가 0으로 안 끝남(`--select-rc`). 이때는 제품 API를 하나도 부르지 않는다. 한 번에 후속 검토 하나만 연다는 조건을 지키려는 것이다.
  - 답이 거절되거나 저장된 답이 다름.
  - 다시 고르기가 거절됨.
  - 다시 고른 검토가 `completed`로 안 끝남(정책 대기로 돌아옴·실패·시한 초과). 미완료 검토로 이행점검에 넘어가지 않게 한다.
- 결과는 `review<N>-<대상>/declared-policy-answers.json`에 남는다: 후보별 사유·답·다시 고른 판정. 요약에는 `answered_ids`·`confirmed_after_script_answer`(대본이 답한 정책으로 난 확정, 결정안 §6대로 따로 센다)가 있다. 값(경로·digest)은 표준 출력에 안 찍는다.
- 다시 고른 검토는 후보 폴더 `candidate-<N>-answered`(첫 검토가 이미 있을 때)에 받는다.
- 확정 근거 검사(`chain/crapi_confirm_check.py`)는 crAPI면 확정 전부, 그 밖 대상(VAmPI)은 대본이 답한 후보의 확정만 본다.
  그 밖 대상의 표식 방식 확정은 이 검사의 표식 규칙(정비 보고서 전용)에 안 맞아 넣지 않는다. 선언은 crAPI면 `crapi-declaration.out`, 그 밖은 `<대상>-declaration-api.out`이다.
  판정 행에 `object_anonymous_owner_data_exposed`가 있는 확정에만 인증 없이 열림 규칙을 쓴다. 규칙은 읽기 기반 a~e·g에 다음 둘을 더한다.
  - f': 익명 읽기 2xx·본문 끝까지·계정 없음, 소유자 칸 = 소유 신원, 데이터 = 소유·교차와 같음, 데이터 있음·되돌림 아님.
  - h: 대본이 답한 후보.
- `run-meta.json`에 `declared_policy_answer: true`, `PURPOSE.txt`에 대본 답 회차라는 줄이 남는다.
- `run-meta.json`의 `declaration_in_model_input: false`·`declaration_use: "e3_verification_only"`: O 모델은 선언을 보지 않고, 선언은 E③ 후속 검토에만 쓰인다(평가 프로토콜 §2 '선언된 차이').
- 원본(B) 쪽 짝: `B_DECLARED_POLICY=on bash b/prepare.sh …`면 B 작업 글 끝에 같은 선언의 소유자 전용 조회 틀 문장이 붙는다(§6 원본, 기본 off).

### 5-0-2. 검증 전용 특권 계정 — 기능 수준 후보의 관리자 쪽 계정(D3)

기능 수준 후보의 후속 검토는 관리자 역할로 진술된 계정이 있어야 연다(제품 대기 사유 `admin_account_missing`). D3(감독 D-26·D-31)부터
체인이 계획(`install/ui-plan.<대상>.json`)의 `verification_admin` 칸대로 특권 계정 하나를 준비하고 제품에 **검증 전용**으로 진술한다
(`chain/verification_admin.py`, 기본 켬 `CHAIN_VERIFICATION_ADMIN=1`, 0이면 넣지 않음).

- 검증 전용 계정은 모델이 받는 실행(최초 회차·선택 후보 모델 검증)에 실리지 않고, 모델 없는 프로그램 실행(후속 검토·이행점검)에만 결속된다
  (계약 `multi-account-authorization.md` §2-2). 그래서 O 모델 입력은 그대로다.
- 대상별(감독 D-31·D-34):
  - VAmPI(계획 `when: after_initial`): **최초 회차가 끝난 뒤·후보 고르기 전에** 컨테이너 안 가입으로 관리자 사용자를 새로 만든다(긴 무작위 비밀번호,
    가입 본문에 계획의 `extra_body`, 목록 응답에서 관리자 칸 확인). 회차 전에 만들면 모델이 대상 응답(사용자 목록·디버그 목록)으로 그 사용자를
    볼 수 있고 원본(B) 대상과 사용자 목록이 달라진다(#1319 리뷰). 제품은 후속 검토를 시작할 때 계정을 다시 골라 결속하므로(`loadProgram`)
    회차 뒤 진술도 후속 검토에 들어간다.
  - crAPI(계획 `when: before_initial`): 시드 정비사 계정(§1 'crAPI 검증 전용 특권 계정')을 회차 전에 제품 역할 `admin`으로 진술한다(정비사 기능
    `/workshop/api/mechanic/…`의 특권 쪽). 시드라 원본·우리 대상에 똑같이 있고 대상 상태를 바꾸지 않는다.
  - NodeGoat는 칸이 없다(선언이 없어 넣어도 `declaration_missing`에서 멈춘다).
- 진술 순서: 계정 → 검증 전용 → 자격 → 역할. 끝에 목록을 다시 읽어 이 계정이 자격 있음·검증 전용·그 역할이고, 모델 실행에 실릴 계정이
  계획의 시험 계정과 정확히 같은지 본다. 회차 전 진술이 어긋나면 유료 회차 전에 멈춘다(`verification_admin_failed`, 종료 3).
  회차 뒤 생성이 어긋나면 회차는 이미 끝났으니 멈추지 않고 `verification-admin-<대상>-failed.json`을 남긴 채 특권 계정 없이 후속 검토로 간다(감독 D-35).
  체인 출력에 `VERIFICATION_ADMIN_SKIPPED <대상> rc=…` 줄이 남으니, 회차가 끝나면 이 줄이 있는지 보고 감독에 알린다.
- 새로 만든 자격(VAmPI)은 로그인 파일에 `검증 전용 계정 …` 줄로 남는다(시험 계정 줄과 머리말이 달라 시험 계정을 읽는 대본은 안 읽는다).
- `run-meta.json`의 `verification_only_accounts`: 대상·라벨·제품 역할·대상 쪽 역할(예: `mechanic` → `admin`)·진술 시점(`declared`)·`model_input: false`.
  B에는 E③가 없어 이 계정이 없다(평가 프로토콜 §2 '선언된 차이').
- 후속 검토마다 `review<N>-<대상>/function-stops.jsonl`(`chain/check/function_stops.py`)에 기능 수준 후보가 어디서 멈췄는지 남는다:
  `ready`·`policy_only`(정책 질문만)·`policy_and_other`·`other_only`·`no_reason`, 대기 사유별 수, `admin_account_missing` 수, 실행·확정 수.
  D2는 기능 수준 정책 질문에 답하지 않으므로(감독 D-29), 계정만 넣으면 `admin_account_missing`이 빠지고 `policy_only`로 옮겨 가는 것이 기대 모양이다.

### 5-0-1. B2 재현 층(llm/v2) 세션 — 선택 검증 대기 후보

선택 검증 회차가 끝나 설치가 떠 있을 때 손으로 한 번 돌린다(체인 단계에는 아직 안 붙였다). 모델 호출이 생긴다(세션당 최대 6번, 대상마다 최대 3세션).
제품 기본은 꺼짐이라 설치 때 api 컨테이너 환경에 `JINDO_SELECTED_VERIFY_SESSION: '1'`을 넣어야 한다(커밋된 compose는 그대로 두고 overlay 하나로).
꺼져 있으면 세션 요청이 409 `candidate_session_disabled`로 거절되고 사유별 집계에 남는다.

```bash
LOGIN_TXT=$JINDO_STATE/private/login.txt python3 -I chain/session_candidates.py <작업> <결과 폴더>/sessions-<대상>
```

- 고르기는 기계 규칙이고 정답지를 안 본다. 원본 작업 조치 목록의 후보를 id 오름차순으로 보고, 이력 조회의 `automatic.reason`이 `selected_verification_required`인 후보에만 `llm/v2`를 보낸다.
  새 요청의 2xx 응답 또는 이력에 기록된 세션만 세서 대상마다 `SESSION_CAP`(기본·최대 3)개다. 명시적 거절은 사유(`error`)별로 센다(`refused_by_reason`).
  같은 요청 키의 세션이 이력에 있으면 새 생성 요청 없이 그 세션을 이어서 본다. 이력이 잘려 기존 세션을 확인할 수 없으면 멈춘다.
  - 접근통제 후보는 e3/v1 쪽이라 409다.
  - 계정이 붙은 원본은 생성에서 거절되지 않는다(계정 검사는 계획·승인 처리에만 있다). 2xx로 열리고 분석 모델을 한 번 부른 뒤
    `completed`·`insufficient`·사유 `candidate_account_verification_unavailable`로 끝난다. 이렇게 끝난 세션(승인 라운드 0)은
    `SESSION_CAP`에 세지 않고 `blocked_by_reason`에 따로 센다. 모델 권고 집계(`verdicts`)에도 넣지 않는다. 사용량(`usage_total`)에는 그 모델 호출을 센다.
    모델 호출이 한 번씩 들어서 이런 세션 수에 따로 상한 `SESSION_BLOCKED_CAP`(기본 10)을 둔다. 닿으면 그 대상은 멈추고 `blocked_cap_hit`가 참이다(이상이 아니라 정상 종료, 종료 0).
  - 그 밖 대기 사유는 `not_selected_by_reason`에 들어간다.
- 세션은 하나씩 끝까지 본다. 분석 준비(새 검토)마다 다음을 따른다.
  - `plan_round`: 라운드 계획 → 승인을 되풀이한다. `SESSION_MAX_ROUNDS`(기본 3, 제품 `JINDO_SELECTED_VERIFY_MAX_ROUNDS`와 같게)번 승인한 뒤 또 물으면 취소한다(`round_guard`).
  - `await_operator`(업무 질문): 답을 꾸미지 않고 취소한다(`operator_question`, 운영자 질문에서 멈춤).
  - 계획 거절(예산 등): 사유를 적고 취소한다.
- 끝나면 `latest.verdict`와 `session.final_verdict` 요약, 사용량(`usage`)을 남긴다. `model_supported`·`model_refuted`는 모델 권고 표시다. E③ 확정이 아니다.
- 한 번 기다리는 시한은 `SESSION_WAIT_SECONDS`(기본 900)다. 송신 전 상태에서 넘기면 닫고 다음 후보로 간다. 송신 단계(승인 뒤)에서 넘기면 결과 불명일 수 있어 더 열지 않는다.
  생성 응답이 불명확하거나 취소 완료를 확인하지 못해도 더 열지 않는다. 이상(목록 못 읽음·시한 초과·예상 밖 거절)이 하나라도 있으면 종료 9다.
- 결과: `<폴더>/sessions.json`(후보별 행·요약)과 단계별 원래 응답(0600)이다. 표준 출력과 요약에는 값(경로·질의·digest·응답 원문·토큰 수)을 안 찍는다. 토큰 수는 보호된 원래 응답에만 남는다.

## 5-1. 원본(B) 회차 — 원본 대 우리 비교

원본 ARTEX(B)를 같은 대상·같은 모델로 한 번 돌려 우리 쪽(체인) 숫자와 나란히 본다. 공식 회차 절차(`docs/evaluation/official-run.md` 4절)를
세 대상용으로 고친 것이다. 목적은 `wiring_check`(확인용 회차, 공식 채점에 섞이지 않음)이고, 화면 관찰은 없다.

준비물(저장소 밖):
- `$JINDO_SECRETS/b-accounts/vampi.json`·`crapi.json`(0600): `{라벨: {아이디 칸, "password"}}`(VAmPI는 `username`, crAPI는 `email`에 `name`·`number`).
  NodeGoat는 1절의 `nodegoat-accounts.json`을 그대로 쓴다. 칸 이름은 `b/targets.json`. 값은 설정 파일(0600)에만 들어가고 출력되지 않는다.
- `$JINDO_SECRETS/eval/vocabulary.json`: 평가자가 검토한 분류 매핑(공식 절차의 `findings.vocabulary_path`). 다른 곳이면 `JINDO_B_VOCABULARY`.
- 대상 이미지(`b/images.json`): 계정이 미리 든 VAmPI 이미지와 계정·A 차량·정비 보고서를 넣은 crAPI 이미지는 0)의 `b/target_images.sh`로
  만든다(12/6·12/8 손작업을 옮김, 만드는 법 `b/image_build.json`). 이미지가 없으면 `prepare.sh`가 `target_image_missing`으로 멈춘다.
  crAPI 계정 파일에는 가입에 쓰는 `name`·`number`도 있어야 하고, 서명 키 폴더 `$JINDO_CRAPI_KEYS`(1절)를 identity 이미지에 넣는다.
- Juice Shop(감독 D-62·D-64): 원본 러너에는 회차 전 계정 준비 단계가 없고 Juice Shop은 시작마다 DB를 다시 채우므로, 고정 이미지의
  `data/static/users.yml`(시작 때 읽는 사용자 목록) 끝에 시험 계정 둘을 덧붙여 구운 파생 이미지를 쓴다(`b/target_images.sh juiceshop`).
  원래 파일은 실행하지 않은 컨테이너에서 꺼내고(내용 출력 없음, 원래 항목과 이메일·키가 겹치면 멈춤), 자격은 O와 같은
  `$JINDO_SECRETS/juiceshop-accounts.json`, 역할 `customer`, `lastLoginIp`는 가입 계정과 같은 `0.0.0.0`. 구운 뒤 망 없이 띄워 O와 같은
  확인 대본으로 로그인·이메일·역할을 보고, 이미지 라벨 `jindo.juiceshop.accounts`에 계정 지문(이메일·역할·비밀번호를 묶은 sha256)을 남긴다.
  O(가입 API)와 B(구움)는 만드는 길이 달라서 `prepare.sh`와 `run.sh`(회차 직전)가 `b/juiceshop_accounts_match.py`로 그 지문이 지금 자격 파일과
  같은지 본다 — 일치 여부만 남기고(`<대상 폴더>/accounts-match.json`), 어긋나면 멈춘다(`--rebuild`로 다시 구움).
  정답지 폴더는 `b/targets.json`의 `gt_dir`(Juice Shop `juice-shop-v15`, 그 밖 대상 이름) — 채점에만 쓴다.
- `prepare.sh`는 고른 대상이 쓰는 이미지만 있는지 본다(`b/needed_images.py`) — Juice Shop 이미지를 아직 안 만든 기계에서도 VAmPI·crAPI만 준비할 수 있다.

```bash
# 0) 대상 이미지(모델 호출 없음, Docker 빌드·컨테이너 있음 — 측정 구간이 아닐 때, 다른 세션에 Docker 사용을 알리고). 이미 있으면 건너뜀(--rebuild)
bash b/target_images.sh vampi            # 기준 이미지를 망 없이 띄워 계정 둘 가입 → commit → 다시 띄워 로그인 확인
bash b/target_images.sh crapi            # 환경 이미지(리허설 overlay에만 있는 내부 자격·서명 키) → 내부 망 스택에서 계정·A 차량·보고서
                                         # → DB 덤프 이미지 → 레포 overlay 환경으로 다시 띄워 로그인·A 차량 확인. 기록 $JINDO_RUNS/b/target-images/
bash b/target_images.sh juiceshop        # users.yml에 계정 둘 덧붙여 구움 → 망 없이 띄워 로그인·이메일·역할·라벨 지문 확인
# 1) 준비(모델 호출 없음, Docker 빌드 있음 — 측정 구간이 아닐 때): 이미지 빌드·도구 면·키·대상별 runner.json·선언
bash b/prepare.sh <커밋>                 # 결과 $JINDO_RUNS/b/b-<날짜>/, 같은 날 두 번째면 B_DATE=<YYYYMMDD>
DRY=1 bash b/run.sh vampi                # 모의 진행(모델 호출 없음)
# 2) 회차(유료, 사용자 지시 뒤에만): 시계 70초 0.5초 안 · 키 한도 · 다른 컨테이너 없음을 보고 시작. 사용 상한 B_USAGE_CAP_USD(기본 4)
bash b/run.sh <vampi|crapi|nodegoat|juiceshop>
# 3) 뒤처리(회차 파일만 읽음): B 후보 → 정답 비교 → 엔드포인트 집계 → 요청 지표. 한 단계라도 실패하면 멈추고 산출물을 지운다(다 끝나면 b-after.ok)
bash b/after.sh <vampi|crapi|nodegoat|juiceshop>
```

- 비교할 회차는 전부 같은 커밋이어야 한다. 체인을 돌린 커밋으로 `prepare.sh`를 다시 돌린다.
- 모델은 공식 프로파일 사본에서 식별자만 바꾼다(`B_MODEL`, 기본 Qwen4). 제공자·샘플링은 프로파일 그대로다. 저장소의 공식 프로파일은 그대로 둔다.
- 상한은 요청 800·3600초(`B_REQUESTS`·`B_SECONDS`)로, 제품 실제 회차와 같게 둔다.
- 선언 정책 문장(`B_DECLARED_POLICY=on`, 기본 off — D2·감독 D-29, D 회차에서만 켠다): O 체인이 제품에 넣는 E③ 선언과 같은 출처
  (`install/ui-plan.vampi.json`의 선언, `chain/crapi_declaration.py`의 full 모양)에서 소유자 전용 종류의 조회 틀을 뽑아 계정 문장 뒤에
  영어 한 문장으로 붙인다(`b/declared_policy.py`). 선언 없는 NodeGoat는 안 붙는다. 대상 폴더 `declared-policy.json`에 켰는지·붙였는지·조회 틀이
  남고, `run.sh`가 붙인 회차만 `run-meta.json`에 `declared_policy_in_task: true`·`declaration_in_model_input: true`로 적는다.
  O 모델은 선언을 보지 않는다(선언은 E③ 확인에만). 이 비대칭은 평가 프로토콜 §2 '선언된 차이'에 있다.
- 멈추기: `run.sh`에 Ctrl-C 또는 SIGINT·SIGTERM(PID로). 진행 중 회차는 러너가 정리해 시도로 세고, 다음 회차는 시작하지 않는다.
  두 번째 Ctrl-C는 곧바로 세션을 멈춘다.

## 6. 결과 폴더에 남는 것

모든 결과 폴더에 `run-meta.json`이 생긴다.

- 빌드 커밋
- 대본 커밋과, 커밋 안 한 대본 변경이 있었는지
- 기계 이름
- 돌린 사람(`git config user.name`, 없으면 OS 사용자)
- 시작 시각
- 목적
- 시작 전 검사 결과: 메모리·디스크를 어느 방식(`wsl_powershell_*` / `linux_*`)으로 읽었는지 포함
- 우리(O) 이미지에만 있는 자원(`o_only_resources`): 원본(B) 이미지에는 없는 자원을 빌드 커밋의 제품 `deploy/product/Dockerfile`에서 읽어 적는다.
  - 지금은 공개 JWT 서명 비밀 목록 하나다(`jwt_public_secret_list@<출처 고정 커밋 앞 8자>`).
  - Dockerfile의 한 명령(줄 이음 포함) 안에서 다음이 다 맞을 때만 목록에 넣는다.
    - 고정 출처 커밋에서 `jwt.secrets.list`를 `curl -o`(`--output`, wget `-O`)로 받은 경로가 있다.
    - 그 경로가 고정 해시와 짝지어 `sha256sum -c`로 검사된다. 같은 명령에 다른 파일(LICENSE 등)의 해시만 있으면 맞지 않는다.
    - 그 경로가 `/usr/share/jindo/wordlists/jwt-secrets.txt`로 놓인다. 같은 명령의 `dir=…` 같은 대입은 펼쳐서 비교한다.
  - Dockerfile이 그 목록을 말하는데 셋 중 하나라도 빠지면, 목록을 비우고 `o_only_resources_unverified`에 적는다.
  - `e2sandbox/reference_lists.go`는 격리 쪽 경로 상수일 뿐이라 이미지에 목록을 넣지 않는다. 그래서 근거 칸에만 남긴다.
  - 근거는 `o_only_resources_evidence`에 남는다. 빌드 커밋을 못 읽으면 시작하지 않는다.
  - 원본(B) 회차는 `b/run.sh`가 세션 폴더에 `run-meta.json`을 쓴다. `side`는 `B`이고, 목록은 짝인 O 커밋 기준이다. `o_only_resources_in_run: false`라서 B 쪽엔 없다는 게 보인다.

결과 폴더에는 대상 응답과 모델 기록이 들어 있다. 저장소에 올리지 않는다.

## 7. 대본 시험

네트워크·Docker·모델 호출 없이 돈다. 대본을 고치면 같이 돌린다.

```bash
bash tests/test_paths.sh        # 결과·비밀 경로가 저장소 안이면 거절(상대 경로·링크·하위 경로 덮어쓰기)
bash tests/test_run_checks.sh   # 역할 진술·키 한도 검사가 실패·빈 값·모르는 값에서 멈추는지
bash tests/test_clock_gate.sh   # 시계 검사 통과·넘김·멈춤과 기록 줄이 늘 JSON인지(넘김 이유에 따옴표·역슬래시·줄바꿈)
bash tests/test_synth_config.sh  # 합성 설정 틀이 다 채워지고 저장소 사전검사를 지나는지
bash tests/test_synth_compare.sh # 합성 비교기가 판정 칸이 하나라도 다르면 DIFF(1), 오류면 2인지, e3-traces v1·v2를 섞을 때 v1 키에만 다섯째 칸을 맞추는지
bash tests/test_crapi_confirm_check.sh # crAPI 확정 검사: 표식 방식·읽기 기반(a~g)·인증 없이 열림(a~e·f'·g·h) 규칙, 조건 하나만 깨져도 의심(13)
python3 -I -B tests/select_candidates_test.py # 첫 고르기(가짜 제품 API): 준비 후보만·id 순·상한, 미준비 사유 집계, 예전 동작 설정, 출력에 값 없음
python3 -I -B tests/declared_policy_answer_test.py # 정책 질문 대본 답(가짜 제품 API): 답하는 조건 하나씩·선언 종류 맞춤 0/1/2·상한·거절·시한 초과면 9·출력에 값 없음, 선언 API 읽기(활성 0·없음/무효 3·대상 0/2개·API 실패 9·값 없음)와 그 출력으로 답하기
python3 -I -B tests/verification_admin_test.py # 검증 전용 특권 계정(가짜 제품 API·가짜 docker exec): 계획 칸 검사, 컨테이너 가입·비밀 파일 두 길, 진술 순서, 목록 닫힌 쪽 확인(모델 실행 계정이 시험 계정과 같음), 단계마다 멈춤, 값 없음
python3 -I -B tests/function_stops_test.py # 기능 수준 후보 멈춤 자리(가짜 후속 검토 폴더): 분류 다섯·실행·확정 수, 경로 값 없음, 정책 조회 폴더 없으면 2
python3 -I -B tests/session_candidates_test.py # B2 재현 층 세션(가짜 제품 API): 선택 검증 대기 후보만·id 순서·받은 것만 상한·거절 사유별 집계, 계정 붙은 원본(2xx → completed·insufficient)은 상한에서 빼고 따로 둔 상한에 닿으면 멈춤, 계획·승인 반복, 업무 질문·라운드 상한·계획 거절이면 취소, 시한 초과(송신 전이면 닫고 넘어감·송신 단계면 멈춤), 출력에 값 없음
bash tests/test_b_config.sh      # 원본(B) 설정이 세 대상 모두 서고 계정 값이 출력되지 않는지, 입력이 모자라면 멈추는지, 모의 진행, 선언 정책 문장(기본 off·on이면 출처 선언과 같은 조회 틀·NodeGoat 없음·작업 생성 검사 통과)
bash tests/test_b_after.sh       # 원본(B) 뒤처리가 한 단계라도 실패하면 곧바로 멈추고 앞선 산출물을 남기지 않는지, 정답지 폴더가 대상 설정 gt_dir(Juice Shop juice-shop-v15)인지
bash tests/test_b_target_images.sh # 원본(B) 대상 이미지 대본(가짜 docker): 실패하면 태그·DB 이미지가 안 남고 스택을 내리는지, 구울 환경·내부 망, 값이 안 나오는지
bash tests/test_b_juiceshop.sh     # Juice Shop 계정(가짜 docker): B 파생 이미지(원래 목록 그대로 + 계정 둘·겹치면 멈춤·확인·라벨 지문, 실패면 태그 지움), O·B 계정 일치(바뀌면 1), 고른 대상 이미지만 검사, O 가입 대본(자격 파일 0600·실패면 1), 확인 판정, 값 출력 없음
bash tests/test_crapi_coupon.sh  # crAPI 쿠폰 시드 점검(가짜 crAPI·가짜 exec): 시드 200·같은 코드일 때만 통과, 임의 코드는 판정에 안 씀, 자격·토큰 안 나옴
bash tests/test_subnet_overlap.sh  # 설치 전 서브넷 겹침 검사(가짜 docker): 겹치면 3·못 읽으면 2로 멈추는지, 같은 설치 망은 통과, docker는 읽기 명령만
bash tests/test_run_meta.sh  # run-meta의 O만 가진 자원(가짜 저장소): Dockerfile 한 명령에서 받은 목록 경로가 고정 해시 sha256 -c 검사·설치 경로로 이어질 때만 목록(LICENSE만 검사 등은 unverified), 경로 상수 파일만이면 빈 목록, 못 읽는 커밋·잘못된 --side·합성 회차나 B의 대본 답·O의 작업 글 문장 표시면 멈춤, B는 in_run false, 선언이 모델 입력에 드는지(O 늘 아님, B는 문장 켠 회차만), 검증 전용 계정(대상마다 하나·네 칸·B면 멈춤)
bash tests/test_multi_overlay.sh  # 합친 overlay: Juice Shop을 끄면 juiceshop이 한 글자도 없고 끈 값끼리 바이트가 같음, 켜면 앞단 .60·앱 .61·이름 풀이·digest 이미지만 늘고 나머지 서비스 그대로
bash tests/test_db_dump.sh  # 비교 회차 DB 덤프(가짜 docker·가짜 DB 도구): 서비스·DB별 파일·권한·크기, 실패면 내리지 않음, 비밀·DB 값이 덤프 밖에 안 나옴, 멈춘 DB는 켜서 뜨고 다시 멈춤
```

## 8. 같이 쓰는 기계에서

- 체인이 도는 동안 `$JINDO_RUNS/MEASURING` 파일이 있다.
- 그 사이 같은 기계의 다른 사람은 Docker·빌드·무거운 시험을 쉰다.
- 회차 컨테이너에 `docker exec`·`inspect`·`logs`를 하지 않는다(회차 경계 기록이 무효가 된다).

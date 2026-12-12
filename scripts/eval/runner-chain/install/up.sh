#!/bin/bash
# 화면 리허설: 최종 dev로 제품과 VAmPI를 띄우고 그대로 둔다(사용자가 끝났다고 할 때까지, 내리기는 down.sh).
# 사용: up.sh <git ref, 보통 origin/dev>   (REHEARSAL_COST_CAP_USD: 제품 모델 승인 비용 상한, 기본 5)
# 미리 넣는 것: 모델 키(제품 모델 키 API), VAmPI 안의 시험 사용자 둘(대상 쪽 준비). 넣지 않는 것: 대상 등록·승인·정책 선언·
# 제품 시험 계정·점검 시작(사용자가 화면으로 함). 값은 private/login.txt(0600)에만 둔다. 출력은 상태·주소·파일 위치뿐이다.
set -euo pipefail
REF=${1:?ref}
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/paths.sh"
I=$JINDO_HOME/install; R=$JINDO_STATE; REPO=$JINDO_REPO
mkdir -p -m 700 "$R" "$JINDO_WORKTREES"
git -C "$REPO" fetch -q origin
SHA=$(git -C "$REPO" rev-parse "$REF^{commit}")
WT=$JINDO_WORKTREES/rehearsal-${SHA:0:12}
[ -d "$WT" ] || git -C "$REPO" worktree add -q --detach "$WT" "$SHA"
umask 077
# REHEARSAL_TARGET(11/26): vampi(기본, 레포 overlay) 또는 nodegoat(리허설 overlay compose.rehearsal-nodegoat.yaml, 이미지 미리 고정 빌드).
TARGET=${REHEARSAL_TARGET:-vampi}
# Juice Shop 이미지는 digest 고정(compose.rehearsal-juiceshop.yaml과 같은 값). 설치 중에 내려받지 않게 미리 받아 둬야 한다
# (docker pull은 측정 구간 밖에서 사람이 한다 — README 'Juice Shop').
JUICESHOP_IMAGE=bkimminich/juice-shop@sha256:fe8cecfec60f7856a02b52072c879b1baf73f5a97faafdeb12ed9e8eaccc0c3d
juiceshop_image_ok() { docker image inspect "$JUICESHOP_IMAGE" >/dev/null 2>&1 || { echo "Juice Shop 이미지 없음(digest 고정, 먼저 docker pull)"; return 1; }; }
case "$TARGET" in
  vampi) TARGET_OVERLAY="$WT/deploy/product/compose.practice-vampi.yaml" ;;
  nodegoat) TARGET_OVERLAY="$I/compose.rehearsal-nodegoat.yaml"
            docker image inspect abc2lab-practice-nodegoat:c5cb68a7084e >/dev/null 2>&1 || { echo "NodeGoat 이미지 없음"; exit 2; } ;;
  crapi) TARGET_OVERLAY="$I/compose.rehearsal-crapi.yaml"   # 11/27: crAPI v1.1.6(latest 2025-09-22 digest 고정, chatbot 뺌)
         for img in crapi-identity crapi-community crapi-workshop crapi-web mailhog gateway-service; do
           docker image inspect "abc2lab-practice-crapi-$img:20250922" >/dev/null 2>&1 || { echo "crAPI 이미지 없음: $img"; exit 2; }
         done ;;
  multi) TARGET_OVERLAY="$R/compose.rehearsal-multi.yaml"   # 11/30: 설치 하나에 NodeGoat·crAPI·VAmPI(앞단·앱 주소를 나눈 합친 overlay)
         docker image inspect abc2lab-practice-nodegoat:c5cb68a7084e >/dev/null 2>&1 || { echo "NodeGoat 이미지 없음"; exit 2; }
         for img in crapi-identity crapi-community crapi-workshop crapi-web mailhog gateway-service; do
           docker image inspect "abc2lab-practice-crapi-$img:20250922" >/dev/null 2>&1 || { echo "crAPI 이미지 없음: $img"; exit 2; }
         done
         # 감독 D-62: JINDO_MULTI_JUICESHOP=1이면 Juice Shop도 같은 설치에 넣는다(켜지 않으면 overlay가 넣기 전과 같다).
         [ "${JINDO_MULTI_JUICESHOP:-0}" = 1 ] && { juiceshop_image_ok || exit 2; }
         python3 -I "$I/make_multi_overlay.py" "$WT" "$TARGET_OVERLAY" > /dev/null || { echo "합친 overlay 만들기 실패"; exit 2; } ;;
  juiceshop) TARGET_OVERLAY="$I/compose.rehearsal-juiceshop.yaml"   # 감독 D-62: Juice Shop v15.0.0 하나(화면 리허설용)
             juiceshop_image_ok || exit 2 ;;
  *) echo "REHEARSAL_TARGET는 vampi·nodegoat·crapi·juiceshop·multi"; exit 2 ;;
esac
printf 'SHA=%s\nWT=%s\nTARGET=%s\nexport PRODUCT_SOURCE_SHA=%s PRODUCT_TAG=rh-%s TARGET_OVERLAY=%s\n' "$SHA" "$WT" "$TARGET" "$SHA" "${SHA:0:12}" "$TARGET_OVERLAY" > "$R/current.env"
[ "$TARGET" = multi ] && [ "${JINDO_MULTI_JUICESHOP:-0}" = 1 ] && echo "MULTI_JUICESHOP=1" >> "$R/current.env"
[ "${REHEARSAL_LEARNED:-0}" = 1 ] && echo "LEARNED=1" >> "$R/current.env"
[ -n "${REHEARSAL_EXTRA_OVERLAY:-}" ] && echo "export EXTRA_OVERLAY=$REHEARSAL_EXTRA_OVERLAY" >> "$R/current.env"   # 11/28 #987 CSRF 합성
. "$I/env.sh"
[ "$(docker ps -q | wc -l)" = 0 ] || { echo "실행 중 컨테이너가 있음 — 시작 안 함"; exit 2; }
[ -e "$PRIV" ] && { echo "private/가 남아 있음(down.sh 먼저)"; exit 2; }
mkdir -m 700 "$PRIV" "$PRIV/explore"
# 보호 입력: 설치 입력(새 관리자 비밀번호·새 승인 ID), postgres 비밀번호, 탐색 경계 CA·경로 가림 키
python3 -I - "$WT" "$PRIV" "${REHEARSAL_COST_CAP_USD:-5}" "${REHEARSAL_MODEL:-external}" "${REHEARSAL_RUN_SECONDS:-}" "${REHEARSAL_PROVIDER_ROUTING:-pinned4}" "${REHEARSAL_PRICE_CAPS:-}" "${REHEARSAL_LLM_RECORDS:-0}" "${REHEARSAL_TARGET_MAX_REQUESTS:-}" <<'PY'
import datetime, json, os, secrets, sys
wt, priv, cap, model_mode, run_seconds, routing, price_caps = sys.argv[1], sys.argv[2], float(sys.argv[3]), sys.argv[4], sys.argv[5], sys.argv[6], sys.argv[7]
llm_records = sys.argv[8] == "1"   # 11/30 REHEARSAL_LLM_RECORDS=1: 설치 입력 llm_records.enabled(⑥-2c #1010 뒤 제품은 설치 입력으로만 켬)
base = json.load(open(os.path.join(os.environ["JINDO_HOME"], "config", "install-template.json")))   # 같은 제품 compose 기본 주소의 설치 입력 v2 모양
workflow = json.load(open(os.path.join(wt, "deploy/product/workflow-defaults.json")))
workflow["allow_reversible_writes"] = True   # E③ 생성 요청(VAmPI 책 만들기)이 쓰기라서
base["target_policy"]["workflow"] = workflow
# 사용자 11/23: 리허설은 아이디·비밀번호가 중요하지 않아 고정 값을 쓸 수 있다(REHEARSAL_SIMPLE_PASSWORD). 설치 최소 12자를 지킨다.
# 12/3 러너: 관리자 비밀번호는 파일(REHEARSAL_ADMIN_PASSWORD_FILE)로만 받는다. REHEARSAL_SIMPLE_PASSWORD는 시험 계정에도 쓰여(rh_accounts.py)
# 관리자 비밀번호가 모델 입력으로 나갔다(12/2 최종 체인) → 체인은 그 변수를 넘기지 않는다.
_apf = os.environ.get("REHEARSAL_ADMIN_PASSWORD_FILE")
base["admin_password"] = (open(_apf).read().rstrip("\n") if _apf else None) or os.environ.get("REHEARSAL_SIMPLE_PASSWORD") or secrets.token_urlsafe(24)
assert len(base["admin_password"]) >= 12, "관리자 비밀번호는 12자 이상"
base["max_runs"] = 8
m = base["openrouter_manifest"]
# 12/7: 기준 모델은 Qwen4(#1144 새 설치 기본). install26b.json은 3.6이라 체인이 REHEARSAL_MODEL_ID로 덮는다(없으면 설치 입력 그대로).
if os.environ.get("REHEARSAL_MODEL_ID"):
    m["model"] = os.environ["REHEARSAL_MODEL_ID"]
# 12/8: 제공자 고정 tag·이름도 체인이 줄 수 있다(REHEARSAL_PROVIDER_SLUG·REHEARSAL_PROVIDER_NAME, 둘 다 주거나 둘 다 비움).
# 주지 않으면 설치 입력 그대로(PrimeIntellect fp8)다. 모델만 바꾼 확인 회차(DeepSeek → DeepInfra fp8)에서 쓴다.
_slug, _name = os.environ.get("REHEARSAL_PROVIDER_SLUG", ""), os.environ.get("REHEARSAL_PROVIDER_NAME", "")
assert (_slug == "") == (_name == ""), "제공자 tag와 이름은 같이 준다"
if _slug:
    m["provider_slug"], m["expected_provider_name"] = _slug, _name
WANT_PROVIDER = (_slug or "primeintellect/fp8", _name or "PrimeIntellect")
print("provider=" + json.dumps({"model": m["model"], "provider_slug": m["provider_slug"], "expected_provider_name": m["expected_provider_name"]}))
# 12/3 사용자: 모델 호출 하나의 시간 상한은 공식과 같은 170초가 기본(REHEARSAL_TIMEOUT_SECONDS로 바꿈, 제품은 1~300만 받음).
# install26b.json(120초)은 다른 대본도 읽으므로 건드리지 않고 여기서 덮는다.
m["timeout_seconds"] = int(os.environ.get("REHEARSAL_TIMEOUT_SECONDS") or 170)
assert 1 <= m["timeout_seconds"] <= 300, "timeout_seconds는 1~300"
# 12/12 사용자: 모델 호출 하나의 출력 상한은 16384(설치 입력 틀 값, 예전 8192). 5바퀴에 Qwen4가 답 없이 생각만 하다 8192에 닿아
# 잘린 호출(finish_reason=length)이 VAmPI 28·NodeGoat 7건이었다. 제품은 회차 출력 예산을 모델 요청 수 × 호출 상한으로 잡으므로
# 틀의 회차 총 출력 상한(max_output_tokens)도 같이 올렸다. 공식 측정 manifest(config/b-manifest-template.json)는 그대로 둔다.
print("model_output_per_call=" + json.dumps({"max_output_tokens_per_call": m["max_output_tokens_per_call"], "max_output_tokens": m["max_output_tokens"]}))
# 12/8 사용자: 샘플링 비교 회차(presence_penalty 1.5 대 Qwen4 카드 권장 0.0). 샘플링은 설치 입력 manifest 값이라 빌드는 같고
# 이 칸만 바꾼다. 변수를 주지 않으면 설치 입력 그대로(1.5). 다른 여섯 칸은 건드리지 않는다.
if os.environ.get("REHEARSAL_PRESENCE_PENALTY", "") != "":
    _pp = float(os.environ["REHEARSAL_PRESENCE_PENALTY"])
    assert -2 <= _pp <= 2 and isinstance(m.get("sampling"), dict) and set(m["sampling"]) == {
        "temperature", "top_p", "top_k", "min_p", "presence_penalty", "repetition_penalty", "seed"}, "sampling 칸 모양"
    m["sampling"]["presence_penalty"] = _pp
print("sampling=" + json.dumps(m.get("sampling"), sort_keys=True))
m["approval_id"] = "rehearsal-" + secrets.token_hex(6)
m["expires_at"] = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=24)).replace(microsecond=0).strftime("%Y-%m-%dT%H:%M:%SZ")
m["max_cost_usd_micros"] = int(cap * 1_000_000)
if price_caps:
    # 승인 단가 상한(100만 토큰당 micros, "입력,출력"). 공식 측정과 같은 규칙(시작 직전 재조회 단가 × 1.5)으로 정해 넘긴다.
    # 상한이 지금 단가보다 낮으면 OpenRouter가 그 제공자를 빼서(고정이면 404, 자동 넘김이면 다른 제공자로) 회차가 깨진다.
    pin, pout = (int(x) for x in price_caps.split(","))
    m["max_input_price_usd_micros_per_million"], m["max_output_price_usd_micros_per_million"] = pin, pout
if routing == "pinned4":
    # 제공자 고정 manifest v4(사용자 11/24 승인 모드 회차): 고정 모드라 PrimeIntellect 하나만 쓰고 넘기지 않지만, v4라서 점검
    # 시작 때 단가 다시 읽기(#888)와 끝난 점검의 단가 상한 안내(#889)가 실제로 돈다. 설치 단가 상한은 다시 읽기 실패 때 쓰는 값이다.
    m["version"] = 4
    m["provider_routing"] = {"mode": "pinned"}
    assert (m["provider_slug"], m["expected_provider_name"]) == WANT_PROVIDER
if routing == "fallback":
    # 제품 기본 제공자 모드(manifest v4 자동 넘김, docs/openrouter-first-diagnosis.md provider_routing, #865·#868).
    # v4는 요청·토큰·비용 상한이 점검 하나의 값이다(#870). 첫 항목은 provider_slug·expected_provider_name과 같아야 한다.
    m["version"] = 4
    m["provider_routing"] = {"mode": "fallback", "providers": [{"slug": "primeintellect/fp8", "name": "PrimeIntellect"}, {"slug": "deepinfra/fp8", "name": "DeepInfra"}]}
    # 자동 넘김 목록은 PrimeIntellect 먼저로 고정이다. 제공자를 바꾼 회차는 고정(pinned4)으로만 돌린다.
    assert m["provider_slug"] == "primeintellect/fp8" and m["expected_provider_name"] == "PrimeIntellect"
elif routing not in ("pinned", "pinned4"):
    raise SystemExit("REHEARSAL_PROVIDER_ROUTING는 pinned·pinned4·fallback")
def write(name, data):
    fd = os.open(os.path.join(priv, name), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(data)
if model_mode == "synthetic":
    # 합성 로컬 모델(제품 acceptance 고정 모델, 무료): 외부 API 설치는 점검 1번뿐이라(제품 제한, 2026-11-21) 같은 설치에서
    # 점검을 여러 번 하는 리셋 흐름은 로컬 모델 설치로 본다. 주소는 compose.acceptance.yaml synthetic-model의 control 망 주소.
    del base["openrouter_manifest"]
    base["local_model"] = {"model": "fixture-model", "base_url": "http://172.31.252.30:8080/v1", "addresses": ["172.31.252.30"],
                           "context_window_k": 128, "max_tokens": 2048}
consent = False
if model_mode != "synthetic":
    # #965(11/26): 외부 모델 설치는 설치 입력에 외부 전송 동의 문장이 있어야 점검이 시작한다(없으면 external_transfer_consent_required).
    # 문장은 평가 러너와 같은 함수(runner_split.read_external_transfer_statement)로 그 ref의 제품 소스에서 읽는다.
    # 그 함수가 없는 옛 ref는 칸을 넣지 않는다(옛 설치기는 모르는 칸을 거부한다).
    sys.path.insert(0, os.path.join(wt, "scripts", "eval"))
    try:
        import runner_split
        reader = getattr(runner_split, "read_external_transfer_statement", None)
    except ImportError:
        reader = None
    if reader is not None:
        base["external_transfer_consent"] = {"statement": reader()}
        consent = True
if run_seconds:
    # 점검 한 번의 시간 상한(설치 runtime_limits.workflow.run_seconds, C32). 합성 확인을 짧게 돌릴 때만(무거운 작업 차례 90분 안)
    base["runtime_limits"] = {"workflow": {"run_seconds": int(run_seconds)}}
if llm_records:
    base["llm_records"] = {"enabled": True}
if len(sys.argv) > 9 and sys.argv[9]:
    # 12/2 사용자: 실제 회차 체인은 요청 예산 800(제품 상한 diagnosisprep.MaxTargetRequests 1000 안). 공식 측정 설정과는 별개.
    base["target_policy"]["max_requests"] = int(sys.argv[9])
write("install.json", json.dumps(base, ensure_ascii=False, indent=2))
print(json.dumps({"external_transfer_consent": consent}))
write("pg.pass", secrets.token_urlsafe(24))
# 탐색 경계가 연습 대상(고정 데이터 CA로 서명한 https)을 믿게 한다. explore-init이 EXPLORE_UPSTREAM_CA_SOURCE를 /i/upstream.pem으로
# 복사해 두지만, 경계 설정에 upstream_ca_file이 없으면 시스템 루트로 검증해 거부한다(1차 리허설 E1: 브라우저 탐색 tool_error).
boundary = json.load(open(os.path.join(os.environ["JINDO_HOME"], "config", "explore-boundary.json")))
boundary["upstream_ca_file"] = "/i/upstream.pem"
write("explore/boundary.json", json.dumps(boundary, indent=2))
print(json.dumps({"install": "ok", "llm_records": llm_records, "model": model_mode, "model_id": m["model"] if model_mode != "synthetic" else None, "routing": routing if model_mode != "synthetic" else None, "timeout_seconds": m["timeout_seconds"], "max_runs": base["max_runs"], "cost_cap_usd": cap if model_mode != "synthetic" else 0, "allow_reversible_writes": True}))
PY
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj '/CN=JinDo explore boundary CA (rehearsal)' \
  -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign' -keyout "$PRIV/explore/ca.key" -out "$PRIV/explore/ca.pem" 2>/dev/null
head -c 32 /dev/urandom > "$PRIV/explore/path.key"
chmod 600 "$PRIV"/explore/*
echo "build $SHA (몇 분)"
# 같은 이미지를 쓰는 서비스(explore-browser·explore-mcp 등)를 함께 빌드하면 containerd 이미지 저장소에서 내보내기가
# 부딪쳐 "already exists"로 실패한다(2026-11-21 1차). 이미지마다 서비스 하나만 빌드하고, up은 빌드하지 않는다.
# REHEARSAL_VAMPI_IMAGE(사용자 11/24): 이미 빌드해 둔 VAmPI 이미지 ID를 그대로 쓴다(새로 빌드하지 않음). 띄운 뒤 같은 ID인지 본다.
BUILD_SVCS="api explore-browser fixture-init vampi"
[ "$TARGET" = nodegoat ] || [ "$TARGET" = crapi ] && BUILD_SVCS="api explore-browser fixture-init"
if [ -n "${REHEARSAL_VAMPI_IMAGE:-}" ]; then
  docker image inspect "$REHEARSAL_VAMPI_IMAGE" >/dev/null 2>&1 || { echo "VAmPI 이미지 없음: $REHEARSAL_VAMPI_IMAGE"; exit 1; }
  docker tag "$REHEARSAL_VAMPI_IMAGE" "abc2lab-practice-vampi:$PRODUCT_TAG"
  BUILD_SVCS="api explore-browser fixture-init"
fi
[ "${LEARNED:-0}" = 1 ] && BUILD_SVCS=$(echo "$BUILD_SVCS" | sed "s/explore-browser //")   # 11/27: 탐색 overlay 없음
# 12/9 민준: 제품 compose의 고정 서브넷이 이미 있는 Docker 망과 겹치면 빌드 전에 멈춘다(겹친 망 이름·붙은 컨테이너 수를 찍음).
# 검사는 읽기만 하고, 망·컨테이너를 지우지 않는다. 멈춘 뒤에는 겹친 망의 주인을 확인하고 down.sh로 private/를 치운다.
if ! dc config --format json 2>"$R/compose-config.err" | python3 -I "$JINDO_HOME/gates/subnet_overlap.py" -; then
  echo "서브넷 겹침 검사에서 멈춤(망·컨테이너는 지우지 않음) — 위 JSON의 existing_network 주인 확인 뒤 down.sh"; exit 2
fi
dc build -q $BUILD_SVCS > "$R/build.log" 2>&1
dc up -d --no-build > "$R/up.log" 2>&1
if [ -n "${REHEARSAL_VAMPI_IMAGE:-}" ]; then
  got=$(docker inspect --format '{{.Image}}' "$COMPOSE_PROJECT_NAME-vampi-1")
  want=$(docker image inspect --format '{{.Id}}' "$REHEARSAL_VAMPI_IMAGE")
  [ "$got" = "$want" ] || { echo "VAmPI 이미지가 다름: $got (기대 $want)"; exit 1; }
  echo "VAmPI 이미지 $got"
fi
# 준비 대기(시한 600초): 제품 관리 API health
for i in $(seq 1 120); do
  curl -sf -o /dev/null "http://127.0.0.1:$PRODUCT_PORT/api/product/health" && break
  sleep 5
done
curl -sf -o /dev/null "http://127.0.0.1:$PRODUCT_PORT/api/product/health" || { echo "제품이 600초 안에 준비되지 않음(up.log 확인)"; exit 1; }
# 제품 서버 로그(api·preparation·e2-host)를 로컬에 받아 둔다(커밋 금지, 레포 밖). 화면에서 오류를 본 시각으로 logwin.py가 찾는다.
# private/는 down.sh가 지우므로 따로 둔다. 세션과 떨어진 프로세스로 띄워 up.sh가 끝나도 계속 받고, 컨테이너가 내려가면 끝난다.
LOGD="$R/logs-$(date -u +%Y%m%dt%H%M%Sz)"; mkdir -m 700 "$LOGD"; echo "LOGD=$LOGD" >> "$R/current.env"
for svc in api preparation e2-host postgres; do  # postgres: 11/25 권한 오류 호출자 확인(%u %a)
  : > "$LOGD/$svc.log"   # umask 077이라 0600으로 먼저 만든다(뒤에서 띄운 리다이렉트를 기다리지 않게)
  setsid nohup bash -c '. "$1/env.sh" >/dev/null 2>&1; dc logs -f --timestamps --no-color "$2"' _ "$I" "$svc" > "$LOGD/$svc.log" 2>&1 < /dev/null &
  echo $! > "$LOGD/$svc.pid"
done
case "$TARGET" in nodegoat) python3 -I -B "$I/prep_nodegoat.py" ;; crapi) python3 -I -B "$I/prep_crapi.py" ;;
  juiceshop) python3 -I -B "$I/prep_juiceshop.py" ;;
  multi)  # 대상마다 준비하고 로그인 파일(각자 새로 만듦)을 대상별로 옮긴 뒤 관리자 줄 하나 + 시험 계정 줄 전부로 합친다(값은 출력 안 함)
    PREPS="prep_nodegoat prep_crapi prep"; [ "${JINDO_MULTI_JUICESHOP:-0}" = 1 ] && PREPS="$PREPS prep_juiceshop"
    for pp in $PREPS; do python3 -I -B "$I/$pp.py"; mv "$PRIV/login.txt" "$PRIV/login-$pp.txt"; done
    python3 -I - "$PRIV" $PREPS <<'MERGE'
import os, re, sys
priv = sys.argv[1]; texts = [open(os.path.join(priv, f"login-{n}.txt"), encoding="utf-8").read() for n in sys.argv[2:]]
head = [l for l in texts[0].splitlines() if not l.startswith("시험 계정 ")]
accts = [l for t in texts for l in t.splitlines() if l.startswith("시험 계정 ")]
labels = [re.match(r"시험 계정 (\S+):", l).group(1) for l in accts]
assert len(labels) == len(set(labels)), "계정 이름 겹침"
fd = os.open(os.path.join(priv, "login.txt"), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as f:
    f.write("\n".join([l for l in head if l.strip()] + [""] + accts) + "\n")
print({"login_file": "merged", "accounts": labels})
MERGE
    ;;
  *) python3 -I -B "$I/prep.py" ;; esac
python3 -I -B "$I/usage.py" base
echo "화면: http://localhost:$PRODUCT_PORT  (WSL 안에서는 http://127.0.0.1:$PRODUCT_PORT)"
echo "로그인·시험 계정 파일(0600): $PRIV/login.txt"
echo "서버 로그(api·preparation·e2-host·postgres, 레포 밖): $LOGD  — 오류 시각 조회: python3 -I -B $I/logwin.py <시각> [초]"

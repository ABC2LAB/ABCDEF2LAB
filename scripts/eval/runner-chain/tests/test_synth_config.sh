#!/bin/bash
# synth/fill_config.py 회귀 시험(네트워크·Docker 없이): 틀의 자리 표시가 다 채워지는지, 기계 경로가 저장소 밖 값으로 들어가는지,
# 호스트 리슨 형식 오류에서 멈추는지, 채운 설정이 저장소의 러너 설정 검사(runner_config·preflight)를 지나는지 본다.
# 사용: bash tests/test_synth_config.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
install -d -m 700 "$T/runs" "$T/secrets" "$T/out"
FAIL=0
ok() { echo "ok   $1"; }; bad() { echo "FAIL $1"; FAIL=1; }
fake='sha256:'$(printf 'a%.0s' $(seq 64))
python3 -I -c 'import json,sys; f=sys.argv[2]; json.dump({"commit": "0"*40, "tag": "synth-000000000000", "worktree": "/nonexistent",
  "target_image": "abc2lab-practice-vampi:synth", "product": f, "explore_browser": f, "fixture": f, "meter": f, "target": f}, open(sys.argv[1], "w"))' "$T/images.json" "$fake"
run() { env -i PATH="$PATH" HOME="$T" JINDO_RUNS="$T/runs" JINDO_SECRETS="$T/secrets" "$@" python3 -I "$H/synth/fill_config.py" "$T/images.json" "$T/out" "$REPO/deploy/eval/synthetic/vampi.json"; }

if run > /dev/null 2>&1; then ok "기본값으로 채움"; else bad "기본값으로 채움"; fi
if grep -q '"__[A-Z_]*__"' "$T/out/runner.json" "$T/out/preflight.json"; then bad "자리 표시가 남음"; else ok "자리 표시 없음"; fi
python3 -I - "$T" <<'EOF' && ok "경로·이미지·리슨 값" || { echo "FAIL 경로·이미지·리슨 값"; exit 1; }
import json, sys
t = sys.argv[1]
r = json.load(open(f"{t}/out/runner.json")); p = json.load(open(f"{t}/out/preflight.json"))
assert r["runs_root"] == f"{t}/out/runs"
assert r["runner_key_path"] == f"{t}/secrets/synth/runner.key" and r["path_key_file"] == f"{t}/secrets/synth/path.key"
assert r["findings"]["vocabulary_path"] == f"{t}/runs/synth/inputs/vocabulary.json"
assert r["split"]["product_source_sha"] == "0" * 40 and p["ours"]["source_sha"] == "0" * 40
assert p["pins"]["target_image"] == "abc2lab-practice-vampi:synth" == p["ours"]["target_image"]
assert r["host_listen_allowlist"][0]["address"] == "10.255.255.254" and r["host_listen_allowlist"][0]["port"] == 53
EOF
if run JINDO_HOST_LISTEN= > /dev/null 2>&1 && python3 -I -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1]))["host_listen_allowlist"] == [] else 1)' "$T/out/runner.json"; then ok "리슨 비움"; else bad "리슨 비움"; fi
if run JINDO_HOST_LISTEN=127.0.0.53 > /dev/null 2>&1; then bad "리슨 형식 오류인데 통과"; else ok "리슨 형식 오류에서 멈춤"; fi
if run VREF_REQUEST_BUDGET=300 > /dev/null 2>&1 && python3 -I -c 'import json,sys; p=json.load(open(sys.argv[1])); sys.exit(0 if p["ours"]["request_budget"]==300==p["baseline"]["request_budget"] else 1)' "$T/out/preflight.json"; then ok "요청 예산 덮어쓰기"; else bad "요청 예산 덮어쓰기"; fi
# 채운 사전검사 선언이 저장소의 오프라인 사전검사(형식·B/O 일치)를 지나는지
run > /dev/null 2>&1
if ( cd "$REPO" && python3 -I -B scripts/eval/preflight.py "$T/out/preflight.json" > "$T/pre.out" 2>&1 ); then ok "사전검사 선언 형식(scripts/eval/preflight.py)"; else bad "사전검사 선언 형식: $(head -c 300 "$T/pre.out")"; fi
[ $FAIL = 0 ] && echo "test_synth_config: 전부 통과" || { echo "test_synth_config: 실패 있음"; exit 1; }

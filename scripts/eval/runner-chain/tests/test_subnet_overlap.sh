#!/bin/bash
# 설치 전 서브넷 겹침 검사(gates/subnet_overlap.py) 회귀 시험 — 가짜 docker(tests/fake_docker_net.py)만 쓴다.
# 겹치면 종료 3·겹친 망 이름·컨테이너 수, 못 읽으면 종료 2, 겹침 없으면 0. 검사는 network ls·inspect 말고 다른 docker 명령을 내지 않는다.
# 사용: bash tests/test_subnet_overlap.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
G=$H/gates; TS=$H/tests
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
export JINDO_DOCKER="python3 -I $TS/fake_docker_net.py" FAKE_CALLS=$T/calls.jsonl FAKE_NETS=$T/nets.json
run() {  # run <설정 JSON 파일> → $T/out, 종료 코드 반환
  python3 -I "$G/subnet_overlap.py" "$1" > "$T/out" 2>&1
}
expect() {  # expect <기대 종료> <설명> <설정> [jq 대신 python 조건]
  local want=$1 what=$2 cfg=$3 cond=${4:-True}
  run "$cfg"; local got=$?
  if [ "$got" != "$want" ]; then echo "FAIL $what: 기대 $want, 실제 $got — $(head -c 300 "$T/out")"; FAIL=1; return; fi
  if python3 -I -c "import json,sys; d=json.loads(open(sys.argv[1]).read()); sys.exit(0 if ($cond) else 1)" "$T/out"; then
    echo "ok   $what (종료 $got)"
  else echo "FAIL $what: 조건 안 맞음 — $(head -c 300 "$T/out")"; FAIL=1; fi
}
nets() { printf '%s' "$1" > "$FAKE_NETS"; }
# 설치 쪽: 제품 compose처럼 고정 서브넷 둘 + 서브넷 없는 망 + external 망
cat > "$T/cfg.json" <<'J'
{"networks": {"control": {"name": "jindo-runner_control", "ipam": {"config": [{"subnet": "172.31.252.0/24"}]}},
              "target": {"name": "jindo-runner_target", "ipam": {"config": [{"subnet": "172.31.253.0/24"}]}},
              "plain": {"name": "jindo-runner_plain", "ipam": {}},
              "ext": {"name": "someext", "external": true, "ipam": {}}}}
J
BR='{"Id": "b1", "Name": "bridge", "IPAM": {"Config": [{"Subnet": "172.17.0.0/16", "Gateway": "172.17.0.1"}]}, "Containers": {}}'
HOST='{"Id": "h1", "Name": "host", "IPAM": {"Config": []}, "Containers": {}}'
NONE='{"Id": "n0", "Name": "none", "IPAM": {"Config": null}, "Containers": null}'

nets "[$BR, $HOST, $NONE]"
expect 0 "기본 망만 있음 → 겹침 없음" "$T/cfg.json" 'd["subnet_overlap"]=="none" and d["planned"]==2 and d["existing"]==1'

nets "[$BR, {\"Id\": \"x1\", \"Name\": \"old_default\", \"IPAM\": {\"Config\": [{\"Subnet\": \"172.31.0.0/16\"}]}, \"Containers\": {\"c1\": {}, \"c2\": {}}}]"
expect 3 "다른 프로젝트 /16이 고정 /24 둘을 덮음 → 멈춤·이름·컨테이너 2" "$T/cfg.json" \
  'd["subnet_overlap"]=="found" and len(d["overlaps"])==2 and all(o["existing_network"]=="old_default" and o["containers"]==2 for o in d["overlaps"]) and "지우지 않았다" in d["action"]'

nets "[{\"Id\": \"x2\", \"Name\": \"other_net\", \"IPAM\": {\"Config\": [{\"Subnet\": \"172.31.253.128/25\"}]}, \"Containers\": {}}]"
expect 3 "작은 망이 고정 /24 안에 있음 → 멈춤·컨테이너 0" "$T/cfg.json" \
  'len(d["overlaps"])==1 and d["overlaps"][0]["planned_network"]=="jindo-runner_target" and d["overlaps"][0]["containers"]==0'

nets "[{\"Id\": \"s1\", \"Name\": \"jindo-runner_control\", \"IPAM\": {\"Config\": [{\"Subnet\": \"172.31.252.0/24\"}]}, \"Containers\": {\"c\": {}}}]"
expect 0 "같은 설치의 같은 이름·같은 서브넷 망 → compose가 다시 씀" "$T/cfg.json" 'd["subnet_overlap"]=="none"'

nets "[{\"Id\": \"s2\", \"Name\": \"jindo-runner_control\", \"IPAM\": {\"Config\": [{\"Subnet\": \"172.31.252.0/23\"}]}, \"Containers\": {}}]"
expect 3 "같은 이름인데 서브넷 다름 → 겹침(자기 이름 망도 셈)" "$T/cfg.json" \
  'sorted(o["planned_network"] for o in d["overlaps"])==["jindo-runner_control","jindo-runner_target"] and all(o["existing_subnet"]=="172.31.252.0/23" for o in d["overlaps"])'

nets "[{\"Id\": \"s3\", \"Name\": \"other_control\", \"IPAM\": {\"Config\": [{\"Subnet\": \"172.31.252.0/24\"}]}, \"Containers\": {\"c\": {}}}]"
expect 3 "다른 이름인데 서브넷이 똑같음 → 겹침" "$T/cfg.json" \
  'len(d["overlaps"])==1 and d["overlaps"][0]["existing_network"]=="other_control" and d["overlaps"][0]["containers"]==1'

nets "[{\"Id\": \"e1\", \"Name\": \"someext\", \"IPAM\": {\"Config\": [{\"Subnet\": \"10.9.0.0/16\"}]}, \"Containers\": {}}, {\"Id\": \"p1\", \"Name\": \"any\", \"IPAM\": {\"Config\": [{\"Subnet\": \"192.168.0.0/16\"}]}, \"Containers\": {}}]"
cat > "$T/cfg-ext.json" <<'J'
{"networks": {"ext": {"name": "someext", "external": true, "ipam": {"config": [{"subnet": "10.9.0.0/16"}]}},
              "plain": {"name": "p_plain", "ipam": {}}}}
J
expect 0 "external 망·서브넷 없는 망은 보지 않음" "$T/cfg-ext.json" 'd["planned"]==0'
echo '{"networks": {"gw": {"name": "p_gw", "ipam": {"config": [{"gateway": "192.168.5.1"}]}}}}' > "$T/cfg-gw.json"
expect 0 "ipam 설정에 서브넷 칸이 없으면 보지 않음" "$T/cfg-gw.json" 'd["planned"]==0'

nets "[{\"Id\": \"v6\", \"Name\": \"v6net\", \"IPAM\": {\"Config\": [{\"Subnet\": \"fd00::/64\"}]}, \"Containers\": {}}, $BR]"
expect 0 "IPv6 망은 IPv4 고정 서브넷과 비교 안 함" "$T/cfg.json" 'd["subnet_overlap"]=="none" and d["existing"]==2'

nets "[$BR]"
FAKE_FAIL=ls expect 2 "network ls 실패 → 못 읽음(멈춤)" "$T/cfg.json" 'd["where"]=="docker_networks"'
FAKE_FAIL=inspect expect 2 "network inspect 실패 → 못 읽음(멈춤)" "$T/cfg.json" 'd["where"]=="docker_networks"'
: > "$T/empty.json"
expect 2 "compose 설정이 빔(dc config 실패) → 못 읽음(멈춤)" "$T/empty.json" 'd["where"]=="compose_config"'
echo '{"networks": {"bad": {"ipam": {"config": [{"subnet": "300.1.0.0/16"}]}}}}' > "$T/bad.json"
expect 2 "compose 서브넷 값이 틀림 → 못 읽음(멈춤)" "$T/bad.json" 'd["where"]=="compose_config"'
nets "[]"
expect 0 "망이 하나도 없음 → inspect 안 부름" "$T/cfg.json" 'd["existing"]==0'

# 표준 입력(up.sh가 쓰는 꼴)
nets "[$BR]"
if python3 -I "$G/subnet_overlap.py" - < "$T/cfg.json" > "$T/out" 2>&1; then echo "ok   표준 입력으로 설정 받음"; else echo "FAIL 표준 입력: $(cat "$T/out")"; FAIL=1; fi
python3 -I "$G/subnet_overlap.py" - < /dev/null > "$T/out" 2>&1; rc=$?
[ $rc = 2 ] && echo "ok   표준 입력 빔 → 2" || { echo "FAIL 표준 입력 빔: $rc"; FAIL=1; }

# 읽기만: 가짜 docker가 받은 명령은 network ls·inspect뿐
if python3 -I -c '
import json,sys
bad=[a for a in map(json.loads, open(sys.argv[1])) if a[:2] not in (["network","ls"],["network","inspect"])]
sys.exit(1 if bad else 0)' "$FAKE_CALLS"; then echo "ok   docker 명령은 network ls·inspect뿐(지우기·끊기 없음)"; else echo "FAIL 읽기 말고 다른 docker 명령"; FAIL=1; fi

# up.sh: 빌드·up 전에 검사하고, 겹치면 종료 2로 멈춤(망·컨테이너 지우는 명령 없음)
UP=$H/install/up.sh
if python3 -I -c '
import sys
t=open(sys.argv[1],encoding="utf-8").read()
g=t.find("gates/subnet_overlap.py"); b=t.find("dc build -q"); u=t.find("dc up -d")
ok = 0 <= g < b < u and "network rm" not in t and "network prune" not in t
sys.exit(0 if ok else 1)' "$UP"; then echo "ok   up.sh가 빌드·up 전에 검사(망 지우는 명령 없음)"; else echo "FAIL up.sh 검사 자리"; FAIL=1; fi
if sed -n '/gates\/subnet_overlap.py/,/^fi$/p' "$UP" | grep -q 'exit 2'; then echo "ok   up.sh: 검사 실패면 exit 2"; else echo "FAIL up.sh 멈춤 없음"; FAIL=1; fi

[ $FAIL = 0 ] && echo "test_subnet_overlap: 전부 통과" || { echo "test_subnet_overlap: 실패 있음"; exit 1; }

#!/bin/bash
# install/make_multi_overlay.py 시험(파일만, Docker 없음): Juice Shop을 끄면(기본) 합친 overlay에 juiceshop이 한 글자도 안 들어가고
# 끈 값(빈 값·0)끼리 바이트가 같다 — VAmPI·crAPI·NodeGoat 경로가 그대로(감독 D-64). 켜면(1) 앞단 .60·앱 .61·이름 풀이·이미지 digest가 들어간다.
# 사용: bash tests/test_multi_overlay.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
REPO=$(git -C "$H" rev-parse --show-toplevel)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL=1; }
make() { JINDO_MULTI_JUICESHOP=$1 python3 -I "$H/install/make_multi_overlay.py" "$REPO" "$T/$2.yaml" > /dev/null 2>"$T/$2.err"; }
make "" off; r1=$?; make 0 zero; r2=$?; make 1 on; r3=$?
[ $r1 = 0 ] && [ $r2 = 0 ] && [ $r3 = 0 ] && ok "세 값 모두 만들어짐" || bad "만들기 rc=$r1/$r2/$r3 $(cat "$T"/*.err | tail -3)"
cmp -s "$T/off.yaml" "$T/zero.yaml" && ok "빈 값·0 → 바이트 같음" || bad "빈 값·0 다름"
! grep -q juiceshop "$T/off.yaml" && ok "끄면 juiceshop 글자 없음(저장소 compose의 수용시험용 juice-shop은 원래 profile로 꺼져 있음)" || bad "끈 overlay에 juiceshop이 들어감"
python3 -I - "$T/off.yaml" "$T/on.yaml" "$H/install/compose.rehearsal-juiceshop.yaml" <<'PY' && ok "켜면 Juice Shop 서비스 둘(.60·.61)·이름 풀이·digest 이미지, 나머지 서비스는 그대로" || bad "켠 overlay"
import sys, yaml
class L(yaml.SafeLoader): pass
for tag in ("!override", "!reset"):
    L.add_constructor(tag, lambda l, n: l.construct_mapping(n, deep=True) if isinstance(n, yaml.MappingNode)
                      else l.construct_sequence(n, deep=True) if isinstance(n, yaml.SequenceNode) else l.construct_scalar(n))
off, on, js = (yaml.load(open(f), Loader=L) for f in sys.argv[1:4])
so, sn = off["services"], on["services"]
assert set(sn) - set(so) == {"juiceshop", "target-front-juiceshop"}, sorted(set(sn) - set(so))
assert set(so) <= set(sn)
for name in so:
    if name.startswith("target-front") or name.startswith("fixture"):
        continue   # 앞단·이름 풀이는 대상 목록이 늘어난 만큼 바뀐다(아래에서 따로 봄)
    assert so[name] == sn[name], name
image = js["services"]["juiceshop"]["image"]
assert "@sha256:" in image and sn["juiceshop"]["image"] == image, sn["juiceshop"].get("image")
def ips(svc):
    return [v.get("ipv4_address") for v in (svc.get("networks") or {}).values() if isinstance(v, dict)]
assert any(str(ip).endswith(".61") for ip in ips(sn["juiceshop"])), ips(sn["juiceshop"])
assert any(str(ip).endswith(".60") for ip in ips(sn["target-front-juiceshop"])), ips(sn["target-front-juiceshop"])
assert "juiceshop.test=" in yaml.dump(on) and "juiceshop.test=" not in yaml.dump(off)
PY
[ $FAIL = 0 ] && echo "test_multi_overlay: 전부 통과" || { echo "test_multi_overlay: 실패 있음"; exit 1; }

#!/usr/bin/env python3
"""실제 회차 설치 하나에 세 대상(NodeGoat·crAPI·VAmPI)을 같이 올리는 compose overlay를 만든다(2026-11-30 사용자: 설치 하나, 서버 48787).
대상별 overlay 셋(리허설 NodeGoat·crAPI, 레포 practice-vampi)을 읽어 서비스를 합치고, 서로 겹치는 앞단·앱 주소와 앞단 서비스 이름을 나눈다.
  NodeGoat: 앞단 target-front 172.31.253.20(nodegoat.test), 앱 .21, mongo .22 — 원래 그대로
  crAPI:    앞단 target-front-crapi .40(crapi.test), crapi-web .21→.41, 나머지(.23~.29) 그대로
  VAmPI:    앞단 target-front-vampi .50(vampi.test), vampi .21→.51
  Juice Shop(선택, 감독 D-62 — JINDO_MULTI_JUICESHOP=1일 때만): 앞단 target-front-juiceshop .60(juiceshop.test), juiceshop .21→.61.
    켜지 않으면 만든 파일이 Juice Shop을 넣기 전과 같다(다른 대상 회차의 설치가 바뀌지 않게).
fixture-init·fixture-dns는 세 이름을 한 -hosts 목록으로 받는다. 대상 망 172.31.253.0/24와 설치 target_policy.private_cidrs는 그대로다.
사용: python3 -I make_multi_overlay.py <제품 작업 트리> <출력 파일>"""
import copy
import os
import sys

import yaml


class Tagged:
    """compose 전용 태그(!override·!reset)를 값과 함께 들고 다니다 그대로 다시 쓴다."""
    def __init__(self, tag, value):
        self.tag, self.value = tag, value

    def __deepcopy__(self, memo):
        return Tagged(self.tag, copy.deepcopy(self.value, memo))


class Loader(yaml.SafeLoader):
    pass


class Dumper(yaml.SafeDumper):
    pass


def _construct(loader, tag_suffix, node):
    if isinstance(node, yaml.MappingNode):
        value = loader.construct_mapping(node, deep=True)
    elif isinstance(node, yaml.SequenceNode):
        value = loader.construct_sequence(node, deep=True)
    else:
        value = loader.construct_scalar(node)
    return Tagged("!" + tag_suffix, value)


def _represent(dumper, data):
    if isinstance(data.value, dict):
        return dumper.represent_mapping(data.tag, data.value)
    if isinstance(data.value, list):
        return dumper.represent_sequence(data.tag, data.value)
    return dumper.represent_scalar(data.tag, data.value)


Loader.add_multi_constructor("!", _construct)
Dumper.add_representer(Tagged, _represent)


def load(path):
    return yaml.load(open(path, encoding="utf-8"), Loader=Loader)


def plain(v):
    return v.value if isinstance(v, Tagged) else v


wt, out = sys.argv[1], sys.argv[2]
R = os.path.dirname(os.path.abspath(__file__))  # 대본 폴더(compose overlay 원본)
ng = load(f"{R}/compose.rehearsal-nodegoat.yaml")
cr = load(f"{R}/compose.rehearsal-crapi.yaml")
va = load(f"{wt}/deploy/product/compose.practice-vampi.yaml")
JUICE = os.environ.get("JINDO_MULTI_JUICESHOP") == "1"
js = load(f"{R}/compose.rehearsal-juiceshop.yaml") if JUICE else None
HOSTS = "nodegoat.test=172.31.253.20,crapi.test=172.31.253.40,vampi.test=172.31.253.50" + (",juiceshop.test=172.31.253.60" if JUICE else "")
# 이름을 바꾼 앞단(target-front-crapi·-vampi)은 새 서비스라 바탕 정의(이미지·볼륨·권한)를 제품 acceptance의 target-front에서 가져온다.
acc = load(f"{wt}/deploy/product/compose.acceptance.yaml")["services"]["target-front"]
BASE_FRONT = {k: copy.deepcopy(plain(acc[k])) for k in ("image", "volumes", "read_only", "cap_drop", "security_opt") if k in acc}


def new_front(svc):
    """새 이름 앞단: 바탕 + overlay 칸(태그는 새 서비스라 뗀다). 호스트 포트는 publish하지 않는다."""
    out = copy.deepcopy(BASE_FRONT)
    for k, v in svc.items():
        if k != "ports":
            out[k] = copy.deepcopy(plain(v))
    return out


def set_ip(service, old, new):
    nets = plain(service.get("networks")) or {}
    target = plain(nets.get("target"))
    assert isinstance(target, dict) and target.get("ipv4_address") == old, (old, target)
    target["ipv4_address"] = new


services = {}
for name, svc in ng["services"].items():
    services[name] = copy.deepcopy(svc)
for name, svc in cr["services"].items():
    if name in ("fixture-init", "fixture-dns", "juice-shop", "target-front-b"):
        continue
    svc = copy.deepcopy(svc)
    if name == "target-front":
        name = "target-front-crapi"
        set_ip(svc, "172.31.253.20", "172.31.253.40")
        svc = new_front(svc)
    if name == "crapi-web":
        set_ip(svc, "172.31.253.21", "172.31.253.41")
    assert name not in services, name
    services[name] = svc
for name, svc in va["services"].items():
    if name in ("fixture-init", "fixture-dns", "juice-shop", "target-front-b"):
        continue
    svc = copy.deepcopy(svc)
    if name == "target-front":
        name = "target-front-vampi"
        set_ip(svc, "172.31.253.20", "172.31.253.50")
        svc = new_front(svc)
    if name == "vampi":
        set_ip(svc, "172.31.253.21", "172.31.253.51")
        # 12/1 밤 사용자: 이행점검 회차는 vulnerable만 바꾸고 /createdb는 다시 돌리지 않는다. 앱 DB(/vampi/database, sqlite)를
        # 볼륨에 둬 vulnerable을 바꾸려 컨테이너를 다시 만들어도 계정·A의 고정 제목 책이 남게 한다(두 회차 경로가 같게).
        svc["volumes"] = list(svc.get("volumes") or []) + ["vampi-db:/vampi/database"]
    assert name not in services, name
    services[name] = svc
for name, svc in (js["services"].items() if JUICE else ()):
    if name in ("fixture-init", "fixture-dns", "juice-shop", "target-front-b"):
        continue
    svc = copy.deepcopy(svc)
    if name == "target-front":
        name = "target-front-juiceshop"
        set_ip(svc, "172.31.253.20", "172.31.253.60")
        svc = new_front(svc)
    if name == "juiceshop":
        set_ip(svc, "172.31.253.21", "172.31.253.61")
    assert name not in services, name
    services[name] = svc
services["fixture-init"]["command"] = ["-mode", "init", "-hosts", HOSTS]
services["fixture-dns"]["command"] = ["-mode", "dns", "-hosts", HOSTS]
# 앞단 셋의 망 별칭이 각자 자기 이름만 갖는지 확인
FRONTS = [("target-front", "nodegoat.test"), ("target-front-crapi", "crapi.test"), ("target-front-vampi", "vampi.test")]
if JUICE:
    FRONTS.append(("target-front-juiceshop", "juiceshop.test"))
for name, alias in FRONTS:
    t = plain(plain(services[name]["networks"])["target"])
    assert plain(t["aliases"]) == [alias], (name, t)
ips = {}
for name, svc in services.items():
    nets = plain(svc.get("networks"))
    t = plain(nets.get("target")) if isinstance(nets, dict) else None
    if isinstance(t, dict) and t.get("ipv4_address"):
        assert t["ipv4_address"] not in ips, (name, ips.get(t["ipv4_address"]))
        ips[t["ipv4_address"]] = name
doc = {k: v for k, v in ng.items() if k != "services"}
for extra in (cr, va):
    for k, v in extra.items():
        if k != "services":
            doc.setdefault(k, {}).update(v or {}) if isinstance(v, dict) else doc.setdefault(k, v)
doc["services"] = services
doc.setdefault("volumes", {})["vampi-db"] = {}
with open(out, "w", encoding="utf-8") as f:
    f.write("# make_multi_overlay.py가 만든 파일(실제 회차 설치 하나에 세 대상, 2026-11-30). 손으로 고치지 않는다.\n")
    yaml.dump(doc, f, Dumper=Dumper, allow_unicode=True, sort_keys=False)
print({"services": len(services), "target_ips": dict(sorted(ips.items()))})

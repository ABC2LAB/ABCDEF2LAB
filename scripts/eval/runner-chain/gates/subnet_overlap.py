#!/usr/bin/env python3
"""설치 전 Docker 망 서브넷 겹침 검사(읽기만). 설치 compose가 고정 서브넷으로 만들 망과, 이 기계에 이미 있는 Docker 망의
서브넷이 겹치면 겹친 망 이름과 그 망에 붙은 컨테이너 수를 알리고 멈춘다(종료 3). 망·컨테이너는 지우지 않는다(민준 12/9).
 - 설치 쪽: `docker compose config --format json` 출력(표준 입력 또는 파일)의 networks에서 ipam.config[].subnet이 있는 것만 본다.
   external 망은 이미 있는 망을 쓰는 것이라 뺀다. 서브넷을 정하지 않은 망은 Docker가 빈 대역을 고르므로 뺀다.
 - 이미 있는 쪽: `docker network ls -q` → `docker network inspect`의 IPAM.Config[].Subnet. 같은 이름·같은 서브넷 망은
   compose가 다시 쓰므로 겹침이 아니다(같은 이름인데 서브넷이 다르면 겹침으로 본다).
 - 컨테이너 수는 inspect의 Containers(지금 그 망에 붙어 있는 컨테이너) 수다.
사용: subnet_overlap.py <compose 설정 JSON 파일 | ->   (JINDO_DOCKER: docker 명령, 시험용)
출력: JSON 한 줄   종료: 0 겹침 없음 · 3 겹침(멈춤) · 2 못 읽음(멈춤)"""
import ipaddress
import json
import os
import shlex
import subprocess
import sys

DOCKER = shlex.split(os.environ.get("JINDO_DOCKER", "docker"))
TIMEOUT_SECONDS = 60


def out(obj: dict, code: int) -> None:
    print(json.dumps(obj, ensure_ascii=False))
    sys.exit(code)


def docker(*args: str) -> str:
    r = subprocess.run(DOCKER + list(args), capture_output=True, text=True, timeout=TIMEOUT_SECONDS)
    if r.returncode != 0:
        raise RuntimeError(f"docker {args[0]} {args[1]} rc={r.returncode}")
    return r.stdout


def planned_networks(cfg: dict) -> list:
    rows = []
    for key, net in sorted((cfg.get("networks") or {}).items()):
        if not isinstance(net, dict) or net.get("external"):
            continue
        name = net.get("name") or key
        for c in ((net.get("ipam") or {}).get("config") or []):
            subnet = (c or {}).get("subnet")
            if subnet:
                rows.append({"name": name, "subnet": str(ipaddress.ip_network(subnet, strict=False))})
    return rows


def existing_networks() -> list:
    ids = docker("network", "ls", "-q").split()
    if not ids:
        return []
    nets = json.loads(docker("network", "inspect", *ids))
    rows = []
    for n in nets:
        containers = len(n.get("Containers") or {})
        for c in ((n.get("IPAM") or {}).get("Config") or []):
            subnet = (c or {}).get("Subnet")
            if subnet:
                rows.append({"name": n.get("Name", ""), "subnet": str(ipaddress.ip_network(subnet, strict=False)),
                             "containers": containers})
    return rows


def main() -> None:
    if len(sys.argv) != 2:
        out({"subnet_overlap": "usage", "usage": "subnet_overlap.py <compose 설정 JSON | ->"}, 2)
    src = sys.argv[1]
    try:
        text = sys.stdin.read() if src == "-" else open(src, encoding="utf-8").read()
        planned = planned_networks(json.loads(text))
    except (OSError, ValueError, AttributeError) as e:
        out({"subnet_overlap": "unreadable", "where": "compose_config", "error": type(e).__name__}, 2)
    try:
        existing = existing_networks()
    except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as e:
        out({"subnet_overlap": "unreadable", "where": "docker_networks", "error": str(e) if isinstance(e, RuntimeError) else type(e).__name__}, 2)
    overlaps = []
    for p in planned:
        pn = ipaddress.ip_network(p["subnet"])
        for e in existing:
            en = ipaddress.ip_network(e["subnet"])
            if not pn.overlaps(en):  # IPv4·IPv6가 섞이면 False
                continue
            if e["name"] == p["name"] and e["subnet"] == p["subnet"]:
                continue  # 같은 설치의 같은 망(compose가 다시 씀)
            overlaps.append({"planned_network": p["name"], "planned_subnet": p["subnet"],
                             "existing_network": e["name"], "existing_subnet": e["subnet"], "containers": e["containers"]})
    result = {"subnet_overlap": "found" if overlaps else "none", "planned": len(planned), "existing": len(existing),
              "overlaps": overlaps}
    if overlaps:
        result["action"] = "설치를 시작하지 않음. 겹친 망·컨테이너는 지우지 않았다 — 주인을 확인한 뒤 사람이 정리한다"
    out(result, 3 if overlaps else 0)


if __name__ == "__main__":
    main()

#!/usr/bin/env python3
"""합성 회차 러너 설정·사전검사 선언을 틀(synth/config/*.template.json)에서 만든다. 값은 경로·이미지 ID·커밋뿐이다(비밀 값 없음).
자리 표시가 하나라도 남으면 멈춘다.
  JINDO_HOST_LISTEN: 호스트 리슨 허용(주소:포트, 쉼표로 여럿, 비우면 없음). 기본 10.255.255.254:53 = WSL DNS 터널링 리졸버.
    리눅스 PC면 그 PC에서 대상·관측 경로가 아닌 리슨(예: systemd-resolved)을 넣는다. 러너가 회차 전후 호스트 리슨을 대조한다.
사용: fill_config.py <images-<커밋>.json> <회차 출력 폴더> <합성 계획 경로>   출력: <회차 출력 폴더>/runner.json·preflight.json"""
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))
import jindo_paths as jp  # noqa: E402

images_file, out, plan = sys.argv[1], sys.argv[2], sys.argv[3]
img = json.load(open(images_file, encoding="utf-8"))
sec = os.path.join(jp.SECRETS, "synth")
listen = []
for item in [x.strip() for x in os.environ.get("JINDO_HOST_LISTEN", "10.255.255.254:53").split(",") if x.strip()]:
    address, _, port = item.rpartition(":")
    if not address or not port.isdigit():
        raise SystemExit(f"JINDO_HOST_LISTEN 형식은 주소:포트 — {item!r}")
    listen.append({"address": address, "port": int(port),
                   "reason": "대상·관측 경로가 아닌 호스트 리슨(운영자 지정, JINDO_HOST_LISTEN). 엔진·제품은 이 주소를 쓰지 않는다"})
values = {
    "__RUNS_ROOT__": os.path.join(out, "runs"),
    "__SECRETS_ENV__": os.path.join(sec, "eval.secrets.env"),
    "__RUNNER_KEY__": os.path.join(sec, "runner.key"),
    "__PATH_KEY__": os.path.join(sec, "path.key"),
    "__VOCABULARY__": os.path.join(jp.RUNS, "synth", "inputs", "vocabulary.json"),
    "__METER_REF__": f"abc2lab-eval-meter:{img['tag']}",
    "__METER_ID__": img["meter"],
    "__TARGET_IMAGE_ID__": img["target"],
    "__TARGET_IMAGE__": img["target_image"],
    "__PRODUCT_TAG__": img["tag"],
    "__PRODUCT_SHA__": img["commit"],
    "__PRODUCT_ID__": img["product"],
    "__BROWSER_ID__": img["explore_browser"],
    "__FIXTURE_ID__": img["fixture"],
    "__PLAN_PATH__": plan,
}


def fill(node):
    if isinstance(node, dict):
        return {k: fill(v) for k, v in node.items()}
    if isinstance(node, list):
        return [fill(v) for v in node]
    if node == "__HOST_LISTEN__":
        return listen
    if isinstance(node, str) and node in values:
        return values[node]
    return node


for name in ("runner", "preflight"):
    data = fill(json.load(open(os.path.join(HERE, "config", f"{name}.template.json"), encoding="utf-8")))
    text = json.dumps(data, ensure_ascii=False, indent=2)
    left = sorted(set(re.findall(r'"(__[A-Z_]+__)"', text)))
    if left:
        raise SystemExit(f"{name}: 채우지 못한 자리 표시가 남았다 {left}")
    path = os.path.join(out, f"{name}.json")
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(path, 0o600)
# 러너 옵션(회차마다 바꾸는 것): 요청 예산·llm_records 켜기는 verify_ref.sh가 환경변수로 받는다
runner = json.load(open(os.path.join(out, "runner.json"), encoding="utf-8"))
if os.environ.get("VREF_SPLIT_LLM_RECORDS") == "1":
    runner["split"]["llm_records"] = True
json.dump(runner, open(os.path.join(out, "runner.json"), "w", encoding="utf-8"), ensure_ascii=False, indent=2)
if os.environ.get("VREF_REQUEST_BUDGET"):
    pre = json.load(open(os.path.join(out, "preflight.json"), encoding="utf-8"))
    for side in ("baseline", "ours"):
        pre[side]["request_budget"] = int(os.environ["VREF_REQUEST_BUDGET"])
    json.dump(pre, open(os.path.join(out, "preflight.json"), "w", encoding="utf-8"), ensure_ascii=False, indent=2)
print(json.dumps({"runner": os.path.join(out, "runner.json"), "preflight": os.path.join(out, "preflight.json")}))

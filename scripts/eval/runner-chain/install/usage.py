"""OpenRouter 키 사용량(USD)만 읽는다(키는 출력하지 않음). 사용: usage.py base | usage.py spent"""
import json, os, sys, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE
key = jp.openrouter_key()
req = urllib.request.Request("https://openrouter.ai/api/v1/key", headers={"Authorization": "Bearer " + key})
key = None
with urllib.request.urlopen(req, timeout=30) as r:
    data = json.load(r).get("data", {})
usage = data.get("usage")
if sys.argv[1] == "base":
    json.dump({"usage_usd": usage}, open(R + "/usage-base.json", "w"))
    print(json.dumps({"usage_base_recorded": True}))
else:
    base = json.load(open(R + "/usage-base.json"))["usage_usd"]
    print(json.dumps({"spent_usd": round(usage - base, 4), "limit_remaining": data.get("limit_remaining")}))

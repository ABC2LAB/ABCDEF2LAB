#!/usr/bin/env python3
"""회차 하나의 OpenRouter 제공자별 응답 수와 HTTP 상태(429·5xx 등)를 센다(12/3 사용자: PrimeIntellect 단독으로 버티는지).
- 제공자별 정상 응답: 진단 실행 API(api-diagnosis-run.json)의 returned_providers(자동 넘김 모드만 채워짐).
  고정 모드는 그 칸이 비므로 승인 제공자 하나(provider_slug)에 점검 장부의 정상 전달(forwarded) 수를 붙인다.
- HTTP 상태: 점검 장부 호출 기록(st_p_config_.openrouter-*.calls, 호출마다 decision·status). 본문·키는 없다.
값(키·응답 원문)은 읽지 않는다. 사용: python3 -I provider_summary.py <회차 폴더>"""
import collections
import glob
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
import jindo_paths as jp  # noqa: E402

O = sys.argv[1]
out = {"mode": None, "approved_provider": None, "returned_providers": {}, "returned_providers_preparation": {},
       "calls": 0, "http_status": {}, "decision": {}, "http_429": 0, "http_5xx": 0, "no_response": 0, "stream_broken_after_200": 0}


def counts(usage):
    return {p["provider_slug"]: p["responses"] for p in (usage or {}).get("returned_providers") or []}


try:
    body = json.load(open(os.path.join(O, "api-diagnosis-run.json"))).get("body") or {}
    model = body.get("model") or {}
    out["approved_provider"] = model.get("provider_slug")
    out["returned_providers"] = counts(model)
    prep = collections.Counter()
    for item in body.get("model_preparation") or []:
        prep.update(counts(item.get("usage")))
    out["returned_providers_preparation"] = dict(prep)
except (OSError, ValueError, AttributeError) as e:
    out["diagnosis_run_error"] = type(e).__name__

status, decision = collections.Counter(), collections.Counter()
for path in glob.glob(os.path.join(O, "st_p_config_.openrouter-*.calls")):
    for line in open(path, encoding="utf-8", errors="replace"):
        try:
            c = json.loads(line)
        except ValueError:
            continue
        s = c.get("status")
        status[str(s)] += 1
        decision[c.get("decision") or "-"] += 1
        if s == 429:
            out["http_429"] += 1
        elif isinstance(s, int) and s >= 500:
            out["http_5xx"] += 1
        elif s in (0, None):
            out["no_response"] += 1
        elif s == 200 and c.get("decision") != "forwarded":
            out["stream_broken_after_200"] += 1
out["calls"] = sum(status.values())
out["http_status"], out["decision"] = dict(status), dict(decision)
# 모드는 설치 입력에서 읽는다(키 칸은 읽지 않음). 못 읽으면 returned_providers가 찼는지로 짐작한다.
try:
    manifest = json.load(open(os.path.join(jp.PRIV, "install.json")))["openrouter_manifest"]
    out["mode"] = (manifest.get("provider_routing") or {}).get("mode") or "pinned"
    out["timeout_seconds"] = manifest.get("timeout_seconds")
except (OSError, ValueError, KeyError):
    out["mode"] = "fallback?" if out["returned_providers"] or out["returned_providers_preparation"] else "pinned?"
if out["mode"] in ("pinned", "pinned?") and out["approved_provider"]:
    # 고정 모드: 요청 본문 provider.only가 승인 제공자 하나라 정상 전달은 모두 그 제공자 응답이다.
    out["returned_providers"] = {out["approved_provider"]: decision.get("forwarded", 0)}
print(json.dumps(out, ensure_ascii=False))

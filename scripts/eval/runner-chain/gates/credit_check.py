#!/usr/bin/env python3
"""OpenRouter 키 남은 한도와 계정 크레딧이 둘 다 기준 이상인지(숫자만 낸다, 키 값은 출력하지 않는다).
사용: credit_check.py <기준 달러>   종료: 0 충분 · 1 부족하거나 모름"""
import json
import os
import sys
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402

need = float(sys.argv[1])
key = jp.openrouter_key()


def get(path):
    request = urllib.request.Request("https://openrouter.ai/api/v1/" + path, headers={"Authorization": "Bearer " + key})
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response).get("data", {})


try:
    k, c = get("key"), get("credits")
    remaining = k.get("limit_remaining")
    account = round(c["total_credits"] - c["total_usage"], 4) if c else None
except Exception as exc:  # 조회 실패는 '모름'이다(시작하지 않는다)
    print(json.dumps({"error": type(exc).__name__}))
    sys.exit(1)
print(json.dumps({"key_limit_remaining": remaining, "account_remaining": account, "need": need}))
sys.exit(0 if remaining is not None and account is not None and remaining >= need and account >= need else 1)

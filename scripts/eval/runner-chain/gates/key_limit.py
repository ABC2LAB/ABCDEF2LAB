#!/usr/bin/env python3
"""회차 직전 키 남은 한도 검사(닫힌 쪽 실패). usage.py spent의 출력과 종료 코드를 받아, 조회가 성공하고 limit_remaining이
숫자이며 기준보다 클 때만 통과한다. 조회 실패·빈 출력·JSON 아님·None(한도 없는 키 포함)·숫자 아님·기준 이하는 전부 멈춘다.
한도가 없는 키는 쓸 수 없다(README '키 넣기': 회차용 키에는 한도를 건다).
사용: usage.py spent | key_limit.py <usage.py 종료 코드> [기준 달러, 기본 0.30]   종료: 0 통과 · 3 멈춤"""
import json
import math
import sys

rc = sys.argv[1] if len(sys.argv) > 1 else ""
floor = float(sys.argv[2]) if len(sys.argv) > 2 else 0.30
raw = sys.stdin.read().strip()


def stop(reason, value=None):
    print(json.dumps({"key_limit": "stop", "reason": reason, "limit_remaining": value, "floor": floor}))
    sys.exit(3)


if rc != "0":
    stop(f"usage_query_failed_rc_{rc or 'missing'}")
if not raw:
    stop("usage_output_empty")
try:
    data = json.loads(raw.splitlines()[-1])
except ValueError:
    stop("usage_output_not_json")
if not isinstance(data, dict):
    stop("usage_output_not_object")
value = data.get("limit_remaining")
if value is None:
    stop("limit_remaining_missing_or_unlimited")
if isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value):
    stop("limit_remaining_not_number")
if value <= floor:
    stop("limit_remaining_low", value)
print(json.dumps({"key_limit": "ok", "limit_remaining": value, "floor": floor}))

#!/usr/bin/env python3
"""Qwen4 timeout 수정 확인(12/7 사용자): forward_not_attempted 도구 결과가 난 의도의 Worker가 멈췄는지.
진단 로그만 읽고 건수·사유 이름만 낸다. 사용: python3 -I worker_stop.py <회차 폴더> <task 번호>"""
import collections
import glob
import json
import sys

REASON = "forward_not_attempted"


def rows(folder, task):
    # 회차 폴더의 diaglog 파일에는 앞 회차 줄도 들어 있어 task_id로 거른다.
    for path in glob.glob(f"{folder}/diaglog-*.jsonl"):
        with open(path, encoding="utf-8", errors="replace") as f:
            for line in f:
                try:
                    row = json.loads(line)
                except ValueError:
                    continue
                if str(row.get("task_id")) == str(task):
                    yield row


def summarize(items):
    hit, finished, all_finished = collections.Counter(), collections.defaultdict(list), collections.Counter()
    for r in items:
        if r.get("event") == "tool_result_observed" and r.get("reason_code") == REASON:
            hit[(r.get("run_ref"), r.get("intent_id"))] += 1
        if r.get("event") == "worker_finished":
            finished[(r.get("run_ref"), r.get("intent_id"))].append(f"{r.get('status')}:{r.get('reason_code')}")
            all_finished[f"{r.get('status')}:{r.get('reason_code')}"] += 1
    after = collections.Counter()
    for key in hit:
        for value in finished.get(key) or ["no_worker_finished"]:
            after[value] += 1
    return {"forward_not_attempted_results": sum(hit.values()), "intents_with_it": len(hit),
            "those_intents_worker_finished": dict(after), "all_worker_finished": dict(all_finished)}


if __name__ == "__main__":
    print(json.dumps(summarize(rows(sys.argv[1], sys.argv[2])), ensure_ascii=False))

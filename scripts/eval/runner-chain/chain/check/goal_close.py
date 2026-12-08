#!/usr/bin/env python3
"""목표가 무엇을 근거로 닫혔는지(12/7 사용자): llm_records의 prove_goal 호출(목표·근거 사실 번호·모델이 쓴 이유)과 그 결과(받음/거절).
근거 사실의 내용은 그 사실을 만든 add_fact류 도구 결과에서 번호로 찾아 앞부분만 붙인다. 기록 전문은 내지 않는다.
사용: python3 -I goal_close.py <llm_records.jsonl>"""
import json
import re
import sys

REASON_CHARS = 300
FACT_CHARS = 200


def envelope(value):
    """llmrec_text_v1 봉투의 본문 JSON. 모양이 다르면 None."""
    try:
        outer = json.loads(value) if isinstance(value, str) else value
        if isinstance(outer, dict) and outer.get("format") == "llmrec_text_v1":
            return json.loads(outer["text"])
        return outer
    except (ValueError, KeyError, TypeError):
        return None


def blocks(node):
    """응답·요청 JSON 안의 dict 블록을 모두 훑는다."""
    if isinstance(node, dict):
        yield node
        for v in node.values():
            yield from blocks(v)
    elif isinstance(node, list):
        for v in node:
            yield from blocks(v)


def text_of(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return " ".join(str(c.get("text", "")) for c in content if isinstance(c, dict))
    return ""


def summarize(rows):
    calls, results, uses, truncated = {}, {}, {}, 0
    for r in rows:
        for column in ("response_body", "request_body"):
            body = envelope(r.get(column))
            if body is None:
                truncated += 1 if r.get(column) else 0
                continue
            for b in blocks(body):
                if b.get("type") == "tool_use" and b.get("id"):
                    uses[b["id"]] = (b.get("name"), b.get("input"))
                    if b.get("name") == "prove_goal":
                        calls[b["id"]] = (b.get("input") or {}, r.get("id"), r.get("ts"))
                tid = b.get("tool_use_id")
                if tid and ("content" in b or "text" in b):
                    results[tid] = (text_of(b.get("content")) or str(b.get("text", "")), bool(b.get("is_error")))
    facts = {}
    for tid, (text, _) in results.items():
        name, inp = uses.get(tid, (None, None))
        if name == "record_fact" and isinstance(inp, dict):
            m = re.match(r"fact recorded: (\d+)", text)
            if m:
                facts[int(m.group(1))] = (str(inp.get("summary", ""))[:FACT_CHARS], inp.get("confidence"))
    out = []
    for tid, (inp, rec, ts) in sorted(calls.items(), key=lambda kv: kv[1][1] or 0):
        text, is_error = results.get(tid, ("", False))
        evidence = inp.get("evidence_id")
        fact = facts.get(evidence) if isinstance(evidence, int) else None
        out.append({"at": ts, "goal_id": inp.get("goal_id"), "evidence_id": evidence,
                    "refused": is_error or "refused" in text.lower(), "result": text[:120],
                    "reason": str(inp.get("reason", ""))[:REASON_CHARS],
                    "evidence_fact": None if fact is None else {"confidence": fact[1], "text": fact[0]}})
    return {"prove_goal_calls": out, "unreadable_bodies": truncated}


if __name__ == "__main__":
    with open(sys.argv[1], encoding="utf-8") as f:
        rows = [json.loads(line) for line in f if line.strip()]
    result = summarize(rows)
    for call in result["prove_goal_calls"]:
        print(json.dumps(call, ensure_ascii=False))
    print(json.dumps({"calls": len(result["prove_goal_calls"]), "unreadable_bodies": result["unreadable_bodies"]}))

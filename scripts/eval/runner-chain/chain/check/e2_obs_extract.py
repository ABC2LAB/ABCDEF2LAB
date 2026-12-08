#!/usr/bin/env python3
"""회차 폴더의 llm_records.jsonl에서 E² 도구 결과의 요청별 관찰을 뽑아 <폴더>/e2-observations.jsonl로 둔다(12/8 사용자:
설치를 내리기 전에 요청별 계정 귀속과 값 주인 기록을 받아 둔다 — VAmPI 후보 13처럼 내려간 뒤 까닭을 못 가르는 일이 없게).
제품은 요청 전체의 관찰(계정 귀속 request_account_ref, 값 주인 기록 url_value_account_refs)을 회차가 끝나면 메모리에서 버리고
고른 근거만 DB에 남긴다. 같은 관찰이 Worker에게 돌려준 도구 결과에 들어 있어 거기서 읽는다(설치 없이도 된다).
한 줄 = 요청 하나: call_ref, 호출 안 순번, 메서드, 경로(질의 없는 request_path, 없으면 request_target의 경로 부분), 상태,
인증 헤더 유무(request_auth_context), 계정 귀속(request_account_ref — 비밀 아닌 계정 판, 비어 있으면 귀속 안 됨),
값 주인 기록(url_value_account_refs), 로그인 판정(계정 라벨·결과), 질의 키 이름. 응답 본문·헤더 값은 안 담는다.
사용: e2_obs_extract.py <회차 폴더> [작업 번호]   출력: 요약 한 줄(JSON)"""
import collections
import json
import os
import re
import sys

folder = sys.argv[1]
task = sys.argv[2] if len(sys.argv) > 2 else None
src = os.path.join(folder, "llm_records.jsonl")
seen, rows = set(), []
stats = collections.Counter()
TOOL_RESULT = re.compile(r'\{"type":\s*"tool_result"')


def take(tool_result):
    """E² 도구 결과(JSON)의 trusted.call에서 호출 하나의 요청 관찰을 읽는다. 관찰이 없는 호출도 호출 수에는 센다."""
    call = ((tool_result.get("trusted") or {}).get("call") or {}) if isinstance(tool_result.get("trusted"), dict) else {}
    ref = call.get("call_ref")
    if not isinstance(ref, str) or ref in seen:
        return
    obs = [o for o in (call.get("observations") or []) if isinstance(o, dict)]
    result = call
    seen.add(ref)
    for i, o in enumerate(obs):
        target = o.get("request_target") or ""
        path = o.get("request_path") or target.split("?", 1)[0]
        login = o.get("login_attempt") or {}
        rows.append({
            "call_ref": ref, "intent_id": result.get("intent_id"), "n": i, "method": o.get("method"), "path": path,
            "has_query": "?" in target, "query_keys": o.get("request_query_keys") or [],
            "status": o.get("status_code", o.get("status")), "decision": o.get("decision"), "forward_attempted": o.get("forward_attempted"),
            "auth_context": o.get("request_auth_context") or "", "account_ref": o.get("request_account_ref") or "",
            "value_owner_refs": o.get("url_value_account_refs") or [],
            "login_account": login.get("account") or "", "login_outcome": login.get("outcome") or "",
            "url_digest": o.get("request_url_digest") or "", "observed_at": o.get("observed_at"),
        })


def walk_content(content):
    if isinstance(content, str):
        s = content.strip()
        if s.startswith("{") and '"call_ref"' in s:
            try:
                obj = json.loads(s)
            except ValueError:
                stats["tool_text_unparsed"] += 1
                return
            if isinstance(obj, dict):
                take(obj)
    elif isinstance(content, list):
        for part in content:
            if isinstance(part, dict):
                walk_content(part.get("content"))
                walk_content(part.get("text"))


with open(src, encoding="utf-8", errors="replace") as f:
    for line in f:
        stats["records"] += 1
        try:
            d = json.loads(line)
        except ValueError:
            stats["record_unparsed"] += 1
            continue
        if task is not None and str(d.get("task_id")) != str(task):
            continue
        body = d.get("request_body")
        try:
            wrap = json.loads(body) if isinstance(body, str) else (body or {})
            if wrap.get("omitted_bytes"):
                stats["request_truncated"] += 1
            req = json.loads(wrap.get("text") or "")
        except (ValueError, AttributeError):
            # 요청 글이 잘려(omitted_bytes) 통째로는 JSON이 아니다. 잘린 자리 밖의 도구 결과 객체는 하나씩 온전하므로 따로 풀어 건진다.
            stats["request_unparsed"] += 1
            text = wrap.get("text") if isinstance(wrap, dict) else None
            if isinstance(text, str):
                dec = json.JSONDecoder()
                for m in TOOL_RESULT.finditer(text):
                    try:
                        obj, _ = dec.raw_decode(text, m.start())
                    except ValueError:
                        continue
                    before = len(seen)
                    walk_content([obj])
                    stats["salvaged_calls"] += len(seen) - before
            continue
        for m in req.get("messages") or []:
            if isinstance(m, dict):
                walk_content(m.get("content"))

old = os.umask(0o077)
with open(os.path.join(folder, "e2-observations.jsonl"), "w", encoding="utf-8") as out:
    for r in rows:
        out.write(json.dumps(r, ensure_ascii=False) + "\n")
os.umask(old)
sent = [r for r in rows if r["forward_attempted"] is not False]
# 빠진 호출이 있는지: 제품의 E² 흐름 기록(api-e2-flow.json, 회차 뒤 받아 둔 것)의 호출 목록과 맞춰 본다.
missing = None
flow_path = os.path.join(folder, "api-e2-flow.json")
if os.path.exists(flow_path):
    try:
        flow_calls = {c.get("call_ref") for c in (json.load(open(flow_path, encoding="utf-8")).get("body") or {}).get("calls") or []}
        missing = sorted(c for c in flow_calls if c and c not in seen)
    except (ValueError, AttributeError):
        missing = None
# 계정 판(request_account_ref)이 어느 라벨인지는 여기서 정하지 않는다(로그인 다음 요청으로 짐작하면 틀린다 — 12/8 crAPI에서 확인).
# 계정 판별 요청 수만 적어 두고, 라벨은 account_ref_labels.py가 제품의 계정별 현황(account-coverage)과 맞춰 붙인다.
old = os.umask(0o077)
with open(os.path.join(folder, "e2-observations.summary.json"), "w", encoding="utf-8") as out:
    json.dump({"missing_calls": missing,
               "sent_requests_by_account_ref": dict(collections.Counter(r["account_ref"] or "-" for r in sent))}, out, ensure_ascii=False, indent=1)
os.umask(old)
print(json.dumps({"calls": len(seen), "calls_missing_vs_flow": None if missing is None else len(missing),
                  "requests": len(rows), "with_account_ref": sum(1 for r in rows if r["account_ref"]),
                  # request_auth_context: "none" = 인증 헤더 없이 보냄, "" = 안 보냈거나 옛 기록, 그 밖 = 실린 헤더 이름
                  "auth_header_but_no_account": sum(1 for r in sent if r["auth_context"] not in ("", "none") and not r["account_ref"]),
                  "no_auth_header": sum(1 for r in sent if r["auth_context"] == "none"),
                  "auth_context_unknown": sum(1 for r in sent if r["auth_context"] == ""),
                  "with_value_owner": sum(1 for r in rows if r["value_owner_refs"]),
                  "distinct_account_refs": len({r["account_ref"] for r in rows if r["account_ref"]}),
                  "login_attempts": sum(1 for r in rows if r["login_outcome"]), "sent": len(sent), **dict(stats)}, ensure_ascii=False))

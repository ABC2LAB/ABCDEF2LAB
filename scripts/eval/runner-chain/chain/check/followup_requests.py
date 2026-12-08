#!/usr/bin/env python3
"""이행점검 실행이 대상에 보낸 요청을 센다(12/8 사용자: 보낸 요청 수와 쓰기 0건 여부). <폴더>/host-journal-*/events.jsonl
(이행점검이 끝난 뒤 받아 둔 Host 저널 사본)만 읽는다. 값은 안 내고 프로그램·메서드·역할·상태별 건수만 낸다.
 - 보낸 요청 = 결과(stage result) 사건 가운데 실제로 내보낸 것(forward_attempted)
 - 쓰기 = GET·HEAD·OPTIONS가 아닌 메서드. 로그인(프로그램 followup_login의 POST)은 따로 센다 — 대상 데이터를 바꾸는 요청이 아니다.
사용: followup_requests.py <이행점검 폴더>"""
import collections
import glob
import json
import os
import sys

folder = sys.argv[1]
READ_METHODS = {"GET", "HEAD", "OPTIONS"}
LOGIN_PROGRAMS = {"followup_login", "refresh_session"}  # 이행점검 로그인 · (후속 검토 저널로 시험할 때) 다시 로그인
files = sorted(glob.glob(os.path.join(folder, "host-journal-*", "events.jsonl")))
rows = collections.Counter()
sent = collections.Counter()
intents = denied = 0
for path in files:
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            try:
                e = json.loads(line)
            except ValueError:
                continue
            if e.get("Kind") != "event":
                continue
            r = e.get("Record")
            if isinstance(r, str):
                try:
                    r = json.loads(r)
                except ValueError:
                    continue
            ev = (r or {}).get("Event") or {}
            method = ev.get("method")
            if not method:
                continue
            if ev.get("stage") == "intent":
                intents += 1
                if ev.get("decision") not in (None, "allowed"):
                    denied += 1
            if ev.get("stage") != "result":
                continue
            rows[(str(ev.get("program")), method, str(ev.get("role")), ev.get("status_code"), bool(ev.get("forward_attempted")))] += 1
            if ev.get("forward_attempted"):
                sent[(str(ev.get("program")), method)] += 1
total = sum(sent.values())
login_writes = sum(n for (prog, m), n in sent.items() if m not in READ_METHODS and prog in LOGIN_PROGRAMS)
other_writes = sum(n for (prog, m), n in sent.items() if m not in READ_METHODS and prog not in LOGIN_PROGRAMS)
print(json.dumps({
    "journals": len(files), "intents": intents, "denied": denied, "requests_sent": total,
    "sent_by_program_method": {f"{p} {m}": n for (p, m), n in sorted(sent.items())},
    "login_posts": login_writes, "writes_other_than_login": other_writes,
    "results": [{"program": p, "method": m, "role": role, "status": st, "sent": fw, "n": n}
                for (p, m, role, st, fw), n in sorted(rows.items(), key=str)],
}, ensure_ascii=False))

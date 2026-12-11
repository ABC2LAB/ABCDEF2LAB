#!/usr/bin/env python3
"""D3(감독 D-29·D-31): 기능 수준 후보가 후속 검토에서 어디서 멈췄는지 센다. D 회차에서 검증 전용 특권 계정을 넣은 뒤
admin_account_missing이 빠지고 남은 사유가 정책 질문(policy_unresolved)인지, 그 밖인지 보이게 한다.

읽는 것: 후속 검토 폴더(review<N>-<대상>)의 access-policy/access-policy-<후보>.json(체인이 설치를 내리기 전 받은 제품 정책 조회 원문)과
executions.txt(실행한 후보), candidate-<후보>/verdicts.out 마지막 줄(confirmed 수). 파일만 읽는다(API·컨테이너 없음).
낸 칸: 후보 번호·정책 상태·메서드·대기 사유·준비됨·실행함·확정 수. 경로·ID·계정 값은 내지 않는다.
분류(후보 하나에 하나):
  ready              준비됨(대기 사유 없음)
  policy_only        대기 사유가 정책 질문(policy_unresolved)뿐 — 기능 수준 질문에 답했으면 열렸을 후보
  policy_and_other   정책 질문 + 그 밖 사유
  other_only         정책 질문 없이 그 밖 사유만(예: function_path_unsupported, admin_account_missing)
  no_reason          준비 안 됐는데 대기 사유가 비었음(정책 상태만으로 멈춤)
사용: function_stops.py <후속 검토 폴더> [...]   → 후보마다 한 줄 + 폴더마다 요약 한 줄. 종료: 0 · 2 정책 조회 파일이 하나도 없음"""
import collections
import json
import os
import sys

POLICY = "policy_unresolved"


def _body(path):
    try:
        doc = json.load(open(path, encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if isinstance(doc, dict) and isinstance(doc.get("body"), dict):
        return doc["body"]
    return None


def _executed(folder):
    try:
        return {line.split()[0] for line in open(os.path.join(folder, "executions.txt"), encoding="utf-8") if line.split()}
    except OSError:
        return set()


def _confirmed(folder, cid):
    for name in (f"candidate-{cid}-answered", f"candidate-{cid}"):
        try:
            lines = [l for l in open(os.path.join(folder, name, "verdicts.out"), encoding="utf-8").read().splitlines() if l.strip()]
            return int(json.loads(lines[-1]).get("confirmed", 0))
        except (OSError, ValueError, IndexError, TypeError, AttributeError):
            continue
    return None


def classify(missing, ready):
    if ready:
        return "ready"
    if not missing:
        return "no_reason"
    other = [m for m in missing if m != POLICY]
    if POLICY in missing:
        return "policy_and_other" if other else "policy_only"
    return "other_only"


def stops(folder):
    """(후보 줄 목록, 요약). 정책 조회 파일이 없으면 (None, None)."""
    pdir = os.path.join(folder, "access-policy")
    try:
        names = sorted(n for n in os.listdir(pdir) if n.startswith("access-policy-") and n.endswith(".json"))
    except OSError:
        return None, None
    executed, rows = _executed(folder), []
    by_class, by_missing, unreadable = collections.Counter(), collections.Counter(), 0
    for name in names:
        b = _body(os.path.join(pdir, name))
        if b is None:
            unreadable += 1
            continue
        if b.get("kind") != "function":
            continue
        cid = name[len("access-policy-"):-len(".json")]
        missing = sorted(str(m) for m in (b.get("missing") or []))
        ready = b.get("verification_ready") is True
        obs = b.get("observation") if isinstance(b.get("observation"), dict) else {}
        row = {"folder": os.path.basename(os.path.normpath(folder)), "candidate": cid, "status": b.get("status"),
               "method": obs.get("method"), "missing": missing, "ready": ready, "class": classify(missing, ready),
               "executed": cid in executed, "confirmed": _confirmed(folder, cid) if cid in executed else None}
        rows.append(row)
        by_class[row["class"]] += 1
        for m in missing:
            by_missing[m] += 1
    summary = {"folder": os.path.basename(os.path.normpath(folder)), "function_candidates": len(rows), "by_class": dict(sorted(by_class.items())),
               "by_missing": dict(sorted(by_missing.items())), "admin_account_missing": by_missing.get("admin_account_missing", 0),
               "executed": sum(1 for r in rows if r["executed"]), "confirmed": sum(r["confirmed"] or 0 for r in rows),
               "unreadable_files": unreadable}
    return rows, summary


def main(argv):
    if len(argv) < 2:
        print("사용: function_stops.py <후속 검토 폴더> [...]")
        return 1
    found = False
    for folder in argv[1:]:
        rows, summary = stops(folder)
        if rows is None:
            print(json.dumps({"folder": os.path.basename(os.path.normpath(folder)), "error": "access_policy_folder_missing"}))
            continue
        found = True
        for row in rows:
            print(json.dumps(row, ensure_ascii=False))
        print(json.dumps({"summary": summary}, ensure_ascii=False))
    return 0 if found else 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))

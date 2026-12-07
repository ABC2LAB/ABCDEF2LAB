"""엔드포인트 단위 정답 비교. 합성 정답·합성 회차 파일로만 돈다(실제 정답 목록 안 씀)."""

from __future__ import annotations

import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import endpoint_coverage as ec  # noqa: E402
import extract_endpoints as ep  # noqa: E402
import ground_truth as gt  # noqa: E402

NEEDS = {"accounts": 0, "admin": False, "write": False, "destructive": False, "external": False, "dos": False}


def item(key, method, path):
    return {"key": key, "name": key, "source": "https://example.test/x", "axis": "-", "vuln_types": ["sqli"],
            "endpoints": [{"method": method, "path": path}], "resource": None, "needs": NEEDS, "applicable": True,
            "out_of_scope_reason": None, "note": None}


ITEMS = [item("t-caught", "GET", "/items/{id}"), item("t-reached", "POST", "/orders"), item("t-text-only", "GET", "/hidden/report"),
         item("t-nowhere", "DELETE", "/nowhere"), item("t-unanswered", "PUT", "/slow/{id}")]
ENDPOINTS = [("GET", "/items/{id}"), ("POST", "/orders"), ("GET", "/hidden/report"), ("DELETE", "/nowhere"), ("PUT", "/slow/{id}"),
             ("GET", "/")]


def llm_record(user_texts, system="see /system-only for help"):
    req = {"system": system, "tools": [{"description": "GET /tool-doc"}],
           "messages": [{"role": "user", "content": [{"type": "text", "text": t} for t in user_texts]},
                        {"role": "assistant", "content": [{"type": "text", "text": "I will try /assistant-only"},
                                                          {"type": "tool_use", "input": {"url": "http://t/assistant-only"}}]},
                        {"role": "user", "content": [{"type": "tool_result", "content": "found link http://t:8/hidden/report?x=1"}]}]}
    return {"request_body": json.dumps({"format": "llmrec_text_v1", "text": json.dumps(req)})}


class Fixture:
    def __init__(self, tmp: Path):
        self.tmp = tmp
        self.run = tmp / "run"
        self.run.mkdir()
        self.gt = tmp / "challenges.json"
        self.gt.write_text(json.dumps({"format": "abc2lab.eval-gt/v2", "target": "Synth", "pin": {"commit": "0" * 40},
                                       "challenges": ITEMS}))
        self.endpoints = tmp / "endpoints.json"
        self.endpoints.write_text(json.dumps({"format": ep.FORMAT, "endpoints": [{"method": m, "path": p} for m, p in ENDPOINTS]}))
        self.result = {"format": ec.cmp.FORMAT, "target": "Synth", "pin": "0" * 40,
                       "candidates": {"applicable": {"keys": ["t-caught"]}, "judged_gt_items": []}, "confirmed": {}}
        self.flow = [
            {"kind": "request", "attempt_id": "a1", "method": "GET", "path": "/items/7", "status": 200},
            {"kind": "request", "attempt_id": "a2", "method": "POST", "path": "/orders", "status": 201},
            {"kind": "request", "attempt_id": "a3", "method": "HEAD", "path": "/", "status": 200},
            {"kind": "request", "attempt_id": "a4", "method": "PUT", "path": "/slow/1", "status": 0},
            {"kind": "login_contrast", "attempt_id": "a5", "method": "DELETE", "path": "/nowhere", "status": 200},
        ]
        self.patterns = [
            {"attempt_id": "a1", "request_auth_context": "authorization", "request_account_ref": "R1"},
            {"attempt_id": "a2", "request_auth_context": "authorization", "request_account_ref": "R2"},
            {"attempt_id": "a3", "request_auth_context": "none"},
            {"attempt_id": "a4", "request_auth_context": "authorization"},
        ]

    def write_o(self, patterns=None):
        (self.run / "api-e2-flow-requests.json").write_text(json.dumps({"status": 200, "body": self.flow}))
        rows = self.patterns if patterns is None else patterns
        (self.run / "st_p_runs_prep-x_state_attempt-patterns.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
        (self.run / "llm_records.jsonl").write_text(json.dumps(llm_record(["target http://t:8/"])) + "\n")

    def coverage(self, swap=False):
        a, b = ("alice", "bob") if not swap else ("bob", "alice")
        return {"body": {"matrix": {"columns": ["(anonymous)", "alice", "bob"], "rows": [
            {"method": "GET", "path": "/items/7", "cells": {a: {"counts": {"response_observed": 1}}}},
            {"method": "POST", "path": "/orders", "cells": {b: {"counts": {"response_observed": 1}}}},
            {"method": "HEAD", "path": "/", "cells": {"(anonymous)": {"counts": {"response_observed": 1}}}}]}}}

    def score(self, requests, seen, names=None, naming="x"):
        return ec.coverage(ep.load(self.endpoints), gt.load_target(self.gt), self.result, requests, seen, names, naming)


class TestORun(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.f = Fixture(Path(tmp.name))
        self.f.write_o()

    def run_o(self, coverage=None):
        requests = ec.o_requests(self.f.run)
        names, naming = ec.label_refs(requests, coverage)
        return self.f.score(requests, ec.o_seen_paths(self.f.run), names, naming)

    def test_missed_items_are_split_three_ways(self):
        out = self.run_o()
        why = {m["key"]: (m["why"], m["attempted_unanswered"]) for m in out["gt_items"]["missed_items"]}
        self.assertEqual(why, {"t-reached": (ec.MISS_NOT_CAUGHT, False), "t-text-only": (ec.MISS_NOT_TESTED, False),
                               "t-nowhere": (ec.MISS_NOT_FOUND, False), "t-unanswered": (ec.MISS_NOT_TESTED, True)})
        self.assertEqual(out["gt_items"]["detected"], 1)

    def test_unreached_endpoints_of_a_reached_item_are_listed(self):
        # 정답 하나에 엔드포인트 셋: 하나는 도달, 하나는 보냈지만 답 없음(경로는 앎), 하나는 어디에도 없음.
        data = json.loads(self.f.gt.read_text())
        multi = item("t-multi", "POST", "/orders")
        multi["endpoints"] += [{"method": "PUT", "path": "/slow/{id}"}, {"method": "DELETE", "path": "/nowhere"}]
        data["challenges"].append(multi)
        self.f.gt.write_text(json.dumps(data))
        out = self.run_o()
        rows = {m["key"]: m for m in out["gt_items"]["missed_items"]}
        self.assertEqual(rows["t-multi"]["why"], ec.MISS_NOT_CAUGHT)
        self.assertEqual(rows["t-multi"]["unreached_endpoints"],
                         [{"method": "PUT", "path": "/slow/{id}", "state": ec.SENT_UNANSWERED},
                          {"method": "DELETE", "path": "/nowhere", "state": ec.MISS_NOT_FOUND}])
        self.assertEqual(rows["t-reached"]["unreached_endpoints"], [])
        self.assertEqual(rows["t-text-only"]["unreached_endpoints"],
                         [{"method": "GET", "path": "/hidden/report", "state": ec.MISS_NOT_TESTED}])
        text = ec.markdown(out)
        self.assertIn("| `t-multi` | tested_not_caught | `PUT /slow/{id}` sent_unanswered, `DELETE /nowhere` not_found |", text)
        self.assertIn("| `t-reached` | tested_not_caught | - |", text)

    def test_unreached_endpoint_state_is_not_measured_without_discovery_records(self):
        (self.f.run / "llm_records.jsonl").unlink()
        rows = {m["key"]: m for m in self.run_o()["gt_items"]["missed_items"]}
        self.assertEqual(rows["t-nowhere"]["unreached_endpoints"],
                         [{"method": "DELETE", "path": "/nowhere", "state": ec.NOT_MEASURED}])
        # 보낸 요청은 발견 기록이 없어도 '보냈지만 응답 없음'이다(시험 안 함이 아니다).
        self.assertEqual(rows["t-unanswered"]["unreached_endpoints"],
                         [{"method": "PUT", "path": "/slow/{id}", "state": ec.SENT_UNANSWERED}])

    def test_unreached_endpoint_state_follows_item_reason_when_paths_are_unknown(self):
        # 경로 없는 요청이 하나라도 있으면 정답 단위 사유가 not_measured다. 엔드포인트 상태도 같은 판단을 따른다(#1171 리뷰).
        self.f.flow.append({"kind": "request", "attempt_id": "a6", "method": "DELETE", "path": "", "status": 200})
        self.f.write_o()
        rows = {m["key"]: m for m in self.run_o()["gt_items"]["missed_items"]}
        for key, path in (("t-text-only", "/hidden/report"), ("t-unanswered", "/slow/{id}"), ("t-nowhere", "/nowhere")):
            self.assertEqual(rows[key]["why"], ec.NOT_MEASURED)
            self.assertEqual([(e["path"], e["state"]) for e in rows[key]["unreached_endpoints"]], [(path, ec.NOT_MEASURED)])
        self.assertEqual(rows["t-reached"]["unreached_endpoints"], [])

    def test_endpoint_counts_head_is_get_and_login_contrast_is_not_a_test(self):
        e = self.run_o()["endpoints"]
        # GET / 는 HEAD 요청으로 시험됨, DELETE /nowhere 는 프로그램 대조 로그인 행뿐이라 시험 아님, PUT /slow 는 보냈지만 답 없음
        self.assertEqual((e["total"], e["tested"], e["reached"]), (6, 4, 3))
        self.assertEqual(e["found"], 5)  # /nowhere 만 못 찾음(글에도 요청에도 없음)

    def test_system_prompt_tool_docs_and_model_output_are_not_discovery(self):
        seen = ec.o_seen_paths(self.f.run)
        self.assertIn("/hidden/report", seen)
        self.assertNotIn("/system-only", seen)
        self.assertNotIn("/tool-doc", seen)
        self.assertNotIn("/assistant-only", seen)

    def test_account_names_come_only_from_an_exact_matrix_match(self):
        out = self.run_o(self.f.coverage())
        self.assertEqual(out["endpoints"]["session_naming"], "account_coverage_matrix")
        self.assertEqual(out["endpoints"]["tested_by_session"], {"alice": 1, "bob": 1, "none": 1, "unattributed": 1})
        # 건수가 하나라도 다르면 이름을 붙이지 않는다(겹치기만 하는 열로 짐작하지 않는다)
        off = self.f.coverage()
        off["body"]["matrix"]["rows"][0]["cells"]["alice"]["counts"]["response_observed"] = 2
        names, naming = ec.label_refs(ec.o_requests(self.f.run), off)
        self.assertEqual(naming, "first_seen_order(matrix_mismatch)")
        self.assertEqual(sorted(names.values()), ["account_ref_1", "account_ref_2"])

    def test_old_patterns_without_session_field_are_not_measured(self):
        self.f.write_o([{"attempt_id": r["attempt_id"]} for r in self.f.patterns])
        self.assertEqual(self.run_o()["endpoints"]["tested_by_session"], ec.NOT_MEASURED)

    def test_missing_records_make_found_not_measured(self):
        (self.f.run / "llm_records.jsonl").unlink()
        out = self.run_o()
        self.assertEqual(out["endpoints"]["found"], ec.NOT_MEASURED)
        why = {m["key"]: m["why"] for m in out["gt_items"]["missed_items"]}
        self.assertEqual(why["t-text-only"], ec.NOT_MEASURED)
        (self.f.run / "llm_records.jsonl").write_text("")
        known_absence = self.run_o()
        why = {m["key"]: m["why"] for m in known_absence["gt_items"]["missed_items"]}
        self.assertEqual(why["t-text-only"], ec.MISS_NOT_FOUND)

    def test_unknown_request_paths_do_not_claim_missed_endpoint(self):
        self.f.flow += [{"kind": "request", "attempt_id": "a6", "method": "DELETE", "path": "", "status": 200},
                        {"kind": "request", "attempt_id": "a7", "method": "GET", "path": "/{too_long}", "status": 200}]
        self.f.write_o()
        (self.f.run / "llm_records.jsonl").write_text("")
        listed = json.loads(self.f.endpoints.read_text())
        listed["endpoints"].append({"method": "GET", "path": "/{id}"})
        self.f.endpoints.write_text(json.dumps(listed))
        out = self.run_o()
        why = {m["key"]: m["why"] for m in out["gt_items"]["missed_items"]}
        row = next(r for r in out["rows"] if r["path"] == "/{id}")
        self.assertFalse(row["tested"])
        only_unknown = self.f.score([{"method": "GET", "path": "/{too_long}", "who": ec.UNKNOWN, "status": 200}], set())
        self.assertFalse(next(r for r in only_unknown["rows"] if r["path"] == "/{id}")["found"])
        self.assertEqual(out["requests"]["unknown_path"], 2)
        self.assertEqual(out["requests"]["outside_endpoint_list"], 0)
        self.assertEqual(why["t-nowhere"], ec.NOT_MEASURED)
        self.assertEqual(why["t-reached"], ec.MISS_NOT_CAUGHT)

    def test_cli_rejects_other_target_or_pin(self):
        result_file = self.f.tmp / "result.json"
        args = ["--endpoints", str(self.f.endpoints), "--gt", str(self.f.gt), "--gt-result", str(result_file),
                "--o-run", str(self.f.run)]
        for target, pin, want in [("Other", "0" * 40, 2), ("Synth", "1" * 40, 2),
                                  (None, "0" * 40, 2), ("Synth", None, 2), ("Synth", "0" * 40, 0)]:
            with self.subTest(target=target, pin=pin):
                result_file.write_text(json.dumps({**self.f.result, "target": target, "pin": pin}))
                with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                    code = ec.main(args)
                self.assertEqual(code, want)


class TestBRun(unittest.TestCase):
    def test_meter_rows_and_export_text(self):
        with tempfile.TemporaryDirectory() as tmp:
            f = Fixture(Path(tmp))
            meter = f.run / "meter"
            meter.mkdir()
            reqs = [{"seq": 1, "kind": "request", "sent": "yes", "method": "POST", "status": 201, "response": "complete"},
                    {"seq": 2, "kind": "request", "sent": "uncertain", "method": "GET", "status": 200, "response": "complete"},
                    {"seq": 3, "kind": "request", "sent": "yes", "method": "PUT", "status": 502, "response": "none"}]
            raw = [{"seq": 1, "method": "POST", "path": "/orders"}, {"seq": 2, "method": "GET", "path": "/items/3"},
                   {"seq": 3, "method": "PUT", "path": "/slow/2"}]
            (meter / "engine-requests.jsonl").write_text("".join(json.dumps(r) + "\n" for r in reqs))
            (meter / "engine-paths-raw.jsonl").write_text("".join(json.dumps(r) + "\n" for r in raw))
            (f.run / "b-export.json").write_text(json.dumps({"activity": {"items": [{"summary": "curl http://t/hidden/report"}]}}))
            out = f.score(ec.b_requests(f.run), ec.b_seen_paths(f.run), None, ec.NOT_MEASURED)
        e = out["endpoints"]
        self.assertEqual((e["tested"], e["reached"], e["tested_by_session"]), (2, 1, ec.NOT_MEASURED))
        why = {m["key"]: m["why"] for m in out["gt_items"]["missed_items"]}
        # uncertain 행은 시험이 아니다 → /items 는 잡힌 정답이라 목록에 없고, 계측기 502는 대상 응답이 아니다
        self.assertEqual(why, {"t-reached": ec.MISS_NOT_CAUGHT, "t-text-only": ec.MISS_NOT_TESTED, "t-nowhere": ec.MISS_NOT_FOUND,
                               "t-unanswered": ec.MISS_NOT_TESTED})


if __name__ == "__main__":
    unittest.main()

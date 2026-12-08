"""연습 대상 정답(형식 v2: VAmPI·crAPI·NodeGoat)이 로더를 통과하고 사람용 표와 맞는지 본다(2026-12-04).

실패해도 정답 내용을 출력하지 않는다: 참·거짓과 건수만 보인다.
실행: python3 -I -B -m unittest discover -s evaluation-gt/tests
"""

from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO / "scripts" / "eval"))

import extract_endpoints as ep  # noqa: E402
import ground_truth as gt  # noqa: E402
import gt_compare as cmp  # noqa: E402

TARGETS = ("vampi", "crapi", "nodegoat")


class TestPracticeTargets(unittest.TestCase):
    def test_files_load(self):
        for target in TARGETS:
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")
            self.assertTrue(loaded.target, target)
            self.assertTrue(loaded.applicable(), target)
            self.assertEqual(len(loaded.pin["commit"]), 40, target)

    def test_human_table_and_machine_list_agree(self):
        for target in TARGETS:
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")
            table = (REPO / "evaluation-gt" / target / "challenges.md").read_text(encoding="utf-8")
            missing = sum(1 for item in loaded.items if f"`{item.key}`" not in table)
            self.assertEqual(missing, 0, f"{target} 표에 없는 정답 수")

    def test_judgments_load(self):
        # 사람 판정 파일은 정답 항목·유형 어휘·끝점 형식을 지키고, 한 후보가 두 판정의 근거가 되지 않는다.
        for target in TARGETS:
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")
            path = REPO / "evaluation-gt" / target / "judgments.json"
            self.assertTrue(cmp.load_judgments(path, loaded), target)
            sources = [c for j in json.loads(path.read_text(encoding="utf-8"))["judgments"] for c in j["source_candidates"]]
            self.assertEqual(len(sources), len(set(sources)), f"{target} 판정 근거 후보 중복 수")

    def test_endpoint_lists_are_script_made_and_cover_gt_endpoints(self):
        # 엔드포인트 목록(12/7)은 대상 명세·라우트에서 스크립트로만 만든다. 정답 엔드포인트 중 목록에 없는 것(명세에 안 적힌 경로)
        # 은 건수만 본다: 목록이 갑자기 비거나 다른 대상 것이 들어오면 여기서 늘어난다.
        # crAPI는 공식 명세가 실제 라우트보다 좁아 라우트 소스로 보강했다(12/8). 남은 하나는 띄우지 않는 chatbot(`POST /chatbot/*`,
        # 적용 밖 정답)이다. 적용 정답의 엔드포인트는 세 대상 모두 목록 안이어야 한다.
        allowed_outside = {"vampi": 0, "crapi": 1, "nodegoat": 0}
        for target in TARGETS:
            path = REPO / "evaluation-gt" / target / "endpoints.json"
            doc = json.loads(path.read_text(encoding="utf-8"))
            self.assertEqual(doc["script"], ep.SCRIPT, target)
            self.assertTrue(all(len(f["sha256"]) == 64 for f in doc["source"]["files"]), target)
            endpoints = ep.load(path)
            self.assertEqual(endpoints, sorted(set(endpoints), key=lambda x: (x[1], x[0])), f"{target} 정렬·중복")
            loaded = gt.load_target(REPO / "evaluation-gt" / target / "challenges.json")

            def listed(e):
                return any(m == e.method and (cmp.path_matches(p, e.path) or cmp.path_matches(e.path, p)) for m, p in endpoints)
            outside = {(e.method, e.path) for i in loaded.items for e in i.endpoints if not listed(e)}
            self.assertEqual(len(outside), allowed_outside[target], f"{target} 목록 밖 정답 엔드포인트 수")
            self.assertEqual([(i.key, e.path) for i in loaded.applicable() for e in i.endpoints if not listed(e)], [],
                             f"{target} 적용 정답 엔드포인트가 목록 밖")

    def test_merged_endpoint_list_names_the_source_of_every_item(self):
        # 합친 목록(crAPI)은 항목마다 출처 종류를 남긴다. 공식 명세의 항목은 전부 라우트 소스에도 있어야 한다(읽기 누락 감지).
        doc = json.loads((REPO / "evaluation-gt" / "crapi" / "endpoints.json").read_text(encoding="utf-8"))
        self.assertEqual(doc["source"]["kind"], "merged")
        kinds = [part["kind"] for part in doc["source"]["parts"]]
        self.assertEqual(kinds[0], "openapi")
        for e in doc["endpoints"]:
            self.assertTrue(e["sources"] and set(e["sources"]) <= set(kinds), e)
        self.assertEqual([e for e in doc["endpoints"] if e["sources"] == ["openapi"]], [])
        self.assertGreater(sum(1 for e in doc["endpoints"] if "openapi" not in e["sources"]), 0)


if __name__ == "__main__":
    unittest.main()

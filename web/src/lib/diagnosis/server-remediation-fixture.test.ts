import { describe, expect, it } from "vitest";

import { diagnosticOutcome } from "./diagnostic-results";
import { parseRemediationData } from "./remediation";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

// 서버가 실제로 만든 조치 자료 응답(GET /api/report/diagnostic/remediation)이다. Go 시험 TestServerRemediationReportFixture
// (server/diagnostic_remediation_fixture_test.go)가 E③ 확정 판정 · 저장한 조치 · 후속 실행(fixed)이 있는 회차로 뽑고, 서버
// 모양이 이 파일과 다르면 그 시험이 깨진다. 다시 뽑은 파일을 이 파서가 받지 못하면 여기서 깨진다(12/2 #1097: 서버가
// product-verdict 행을 더했는데 파서가 거부해 보고서가 통째로 안 열렸다). 손으로 고치지 않는다.
const raw: unknown = JSON.parse(
  readFileSync(resolve(process.cwd(), "src/lib/diagnosis/__fixtures__/server-remediation.json"), "utf8"),
);

const ids = (raw as { entries: { entry_id: string }[] }).entries.map((e) => e.entry_id);
const task = String((raw as { task_id: number }).task_id);

describe("서버 실제 조치 자료 응답", () => {
  it("파서가 통째로 받는다 — 후보 · 발견 행과 제품 확정 판정 행을 갈라 읽는다", () => {
    const data = parseRemediationData(raw, task);
    const product = ids.filter((id) => id.startsWith("product-verdict-"));
    expect(product.length).toBeGreaterThan(0);
    expect(data.entries.map((e) => e.entry_id).sort()).toEqual(ids.filter((id) => !product.includes(id)).sort());
    expect((data.product_entries ?? []).map((e) => e.entry_id).sort()).toEqual(product.sort());
  });

  it("제품 확정 판정 행은 확정 · 조치 가능 · 저장한 조치가 결속된 채로 남는다", () => {
    const data = parseRemediationData(raw, task);
    for (const entry of data.product_entries ?? []) {
      expect(entry.outcome).toBe("confirmed");
      expect(entry.available).toBe(true);
      expect(entry.record?.stale).toBe(false);
      expect(entry.record?.bundle?.finding_id).toBe(entry.entry_id);
    }
  });

  it("후보 · 발견 행은 결과 불명으로 떨어지지 않는다", () => {
    const data = parseRemediationData(raw, task);
    expect(data.entries.length).toBeGreaterThan(0);
    for (const entry of data.entries) expect(diagnosticOutcome(entry)).not.toBe("unknown");
  });
});

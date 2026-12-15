import { afterEach, describe, expect, it, vi } from "vitest";

import { readFileSync } from "node:fs";
import { resolve } from "node:path";

vi.mock("@/lib/diagnosis/api", async (original) => ({
  ...(await original<typeof import("@/lib/diagnosis/api")>()),
  apiFetch: vi.fn(),
}));

import { apiFetch } from "@/lib/diagnosis/api";

import { fetchRemediation } from "../live/api";

// 서버가 실제로 만든 조치 자료 응답(lib/diagnosis/server-remediation-fixture.test.ts 와 같은 파일, 손으로 고치지 않는다)
const SERVER = JSON.parse(
  readFileSync(resolve(process.cwd(), "src/lib/diagnosis/__fixtures__/server-remediation.json"), "utf8"),
) as { task_id: number; entries: { entry_id: string }[] };

afterEach(() => vi.mocked(apiFetch).mockReset());

describe("보고서 조치 자료 읽기(fetchRemediation)", () => {
  it("제품 E③ 확정 행(product_entries)도 넘긴다 — 이행점검 탭 프로그램 재현 칸이 이 행으로 조치를 고른다(12/15)", async () => {
    vi.mocked(apiFetch).mockResolvedValue(SERVER);
    const data = await fetchRemediation(String(SERVER.task_id));
    const product = SERVER.entries.map((e) => e.entry_id).filter((id) => id.startsWith("product-verdict-"));
    expect(product.length).toBeGreaterThan(0);
    expect((data.product_entries ?? []).map((e) => e.entry_id)).toEqual(product);
    // 취약점 목록 줄(entries)에는 제품 행을 섞지 않는다
    expect(data.entries.map((e) => e.entry_id)).not.toContain(product[0]);
  });

  it("모델이 쓴 글(제목, 요약, 조치)의 가운뎃점은 쉼표로, 근거 원문은 그대로 (사용자 12/15)", async () => {
    const DOT = "\u00b7";
    const entry = {
      ...SERVER.entries[0],
      title: `비밀번호${DOT}이메일 ${DOT} admin 노출`,
      summary: `요청${DOT}응답`,
      remediation: `c${DOT}d`,
      evidence: `raw${DOT}body`,
    };
    vi.mocked(apiFetch).mockResolvedValue({ ...SERVER, entries: [entry] });
    const [got] = (await fetchRemediation(String(SERVER.task_id))).entries;
    expect(got.title).toBe("비밀번호, 이메일, admin 노출");
    expect([got.summary, got.remediation]).toEqual(["요청, 응답", "c, d"]);
    expect(got.evidence).toBe(`raw${DOT}body`);
  });
});

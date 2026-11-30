import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { downloadDiagnostic } from "../live/api";
import { Download } from "../views/live/UrlLiveLive";

vi.mock("../live/api", async (original) => ({
  ...(await original<typeof import("../live/api")>()),
  downloadDiagnostic: vi.fn(),
}));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});
it("shows progress and completion on the chosen Word download", async () => {
  let finish!: () => void;
  vi.mocked(downloadDiagnostic).mockImplementation(
    () =>
      new Promise<void>((resolve) => {
        finish = resolve;
      }),
  );
  render(<Download taskId="42" />);
  fireEvent.click(screen.getByRole("button", { name: "Word 보고서" }));
  expect(screen.getByRole("button", { name: "Word 보고서 내려받는 중…" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "HTML 보고서" })).toBeDisabled();
  expect(downloadDiagnostic).toHaveBeenCalledWith("42", expect.any(AbortSignal), "docx");
  finish();
  expect(await screen.findByRole("status")).toHaveTextContent("Word 보고서 파일을 저장했습니다.");
});

// 공유용 사본은 없다(DLP 폐기 ⑥-2a): 내려받기 버튼은 HTML · Word 보고서 둘뿐이고 이름에 공개 범위를 붙이지 않는다.
it("offers only the internal report downloads", () => {
  render(<Download taskId="42" />);
  expect(screen.queryByRole("button", { name: /공유용/ })).toBeNull();
  expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["HTML 보고서", "Word 보고서"]);
});

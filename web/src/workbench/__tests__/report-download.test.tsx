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
  fireEvent.click(screen.getByRole("button", { name: "Word 내부 상세" }));
  expect(screen.getByRole("button", { name: "Word 내부 상세 내려받는 중…" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "내부 상세 사본" })).toBeDisabled();
  expect(downloadDiagnostic).toHaveBeenCalledWith("42", expect.any(AbortSignal), "docx");
  finish();
  expect(await screen.findByRole("status")).toHaveTextContent("Word 내부 상세 파일을 저장했습니다.");
});

// 공유용 사본은 없다(DLP 폐기 ⑥-2a): 내려받기 버튼은 내부 상세 HTML · Word 둘뿐이다.
it("offers only the internal report downloads", () => {
  render(<Download taskId="42" />);
  expect(screen.queryByRole("button", { name: /공유용/ })).toBeNull();
  expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["내부 상세 사본", "Word 내부 상세"]);
});

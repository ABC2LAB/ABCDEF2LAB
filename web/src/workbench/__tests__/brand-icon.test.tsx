import "@testing-library/jest-dom/vitest";

import { render } from "@testing-library/react";
import { expect, it } from "vitest";

import { BrandMark } from "../ui/icons";
import { readFileSync } from "node:fs";
import { join } from "node:path";

it("브라우저 탭 아이콘(app/icon.svg)은 레일 로고(BrandMark)와 같은 진돗개 실루엣 — 로고를 바꾸면 둘 다(사용자 11/30)", () => {
  const { container } = render(<BrandMark />);
  const d = container.querySelector("path")?.getAttribute("d");
  expect(d).toBeTruthy();
  const icon = readFileSync(join(__dirname, "../../app/icon.svg"), "utf8");
  const paths = [...icon.matchAll(/\sd="([^"]+)"/g)].map((m) => m[1]);
  expect(paths).toEqual([d]);
});

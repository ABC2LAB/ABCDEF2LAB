import { expect, it } from "vitest";

import { readFileSync } from "node:fs";
import { join } from "node:path";

const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

it("본문 칸(.vm)은 스크롤 막대 자리를 늘 비워 둔다 — 내용 길이가 바뀌어도 폭이 그대로(자산 탐색 기록 보기 전환이 좌우로 흔들림, 사용자 11/30)", () => {
  const vm = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".vm");
  expect(vm?.[2]).toMatch(/scrollbar-gutter:\s*stable/);
});

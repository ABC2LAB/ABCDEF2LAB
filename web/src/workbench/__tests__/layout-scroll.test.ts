import { expect, it } from "vitest";

import { readFileSync } from "node:fs";
import { join } from "node:path";

const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

it("본문 칸(.vm)은 스크롤 막대 자리를 늘 비워 둔다 — 내용 길이가 바뀌어도 폭이 그대로(자산 탐색 기록 보기 전환이 좌우로 흔들림, 사용자 11/30)", () => {
  const vm = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".vm");
  expect(vm?.[2]).toMatch(/scrollbar-gutter:\s*stable/);
});

it("점검 중 발견한 취약점 목록(.lfinds)은 높이를 묶고 안에서 스크롤한다 — 줄이 늘어도 아래 에이전트 활동을 밀지 않는다(사용자 12/02)", () => {
  const list = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".lfinds");
  expect(list?.[2]).toMatch(/max-height:\s*calc\(var\(--lfind-row-h\)\s*\*\s*4\.5\)/);
  expect(list?.[2]).toMatch(/overflow-y:\s*auto/);
  // 줄 높이 어림값이 있어야 네 줄 반이 된다
  expect(list?.[2]).toMatch(/--lfind-row-h:\s*\d+px/);
});

it("점검 진행 '지금' 카드의 하는 일 글(.lcard-task)은 한 줄로 줄인다 — 긴 계획 제목이 꺾이거나 밖으로 나가지 않는다(사용자 12/02)", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".lcard-task");
  expect(rule?.[2]).toMatch(/white-space:\s*nowrap/);
  expect(rule?.[2]).toMatch(/text-overflow:\s*ellipsis/);
  expect(rule?.[2]).toMatch(/overflow:\s*hidden/);
  // 줄어들 수 있어야 … 이 생긴다(flex 칸 안)
  expect(rule?.[2]).toMatch(/min-width:\s*0/);
});

it("범위 확인 경로 칸의 메서드 · '승인/제외' 표시는 줄어들지 않고 한 줄 — 긴 경로에서 '승인'이 두 줄로 꺾이지 않게(사용자 12/07)", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === sel)?.[2] ?? "";
  for (const sel of [".pp .pf", ".pp .pm"]) {
    expect([sel, rule(sel)]).toEqual([sel, expect.stringMatching(/flex:\s*none/)]);
    expect([sel, rule(sel)]).toEqual([sel, expect.stringMatching(/white-space:\s*nowrap/)]);
  }
  // 줄어드는 건 경로 글자뿐(넘치면 …)
  expect(rule(".pp .pt")).toMatch(/text-overflow:\s*ellipsis/);
});

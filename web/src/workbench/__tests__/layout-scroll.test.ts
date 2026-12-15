import { expect, it } from "vitest";

import { readFileSync } from "node:fs";
import { join } from "node:path";

const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

it("승인 요청 줄의 메서드 + 경로는 한 줄로 다 보이고, 남는 폭은 계획 글이 먼저 내준다(사용자 12/15 — 경로가 세 줄로 꺾임)", () => {
  const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)];
  const ruleOf = (sel: string) =>
    rules.find(([, s]) => s.split(",").some((one) => one.replace(/\s+/g, " ").trim() === sel))?.[2] ?? "";
  const path = ruleOf(".apq-row .p");
  expect(path).toMatch(/white-space:\s*nowrap/);
  expect(path).toMatch(/text-overflow:\s*ellipsis/);
  expect(path).not.toMatch(/overflow-wrap:\s*anywhere/);
  // 계획 글은 폭 0 에서 시작해 남는 자리만 쓴다(긴 계획 글이 경로를 밀어 꺾지 않게)
  expect(ruleOf(".apq-plan")).toMatch(/flex:\s*1 1 0(?:px|%)?\s*;/);
  for (const sel of [".apq-row > .m", ".apq-row > .tag", ".apq-at"]) expect(ruleOf(sel)).toMatch(/flex:\s*none/);
});
it("취약점 상세 AI 분석 문장은 띄어쓰기 없는 긴 값도 칸 안에서 줄을 바꾼다(사용자 12/15 — 오른쪽 패널 밖으로 튀어나옴)", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".isec .ai-sum p");
  expect(rule?.[2]).toMatch(/overflow-wrap:\s*anywhere/);
});
it("범위 확인 묶음 카드는 경로를 다 보인다 — 칸 높이를 묶어 마지막 줄이 반쯤 잘리지 않게(사용자 12/15)", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".pills");
  expect(rule?.[2]).toBeDefined();
  expect(rule?.[2]).not.toMatch(/max-height/);
  expect(rule?.[2]).not.toMatch(/overflow-y:\s*auto/);
});
it("전송 통제 흐름 결과 딱지는 같은 폭, 글자 가운데(사용자 12/15 — 보냄과 자동 차단 크기 맞춤)", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) =>
    sel.split(",").some((x) => x.trim() === ".ef-res > .tag"),
  );
  // 머리 '결과' 글도 같은 폭에 가운데(사용자 12/15 '위치 맞춰')
  expect(rule?.[1]).toMatch(/\.ef-res-h/);
  const head = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".ef-res-h");
  expect(head?.[2]).toMatch(/text-align:\s*center/);
  expect(rule?.[2]).toMatch(/width:\s*80px/);
  expect(rule?.[2]).toMatch(/justify-content:\s*center/);
  expect(rule?.[2]).toMatch(/flex:\s*none/);
});
it("취약점 상태 카드 이행점검 줄은 위에 붙여 맞춘다 — 실패 글이 버튼 밑에 생겨도 버튼이 위로 올라가지 않는다(사용자 12/15)", () => {
  const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)];
  const row = rules.find(([, sel]) => sel.trim() === ".frows > div.fix-row");
  expect(row?.[2]).toMatch(/align-items:\s*flex-start/);
  // 이름 줄 높이 = 작은 버튼 높이(.btn.sm 28px)라 첫 줄은 가운데로 보인다
  const dt = rules.find(([, sel]) => sel.trim() === ".frows > div.fix-row > dt");
  expect(dt?.[2]).toMatch(/line-height:\s*28px/);
});
it("전송 통제 흐름 오른쪽 패널 제목은 띄어쓰기 없는 긴 경로도 줄을 바꾼다(사용자 12/15 — 옆으로 튀어나옴)", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".ef-title");
  expect(rule?.[2]).toMatch(/overflow-wrap:\s*anywhere/);
  expect(rule?.[2]).toMatch(/word-break:\s*break-all/);
});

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

it("점검별 대시보드 원 카드 줄(.drings)은 본문 칸 폭으로 칸 수를 줄인다 — 창 폭 기준이면 패널이 있을 때 카드가 좁아져 범례가 밀렸다(사용자 12/06)", () => {
  const raw = readFileSync(join(__dirname, "../workbench.module.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const blocks = [...raw.matchAll(/@(media|container)\s*\(max-width:\s*(\d+)px\)\s*\{([\s\S]*?)\n\}/g)];
  const rings = blocks.filter(([, , , body]) => /\.drings\s*\{/.test(body));
  // 창 폭(@media) 규칙은 없고, 본문 칸(@container) 규칙만 있다
  expect(rings.filter(([, kind]) => kind === "media")).toHaveLength(0);
  const cols = (w: number) => {
    const hit = rings.filter(([, , max]) => w <= Number(max)).sort((a, b) => Number(a[2]) - Number(b[2]))[0];
    const m = hit?.[3].match(/\.drings\s*\{[^}]*grid-template-columns:\s*([^;]+);/);
    return m ? m[1].trim() : "repeat(4, minmax(0, 1fr))";
  };
  // 카드 하나가 280px 쯤 되어야 원 · 범례가 들어간다: 네 칸은 1180px 넘을 때만
  expect(cols(1200)).toBe("repeat(4, minmax(0, 1fr))");
  expect(cols(1100)).toBe("repeat(2, minmax(0, 1fr))");
  expect(cols(760)).toBe("repeat(2, minmax(0, 1fr))");
  expect(cols(520)).toBe("minmax(0, 1fr)");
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

it("탭 줄(.seg-tabs) · 단계 줄(.ph)은 고른 칸도 굵기가 같다 — 누를 때 글꼴이 바뀐 것처럼 보이지 않게(사용자 12/07)", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, x]) => x.trim() === sel)?.[2] ?? "";
  for (const [base, picked] of [
    [".seg-tabs button", '.seg-tabs button[aria-selected="true"]'],
    [".ph", '.ph[aria-current="step"]'],
  ]) {
    expect([base, rule(base)]).toEqual([base, expect.stringMatching(/font-weight:\s*500/)]);
    expect([picked, rule(picked)]).toEqual([picked, expect.not.stringMatching(/font-weight/)]);
    // 고른 칸은 글자색 · 밑줄로 가른다
    expect([picked, rule(picked)]).toEqual([picked, expect.stringMatching(/border-bottom-color:\s*var\(--accent\)/)]);
  }
});

it("고르면 굵어지는 규칙이 없다 — 레일 점검 줄 · 둥근 전환 · 거르기 버튼 · 목표 고르기 · 기록 전환 글자 · 활동 세션 줄(사용자 12/07 '바뀌는 것들 다')", () => {
  const picked = /aria-(selected|pressed|current)|:checked/;
  const bold = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter(([, sel, body]) => picked.test(sel) && /font-weight/.test(body))
    .map(([, sel]) => sel.trim());
  expect(bold).toEqual([]);
});

it("URL 인증 상자의 동의 체크 줄 묶음(.v-checks)은 줄 사이를 붙인다 — 상자 칸 사이 간격보다 좁게(사용자 12/14)", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === sel)?.[2] ?? "";
  const gap = (body: string) => Number(/(?:^|;)\s*gap:\s*(\d+)px/.exec(body)?.[1] ?? Number.NaN);
  expect(gap(rule(".v-checks"))).toBeLessThan(gap(rule(".verify .fsec-b")));
});

it("헤더 / 본문 칸의 이유 글이 칸 첫 줄이면 위 여백이 없다 — 자물쇠 아이콘과 높이가 맞는다(사용자 12/14)", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === sel)?.[2] ?? "";
  expect(rule(".cb-why")).toMatch(/margin-top:\s*4px/);
  expect(rule(".cb-none > .cb-why")).toMatch(/margin-top:\s*0(px)?\s*;/);
});

it("새 점검 제목은 두 단 폼의 단 폭으로 가운데 여백을 셈한다 — 옛 한 단 폭(760px)으로 세면 제목이 폼 왼쪽 끝보다 밀렸다(사용자 12/15)", () => {
  const two = css.match(/@container \(min-width: 680px\) \{\s*\.nform > \* \{\s*max-width:\s*(\d+)px;/);
  expect(two?.[1]).toBeTruthy();
  const head = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(
    ([, sel, body]) => sel.trim() === '.app .view[data-view="new"] .vh' && /padding-left/.test(body),
  );
  const col = head?.[2].match(/- 56px - (\d+)px\) \/ 2/);
  expect(col?.[1]).toBe(two?.[1]);
});

it("'사이트 주소' 줄 오른쪽 끝 [URL 인증]은 작은 버튼이고, 줄을 버튼 높이로 잡아 인증되어 사라져도 밑 칸이 그대로다. 폭은 주소 칸에 맞춘다(사용자 12/15)", () => {
  const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)];
  // 쉼표로 묶인 선택자 중 하나가 sel 인 규칙
  const ruleOf = (sel: string) =>
    rules.find(([, s]) => s.split(",").some((one) => one.replace(/\s+/g, " ").trim() === sel))?.[2] ?? "";
  const height = (body: string) => Number(/(?:^|;)\s*height:\s*(\d+)px/.exec(body)?.[1] ?? Number.NaN);
  const minHeight = (body: string) => Number(/(?:^|;)\s*min-height:\s*(\d+)px/.exec(body)?.[1] ?? Number.NaN);
  const fontSize = (body: string) => Number(/(?:^|;)\s*font-size:\s*([\d.]+)px/.exec(body)?.[1] ?? Number.NaN);
  const button = ruleOf(".lblrow-act > .consent-slot > .btn");
  // 다른 작은 버튼(.btn.sm)과 같은 크기, 줄 오른쪽 끝
  expect(height(button)).toBe(28);
  expect(height(button)).toBe(height(ruleOf(".btn.sm")));
  expect(fontSize(button)).toBe(fontSize(ruleOf(".btn.sm")));
  expect(button).toMatch(/margin-left:\s*auto/);
  // 줄 높이는 처음부터 버튼 높이 — 버튼이 사라져도(인증됨 / TXT 대기) 줄 높이가 같다
  expect(minHeight(ruleOf(".lblrow-act"))).toBe(height(button));
  // 폭은 주소 칸과 같아 버튼 오른쪽 끝이 주소 칸 오른쪽 끝에 맞는다
  expect(ruleOf(".nform .lblrow-act")).toMatch(/max-width:\s*var\(--field-w\)/);
  expect(ruleOf(".nform .inp")).toMatch(/max-width:\s*var\(--field-w\)/);
  // 섹션 제목 줄, 주소 칸 줄엔 더는 그리지 않는다. 다른 칸 이름 줄(.lblrow)은 딱지 높이 그대로
  expect(ruleOf(".fsec-hact > .consent-slot > .btn")).toBe("");
  expect(ruleOf(".nform .urlrow > .consent-slot > .btn")).toBe("");
  expect(ruleOf(".lblrow .btn")).toBe("");
  expect(minHeight(ruleOf(".lblrow"))).toBe(22);
});

it("승인된 대상 줄([승인 철회])은 주소 칸에서 8px 떨어진다 — 미인증 줄은 그대로 붙어 있다(사용자 12/15 '살짝 아래로')", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === sel)?.[2] ?? "";
  const gap = (body: string) => Number(/(?:^|;)\s*gap:\s*(\d+)px/.exec(body)?.[1] ?? Number.NaN);
  const top = (body: string) => Number(/(?:^|;)\s*margin-top:\s*(-?\d+)px/.exec(body)?.[1] ?? Number.NaN);
  const groupGap = gap(rule(".fgrp.fgrid .fsec-b"));
  expect(groupGap + top(rule(".tgt.tgt-ok"))).toBe(8);
  expect(groupGap + top(rule(".tgt"))).toBe(0);
});

it("보고서 회차 요약 칸은 있는 칸이 폭을 똑같이 나눠 끝까지 채운다 — 칸 수를 박은 틀이 없다(사용자 12/15 '오른쪽 너무 빔')", () => {
  const rule = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === ".rstats")?.[2] ?? "";
  expect(rule).toMatch(/grid-auto-flow:\s*column/);
  expect(rule).toMatch(/grid-auto-columns:\s*minmax\(0,\s*1fr\)/);
  expect(rule).not.toMatch(/grid-template-columns/);
});

it("보고서 회차 요약 글자는 이름 12.5px, 값 20px, 보조 12px 이상이다(사용자 12/15 '글자가 좀 작은 거 같은데')", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === sel)?.[2] ?? "";
  const size = (body: string) => Number(/(?:^|;)\s*font-size:\s*([\d.]+)px/.exec(body)?.[1] ?? Number.NaN);
  expect(size(rule(".rstat-k"))).toBeGreaterThanOrEqual(12.5);
  expect(size(rule(".rstat-v"))).toBeGreaterThanOrEqual(20);
  expect(size(rule(".rstat-note"))).toBeGreaterThanOrEqual(12);
});

it("보고서 취약점 제목 밑 '취약점 개요 / URL / 보안대책' 표는 폭 전체, 빈 머리 줄은 숨기고 왼쪽 이름 칸은 짙은 바탕(사용자 12/15 양식)", () => {
  const rule = (sel: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, s]) => s.trim() === sel)?.[2] ?? "";
  expect(rule(".pocbox .md h2 + table")).toMatch(/width:\s*100%/);
  expect(rule(".pocbox .md h2 + table thead")).toMatch(/display:\s*none/);
  expect(rule(".pocbox .md h2 + table td:first-child")).toMatch(/background:\s*var\(--well\)/);
});

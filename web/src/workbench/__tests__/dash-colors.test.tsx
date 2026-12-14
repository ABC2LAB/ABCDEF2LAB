// 색 통일(사용자 11/30, dataviz 스킬): 위험도 원형 · 막대는 딱지와 같은 색 집안(심각 빨강 · 높음 분홍 · 중간 주황 · 낮음 노랑), 전송 통제 막음은
// 위험도와 다른 색, 두 대시보드의 판정 색이 같다. 값 자체는 스킬 검증기로 골랐다 — 여기서는 그 약속이 깨지지 않게만 본다
import "@testing-library/jest-dom/vitest";

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";

import { DonutLegend, sevParts, type Vuln } from "../views/live/DashOverview";
import { hatchFill, Ring, RingCard } from "../views/live/dashRings";
import s from "../workbench.module.css";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const css = readFileSync(join(__dirname, "../workbench.module.css"), "utf8");
/** 선택자 덩어리 안의 --이름: 값 */
function tokens(selector: string): Record<string, string> {
  const at = css.indexOf(`${selector} {`);
  expect(at, selector).toBeGreaterThanOrEqual(0);
  const body = css.slice(at, css.indexOf("\n}", at));
  return Object.fromEntries([...body.matchAll(/^\s*(--[\w-]+):\s*([^;]+);/gm)].map((m) => [m[1], m[2].trim()]));
}
const base = tokens(".root");
const darkOs = tokens('  .root:not([data-theme="light"])');
const darkSet = tokens('.root[data-theme="dark"]');
const SEVS = ["lo", "mid", "hi", "crit"] as const;

afterEach(cleanup);

it("원형 · 막대 심각은 딱지 심각 바탕 그대로(빨강)이고 어두운 화면도 따로 덮어쓰지 않는다 — 높음 · 중간 · 낮음은 서로 다른 값", () => {
  expect(base["--ring-crit"]).toBe("var(--sev-crit-bg)");
  for (const t of [darkOs, darkSet]) expect(t["--ring-crit"]).toBeUndefined();
  for (const t of [base, darkOs]) {
    const ring = SEVS.filter((k) => k !== "crit").map((k) => t[`--ring-${k}`]);
    expect(new Set([...ring, t["--sev-crit-bg"]]).size).toBe(SEVS.length);
  }
  for (const k of ["--ring-hi", "--ring-mid", "--ring-lo", "--ring-allow", "--ring-block", "--ring-explore"])
    expect(darkSet[k], k).toBe(darkOs[k]);
});

it("전송 통제 막음 · 허용 · 탐색 방문은 위험도 색과 겹치지 않고, 통합 대시보드도 같은 허용 색을 쓴다", () => {
  for (const t of [base, darkOs]) {
    const sev = [t["--sev-crit-bg"], ...SEVS.filter((k) => k !== "crit").map((k) => t[`--ring-${k}`])];
    for (const k of ["--ring-block", "--ring-allow", "--ring-explore"]) expect(sev).not.toContain(t[k]);
  }
  expect(css).not.toContain("--ov-allow");
  expect(css).toMatch(/\.ov-ea \{\s*background: var\(--ring-allow\);/);
});

it("원 조각 hatch 는 같은 색 빗금(패턴)으로 그리고 범례 칸도 빗금이다", () => {
  render(
    <RingCard
      title="판정"
      ring={
        <Ring
          segs={[
            { key: "c", label: "확정", value: 1, color: "var(--accent)" },
            { key: "r", label: "검토 필요", value: 2, color: "var(--accent)", hatch: true },
          ]}
          total={3}
          center={3}
          caption="전체"
          label="판정 3"
        />
      }
      legend={[
        { key: "c", label: "확정", value: 1, color: "var(--accent)" },
        { key: "r", label: "검토 필요", value: 2, color: "var(--accent)", hatch: true },
      ]}
    />,
  );
  const img = screen.getByRole("img", { name: "판정 3" });
  const arcs = [...img.querySelectorAll("circle")].filter((c) => c.querySelector("title"));
  expect(arcs.map((c) => c.getAttribute("stroke"))).toEqual([
    "var(--accent)",
    expect.stringMatching(/^url\(#dring-hatch-.+-r\)$/),
  ]);
  const id = (arcs[1]?.getAttribute("stroke") ?? "").slice(5, -1);
  expect(img.querySelector(`pattern[id="${id}"]`)).not.toBeNull();
  const sw = [...document.querySelectorAll("li i")] as HTMLElement[];
  expect(sw[0]?.style.background).toBe("var(--accent)");
  expect(sw[1]?.getAttribute("style")).toContain("repeating-linear-gradient");
  expect(hatchFill("red")).toContain("color-mix(in srgb, red 22%, var(--bg))");
});

it("원형 범례: 통합 대시보드는 조각 색 점 + 위험도 이름 + 수 줄(사용자 12/01 예시), 점검별은 위험도 딱지 + 수", () => {
  const v = (sev: Vuln["sev"], verdict: Vuln["verdict"] = "c"): Vuln => ({
    key: sev,
    title: sev,
    sev,
    verdict,
    entry: null,
    fix: false,
    at: "x",
    where: null,
  });
  // 미평가인 확정(E③ 확정 단계 판정 — 위험도가 없다)은 범례 끝에 '위험도 미평가'로 센다(12/02 — 확정 수와 맞게)
  render(<DonutLegend parts={sevParts([v("crit"), v("none")])} />);
  expect(screen.getAllByRole("listitem").map((r) => r.textContent)).toEqual([
    "심각1",
    "높음0",
    "중간0",
    "낮음0",
    "위험도 미평가1",
  ]);
  cleanup();
  render(<DonutLegend parts={sevParts([v("crit"), v("hi"), v("hi"), v("lo"), v("none", "r")])} />);
  const rows = screen.getAllByRole("listitem");
  // 결론 없는 위험도 미평가(검토 필요 · 판단 불가)는 통합 대시보드 범례에 없다(사용자 12/01). 정보성 등급은 화면에 없다(사용자 12/02)
  expect(rows.map((r) => r.textContent)).toEqual(["심각1", "높음2", "중간0", "낮음1"]);
  // 딱지가 아니라 점 + 이름, 점 색 = 원형 조각 색
  expect(rows[0]?.querySelector(`.${s.sev}`)).toBeNull();
  expect((rows[0]?.querySelector(`.${s["ov-dldot"]}`) as HTMLElement).style.background).toBe("var(--ring-crit)");
  expect((rows[1]?.querySelector(`.${s["ov-dldot"]}`) as HTMLElement).style.background).toBe("var(--ring-hi)");
  cleanup();
  render(
    <RingCard
      title="위험도"
      ring={null}
      legend={[
        { key: "hi", label: "높음", value: 2, color: "var(--ring-hi)", tag: <span className={s.sev}>높음</span> },
      ]}
    />,
  );
  const li = screen.getByRole("listitem");
  expect(li.querySelector(`.${s.sev}`)).toHaveTextContent("높음");
  expect(li.querySelector("i")).toBeNull();
});

it("위험도 딱지 범례는 수를 딱지 바로 옆에 두고 그 묶음을 오른쪽 끝에 붙인다(두 칸 격자, 사용자 12/07) — 다른 범례는 그대로", () => {
  const sev = (k: string, label: string, n: number) => ({
    key: k,
    label,
    value: n,
    color: `var(--ring-${k})`,
    tag: <span className={s.sev}>{label}</span>,
  });
  render(<RingCard title="위험도" ring={null} legend={[sev("crit", "심각", 0), sev("hi", "높음", 3)]} />);
  const list = screen.getByRole("list");
  expect(list.className).toMatch(/dring-tl/);
  cleanup();
  render(
    <RingCard title="판정" ring={null} legend={[{ key: "c", label: "확정", value: 1, color: "var(--accent)" }]} />,
  );
  expect(screen.getByRole("list").className).not.toMatch(/dring-tl/);
  const rule = (sel: string) =>
    [...css.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(
      ([, x]) => x.trim() === sel,
    )?.[2] ?? "";
  expect(rule(".dring-l.dring-tl")).toMatch(/grid-template-columns:\s*max-content max-content/);
  expect(rule(".dring-l.dring-tl")).toMatch(/justify-content:\s*end/);
  // 딱지는 같은 폭으로 늘어나니 글자는 딱지 가운데(사용자 12/07)
  expect(rule(".dring-l.dring-tl .sev")).toMatch(/justify-content:\s*center/);
  expect(rule(".dring-l.dring-tl b")).toMatch(/margin-left:\s*0/);
});

it("위험도 딱지 칸은 가장 긴 딱지('위험도 미평가', 점 포함 약 94px)가 들어가는 폭 — 이행점검 표 · 전체 취약점 표, 좁은 폭 포함(사용자 11/30)", () => {
  // 이행점검 표 위험도 칸이 76px(좁은 폭 64px)이라 '위험도 미평가' 딱지가 취약점 제목을 덮었다
  const MIN_SEV_COL = 96;
  for (const cls of ["fu-row", "ov-vrow"]) {
    const firsts = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
      .filter(([, sel]) => sel.split(",").some((one) => one.trim() === `.${cls}`))
      .flatMap(([, , body]) => [...body.matchAll(/grid-template-columns:\s*(\d+)px/g)].map((m) => Number(m[1])));
    expect([cls, firsts.length > 0]).toEqual([cls, true]);
    for (const w of firsts) expect([cls, w >= MIN_SEV_COL]).toEqual([cls, true]);
  }
});

it("이행점검 담당자 표와 프로그램 재현 표는 같은 칸 격자 — 셋째 칸은 '프로그램: 다시 재현됨'이 드는 128px(사용자 12/15 '칸 맞춰')", () => {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const grids = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(
    ([sel, , body]) => /grid-template-columns/.test(body) && /\.fu-(row|th)\b/.test(sel),
  );
  // 표마다 따로 둔 격자(.fu-row.무엇)가 없다: 넓은 폭 하나, 좁은 폭 하나
  expect(grids).toHaveLength(2);
  for (const [, sel, body] of grids) {
    expect(sel.split(",").map((one) => one.trim())).toEqual([".fu-th", ".fu-row"]);
    const cols = (/grid-template-columns:\s*([^;]+);/.exec(body)?.[1] ?? "")
      .replace(/minmax\([^)]*\)/g, "M")
      .split(/\s+/);
    expect(cols[2]).toBe("128px");
  }
});

it("위험도 딱지는 보고서 목록 · 이행점검 표 · 전체 취약점 표에서 칸을 채우고 글자 가운데 — 높음 · 위험도 미평가가 같은 자리(사용자 11/30)", () => {
  // 주석이 선택자 앞에 붙어 있어 지우고 본다
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const block = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) =>
    sel.split(",").some((one) => one.trim() === ".lfind-row > .sev"),
  );
  const sels = (block?.[1] ?? "").split(",").map((one) => one.trim());
  for (const want of [".frow > .sev", ".fu-sevc > .sev", ".ov-vrow > .sev"]) expect(sels).toContain(want);
  expect(block?.[2]).toMatch(/width:\s*100%/);
  expect(block?.[2]).toMatch(/justify-content:\s*center/);
});

it("전체 취약점 표의 판정 · 이행점검 딱지도 칸을 채우고 글자 가운데 — 확정 · 검토 필요, 점검 · 미점검이 같은 폭(사용자 11/30)", () => {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const block = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) =>
    sel.split(",").some((one) => one.trim() === ".ov-vrow > .vd"),
  );
  const sels = (block?.[1] ?? "").split(",").map((one) => one.trim());
  expect(sels).toContain(".ov-vrow > .tag");
  expect(block?.[2]).toMatch(/width:\s*100%/);
  expect(block?.[2]).toMatch(/justify-content:\s*center/);
  expect(block?.[2]).not.toMatch(/justify-self:\s*start/);
});

it("취약점 목록 줄의 판정 딱지도 칸을 채우고 글자 가운데 — 판정 칸이 고정 폭이라 확정 · 검토 필요가 같은 자리(사용자 12/01)", () => {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const blocks = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, sel, body]) => [sel.trim(), body] as const);
  const of = (want: string) => blocks.filter(([sel]) => sel.split(",").some((one) => one.trim() === want));
  // 줄 격자(넓은 폭 · 좁은 폭 둘 다): 마지막 칸(판정)이 auto 가 아니라 고정 폭
  const grids = of(".frow")
    .map(([, body]) => /grid-template-columns:\s*([^;]+);/.exec(body)?.[1]?.trim())
    .filter((v): v is string => !!v);
  expect(grids).toHaveLength(2);
  for (const g of grids) expect(g).toMatch(/\s\d+px$/);
  const tag = of(".frow .fs > .vd");
  expect(tag).toHaveLength(1);
  expect(tag[0]?.[1]).toMatch(/width:\s*100%/);
  expect(tag[0]?.[1]).toMatch(/justify-content:\s*center/);
  // 딱지를 담는 칸이 오른쪽으로 붙으면(end) 딱지가 제 길이로 줄어든다
  const cell = of(".frow .fs").find(([, body]) => /justify-self/.test(body));
  expect(cell?.[1]).toMatch(/justify-self:\s*stretch/);
});

it("위험도 딱지는 어디서든 앞 점 없이 글자만(사용자 12/01 대시보드 표 → 12/02 모든 화면)", () => {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const sels = [...plain.matchAll(/([^{}]+)\{[^{}]*\}/g)].flatMap(([, sel]) => sel.split(",").map((one) => one.trim()));
  // 딱지 앞에 점을 그리는 규칙(.sev::before)과 그 점 색 변수가 남아 있지 않다 — 표 · 목록 · 상세 · 점검 중 목록 모두 같다
  expect(sels.filter((one) => /\.sev(\.[\w-]+)?::before$/.test(one))).toEqual([]);
  expect(plain).not.toMatch(/--sev-dot\s*:/);
});

it("전체 취약점 표의 대상 고르기 · 찾기는 오른쪽으로 밀지 않는다(왼쪽 맨 앞, 사용자 12/01)", () => {
  const plain = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const block = [...plain.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, sel]) => sel.trim() === ".ov-vfind");
  expect(block?.[2]).toBeDefined();
  expect(block?.[2]).not.toMatch(/margin-left:\s*auto/);
});

// 실행 실패 · 중지 · 결과 불명 사유(#979 B1, 계약 run-outcome-states §3.1)는 모두 화면 문구가 있다(사용자 11/29).
// 문구가 없으면 화면이 '서버 사유: stop_requested (stop_requested)'처럼 코드를 그대로 보이거나 '서버 사유 있음'만 보인다.

import { expect, it } from "vitest";

import { urlReasonLabel, urlReasonLabels } from "./diagnosis-url";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const root = join(process.cwd(), "..");

/** 계약 run-outcome-states §3.1 사유 표(`failed` · `unknown` · `cancelled` 줄)의 코드. `planning_task_*` 같은 묶음은 '*' 를 붙여 둔다 */
function contractCodes(): string[] {
  const doc = readFileSync(join(root, "docs/contracts/run-outcome-states.md"), "utf8");
  // §3.1 의 '| `state` | `reason_code` | 뜻 |' 표만 읽는다(§2 intent 결과 표의 `unknown` 줄과 섞이지 않게)
  const lines = doc.split("\n");
  const head = lines.findIndex((l) => l.startsWith("| `state` | `reason_code` |"));
  const codes = new Set<string>();
  for (const line of lines.slice(head + 2)) {
    if (!line.startsWith("|")) break;
    const m = /^\| `(failed|unknown|cancelled)` \|(.*)$/.exec(line);
    if (!m) continue;
    for (const c of m[2].matchAll(/`([a-z][a-z0-9_]*\*?)`/g)) codes.add(c[1]);
  }
  // 사유가 아니라 진단 로그 사건 이름
  codes.delete("run_finished");
  return [...codes];
}

/** URL 실행기가 상태에 싣는 사유(실패 · 결과 불명 · 원인 있는 중지) */
function runnerCodes(): string[] {
  const src = readFileSync(join(root, "cmd/first-controlled-diagnosis/url_preparation_runtime.go"), "utf8");
  const codes = new Set<string>();
  for (const m of src.matchAll(/(?:knownFailure|unknown)\("([a-z][a-z0-9_]*)"/g)) codes.add(m[1]);
  const stop = src.slice(src.indexOf("func urlStopReason("), src.indexOf("func urlOperatorStop("));
  for (const m of stop.matchAll(/return "([a-z][a-z0-9_]*)"/g)) codes.add(m[1]);
  for (const m of src.matchAll(/u\.ReasonCode = "([a-z][a-z0-9_]*)"/g)) codes.add(m[1]);
  return [...codes];
}

it("계약 사유 표의 실패 · 결과 불명 · 중지 사유는 모두 화면 문구가 있다(묶음 '*' 는 앞부분으로)", () => {
  const codes = contractCodes();
  expect(codes).toEqual(
    expect.arrayContaining([
      "stop_requested",
      "run_time_limit_reached",
      "planning_exploration_failed",
      "execution_closure_unconfirmed",
    ]),
  );
  expect(codes.length).toBeGreaterThan(20);
  const missing = codes.filter((c) =>
    c.endsWith("*") ? !urlReasonLabel(`${c.slice(0, -1)}example`) : !urlReasonLabel(c),
  );
  expect(missing).toEqual([]);
});

it("URL 실행기가 상태에 싣는 사유도 모두 화면 문구가 있다", () => {
  const codes = runnerCodes();
  expect(codes).toEqual(expect.arrayContaining(["target_ended", "progress_save_failed", "status_read_failed"]));
  expect(codes.filter((c) => !urlReasonLabel(c))).toEqual([]);
});

it("묶음 사유는 앞부분으로 문구를 고르고, 정확한 문구가 있으면 그것이 먼저다 · 모르는 코드는 없음", () => {
  expect(urlReasonLabel("closure_calls_missing")).toBe(urlReasonLabel("closure_anything_new"));
  expect(urlReasonLabel("planning_exploration_failed")).not.toBe(urlReasonLabel("planning_anything_new"));
  expect(urlReasonLabel("stop_requested")).toBe(urlReasonLabels.stop_requested);
  expect(urlReasonLabel("never_heard_of")).toBeUndefined();
  // 문구는 쉬운 한국어 한 문장이다(코드 · 괄호 없이)
  for (const c of [...contractCodes(), ...runnerCodes()].filter((x) => !x.endsWith("*"))) {
    const text = urlReasonLabel(c) as string;
    expect(text, c).toMatch(/[가-힣]/);
    expect(text, c).not.toMatch(/[()_]/);
  }
});

/** 회차 시작 때 E③ 리셋 게이트(CheckRunStart)와 대상 묶기(attachRun)가 회차 사유로 싣는 거절 사유 */
function startGateCodes(): string[] {
  const transport = readFileSync(join(root, "e3contract/transport.go"), "utf8");
  const values = new Map<string, string>();
  for (const m of transport.matchAll(/(Refuse[A-Za-z0-9]+)\s+StartRefusal = "([a-z][a-z0-9_]*)"/g))
    values.set(m[1], m[2]);
  const gate = transport.slice(transport.indexOf("func CheckRunStart("));
  const body = gate.slice(0, gate.indexOf("\n}\n"));
  const codes = new Set<string>();
  for (const m of body.matchAll(/return (Refuse[A-Za-z0-9]+)/g)) {
    const v = values.get(m[1]);
    if (v) codes.add(v);
  }
  const runtime = readFileSync(join(root, "cmd/first-controlled-diagnosis/product_e3_confirmation.go"), "utf8");
  const attach = runtime.slice(runtime.indexOf("func (p *productRuntime) attachRun("));
  for (const m of attach.slice(0, attach.indexOf("\n}\n")).matchAll(/return nil, "([a-z][a-z0-9_]*)"/g))
    codes.add(m[1]);
  return [...codes];
}

it("회차 시작 때 리셋 게이트 · 대상 묶기가 거절한 사유도 모두 화면 문구가 있다(코드 그대로 보이지 않게)", () => {
  const codes = startGateCodes();
  expect(codes).toEqual(
    expect.arrayContaining([
      "reset_confirmation_missing",
      "previous_markers_present",
      "reset_state_unavailable",
      "target_changed",
      "target_approval_changed",
    ]),
  );
  expect(codes.filter((c) => !urlReasonLabel(c))).toEqual([]);
  for (const c of codes) {
    expect(urlReasonLabel(c), c).toMatch(/[가-힣]/);
    expect(urlReasonLabel(c), c).not.toMatch(/[()_]/);
  }
});

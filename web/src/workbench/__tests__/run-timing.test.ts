import { describe, expect, it } from "vitest";

import { parseURLJob, type URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { dateTimeOf, fmtDur } from "../live/map";
import { runConfirmationView } from "../live/runConfirmation";
import {
  runDurationMissingWhy,
  runDurationSec,
  runElapsedSec,
  runStartMissingWhy,
  runStartText,
  runTimeLeft,
  runTimeLeftMissingWhy,
  runTimeLeftText,
} from "../live/runTiming";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

// 실제 Go handler 출력과 대조된 공유 응답(docs/contracts/diagnosis-run-timing.responses.example.json)을 실 파서로 읽어 표시를 본다.
type Example = { cases: { name: string; status: { owner_context: string } }[] };
const example = JSON.parse(
  readFileSync(resolve(process.cwd(), "../docs/contracts/diagnosis-run-timing.responses.example.json"), "utf8"),
) as Example;
const job = (name: string): URLDiagnosisJob => {
  const c = example.cases.find((x) => x.name === name);
  if (!c) throw new Error(`사례 없음: ${name}`);
  return parseURLJob(c.status, c.status.owner_context);
};
const START = Date.parse("2026-11-17T01:02:03.123Z");

describe("점검 시작 · 경과 · 소요 표시 (diagnosis-run-timing.md 화면 인계)", () => {
  it("완료: 시작은 서버 시각, 소요는 finished_at − started_at(예시 5분), 경과는 세지 않는다", () => {
    const j = job("completed_with_times");
    expect(runStartText(j)).toBe(dateTimeOf(j.started_at));
    expect(runDurationSec(j)).toBe(300);
    expect(fmtDur(runDurationSec(j) as number)).toBe("5분");
    expect(runElapsedSec(j, START + 10 * 60_000)).toBeNull();
  });

  it("실행 중: 경과는 서버 started_at 기준(새로고침해도 0 이 아님), 소요는 세지 않는다", () => {
    const j = job("running_with_start");
    expect(runStartText(j)).toBe(dateTimeOf(j.started_at));
    expect(runElapsedSec(j, START + 90_000)).toBe(90);
    // 마운트 전(now 0)에는 세지 않고, 브라우저 시계가 서버보다 늦으면 0
    expect(runElapsedSec(j, 0)).toBeNull();
    expect(runElapsedSec(j, START - 5_000)).toBe(0);
    expect(runDurationSec(j)).toBeNull();
    expect(runDurationMissingWhy(j)).toMatch(/마감 시각이 아직 없습니다/);
  });

  it("결과 불명은 마감 시각이 없어도 실행 중으로 읽지 않는다(경과 없음)", () => {
    const j: URLDiagnosisJob = { ...job("running_with_start"), state: "unknown" };
    expect(runElapsedSec(j, START + 90_000)).toBeNull();
    expect(runStartText(j)).not.toBeNull(); // 확인된 시작 시각은 그대로 보인다
    // 소요 이유도 '아직 없음'(곧 생길 값)이 아니라 '남기지 않음'
    expect(runDurationMissingWhy(j)).toMatch(/^서버가 마감 시각을 남기지 않았습니다/);
    expect(runDurationMissingWhy({ ...j, state: "completed" })).toMatch(/^서버가 마감 시각을 남기지 않았습니다/);
    expect(runDurationMissingWhy({ ...j, state: "stopping" })).toMatch(/^마감 시각이 아직 없습니다/);
  });

  it("시작 전 · 시작 전 마감: 마감 시각 하나만으로 소요를 만들지 않고, 끝난 회차를 곧 시작될 것처럼 쓰지 않는다", () => {
    for (const [name, why] of [
      ["ready_without_times", "아직 엔진 실행이 시작되지 않았습니다"],
      ["failed_before_start_with_finish", "엔진 실행이 시작되지 않고 끝났습니다"],
    ] as const) {
      const j = job(name);
      expect(runStartText(j)).toBeNull();
      expect(runStartMissingWhy(j)).toBe(why);
      expect(runDurationSec(j)).toBeNull();
      expect(runElapsedSec(j, START + 90_000)).toBeNull();
    }
    const notStarted = job("ready_without_times");
    expect(runStartMissingWhy({ ...notStarted, state: "cancelled" })).toBe("엔진 실행이 시작되지 않고 끝났습니다");
    // 결과 불명은 시작을 확인하지 못했다는 뜻이라 '끝났다'고 단정하지 않는다
    expect(runStartMissingWhy({ ...notStarted, state: "unknown" })).toBe("엔진 실행 시작이 확인되지 않았습니다");
  });

  it("구 기록(사실은 true, 시각 없음): '이전 회차'로 알리고 추정하지 않는다", () => {
    const j = job("legacy_completed_without_times");
    expect(runStartText(j)).toBeNull();
    expect(runStartMissingWhy(j)).toBe("서버가 시작 시각을 남기지 않은 이전 회차입니다");
    expect(runDurationSec(j)).toBeNull();
    expect(runDurationMissingWhy(j)).toBe("시작/마감 시각이 둘 다 있을 때만 셉니다");
  });

  it("상태를 아직 못 읽었으면 값이 없다", () => {
    expect(runStartText(null)).toBeNull();
    expect(runDurationSec(undefined)).toBeNull();
    expect(runElapsedSec(null, START)).toBeNull();
    expect(runStartMissingWhy(null)).toBe("점검 상태를 아직 읽지 못했습니다");
  });
});

describe("남은 시간 (diagnosis-run-timing.md §시간 상한, #991 화면 연결)", () => {
  // 예시: 상한 01:12:00 · 모델 호출 마감 01:08:10 · server_time 01:05:03. 브라우저 시계가 서버보다 3분 늦은 경우로 본다
  const SERVER = Date.parse("2026-11-17T01:05:03Z");
  const LATE = 3 * 60_000;
  const browser = SERVER - LATE;

  it("서버 지금 = 브라우저 지금 + 시계 차로 센다 — 브라우저 시계가 틀려도 같은 값", () => {
    const j = job("running_with_time_limit");
    const left = runTimeLeft(j, browser, LATE);
    expect(left).toEqual({ runSec: 6 * 60 + 57, modelSec: 3 * 60 + 7 });
    expect(runTimeLeftText(left as NonNullable<typeof left>)).toBe(`${fmtDur(417)} / 모델 호출 ${fmtDur(187)} 남음`);
    // 시계 차를 무시했으면 3분이 더 남은 것처럼 보였을 것
    expect(runTimeLeft(j, browser, 0)?.runSec).toBe(417 + 180);
  });

  it("모델 호출 마감이 지나면 '모델 호출 마감됨', 상한이 지나면 0 — 음수로 세지 않는다", () => {
    const j = job("running_with_time_limit");
    const after = runTimeLeft(j, browser + 4 * 60_000, LATE);
    expect(after).toEqual({ runSec: 2 * 60 + 57, modelSec: 0 });
    expect(runTimeLeftText(after as NonNullable<typeof after>)).toBe(`${fmtDur(177)} / 모델 호출 마감됨`);
    expect(runTimeLeft(j, browser + 60 * 60_000, LATE)).toEqual({ runSec: 0, modelSec: 0 });
  });

  it("실행 중이 아니거나 상한 · 시계 차가 없으면 세지 않는다 — started_at 등으로 대신 세지 않는다", () => {
    expect(runTimeLeft(job("cancelled_keeps_time_limit"), browser, LATE)).toBeNull();
    expect(runTimeLeft(job("running_with_start"), browser, LATE)).toBeNull();
    expect(runTimeLeft(job("running_with_time_limit"), browser, null)).toBeNull();
    expect(runTimeLeft(job("running_with_time_limit"), 0, LATE)).toBeNull();
    expect(runTimeLeft(null, browser, LATE)).toBeNull();
  });

  it("'연결 전' 이유는 시작 전 · 상한 없는 회차 · 서버 시각 대기 · 끝난 점검 · 결과 불명을 나눈다", () => {
    expect(runTimeLeftMissingWhy(job("ready_without_times"))).toBe("점검이 시작되면 서버가 시간 상한을 정합니다");
    expect(runTimeLeftMissingWhy(job("running_with_start"))).toMatch(/시간 상한을 주지 않았습니다/);
    expect(runTimeLeftMissingWhy(job("running_with_time_limit"))).toBe("서버 시각을 받으면 셉니다");
    expect(runTimeLeftMissingWhy(job("cancelled_keeps_time_limit"))).toBe("완료된 점검은 남은 시간을 세지 않습니다");
    expect(runTimeLeftMissingWhy({ ...job("running_with_start"), state: "unknown" })).toMatch(/확인하지 못해/);
    expect(runTimeLeftMissingWhy(null)).toBe("점검 상태를 아직 읽지 못했습니다");
  });
});

describe("확정 단계 결과 글 (e3-product-confirmation-interface.md §7.4)", () => {
  it("칸이 없으면 글도 없다 — 꺼짐으로 추정하지 않는다", () => {
    expect(runConfirmationView(undefined, false)).toBeNull();
    expect(runConfirmationView(undefined, true)).toBeNull();
  });

  it("absent 는 실행 중이면 '아직 기록 전', 끝났으면 '결과 없음'이고 어느 쪽도 '꺼짐'이 아니다", () => {
    const absent = { record: "absent", status: null, reason: null } as const;
    expect(runConfirmationView(absent, false)?.text).toBe("확정 단계 아직 기록 전");
    expect(runConfirmationView(absent, true)?.text).toBe("확정 단계 결과 없음");
    for (const ended of [false, true]) expect(runConfirmationView(absent, ended)?.text).not.toMatch(/꺼짐/);
  });

  it("unreadable 은 '읽지 못함', recorded 는 상태 · 사유 그대로", () => {
    expect(runConfirmationView({ record: "unreadable", status: null, reason: null }, true)?.text).toBe(
      "확정 단계 결과 파일을 읽지 못함",
    );
    const failed = runConfirmationView(
      { record: "recorded", status: "confirmation_integrity_failed", reason: "journal_integrity_failed" },
      true,
    );
    expect(failed?.text).toBe("확정 단계 결과 무결성 실패");
    expect(failed?.reason).toBeTruthy();
    // 무결성 실패를 '발견 없음'으로 보이지 않는다
    expect(`${failed?.text} ${failed?.reason}`).not.toMatch(/발견 없음|취약점 없음/);
    const done = runConfirmationView({ record: "recorded", status: "completed", reason: null }, true);
    expect(done).toMatchObject({ text: "확정 단계 마침", reason: null });
    // 확정 단계 마침은 취약점 확정이 아니라고 설명한다
    expect(done?.title).toMatch(/판정 목록/);
  });
});

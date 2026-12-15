// 취약점 상세 '요청 보기'(사용자 12/09 — 요청들을 편하게 보기, 버프슈트처럼)의 자료 규칙. 화면은 저장된 항목만 읽고 대상이나 모델을
// 부르지 않는다. 요청 줄 = 저장 항목의 실행 단계(E② 시도 하나). E②는 요청마다 헤더 · 본문을 저장하지 않으므로 요청 · 응답 글은
// 저장 증거의 도구 호출 기록에서 다시 그린다: 요청 = 모델이 보낸 명령의 curl(메서드 · 경로로 짝, 같은 경로면 순서대로), 응답 =
// 받은 출력에서 그 curl 몫(명령의 echo 구분 줄 사이). 짝과 자른 자리는 추정이고 화면이 그렇게 밝힌다.

import type { RemediationEntry, ReproductionStep } from "@/lib/diagnosis/remediation";

import { type CurlReq, readShell, type ShellRead } from "./shellCurl";

/** 서버가 단계마다 붙이는 기본 제목(reproduction/model.go '저장된 실행 관찰 n'). 번호만 되풀이해 뜻이 없다 */
const DEFAULT_STEP_TITLE = /^저장된 실행 관찰 \d+$/;
/** 단계 제목: 서버 기본 제목이 아니면 그 제목, 아니면 null */
export function stepTitleOf(step: Pick<ReproductionStep, "title">): string | null {
  const title = step.title?.trim();
  return title && !DEFAULT_STEP_TITLE.test(title) ? title : null;
}

/**
 * 서버가 단계 관찰에 싣는 고정 글(e2proxy HTTPObservation.SummaryWithPath: '실제 통제 요청 GET /p: 전송 시도=true, HTTP
 * 상태=200, 응답 완료=true, 승인 판단=allowed, 결과=complete. …') → 결과 칸. 모양이 다르면 null 이고 화면은 관찰 글을 그대로
 * 보인다(뜻을 지어내지 않음). 값은 서버가 적은 그대로이고 화면이 다시 판정하지 않는다
 */
const STEP_OBS =
  /^실제 통제 요청 \S+ .+?: 전송 시도=(true|false), HTTP 상태=(\d+), 응답 완료=(true|false), 승인 판단=([A-Za-z_]+), 결과=([A-Za-z_]+)\./;
export type StepObs = { sent: boolean; status: number; complete: boolean; decision: string; result: string };
/** 서버 관찰 글 끝에 늘 붙는 맺음 문장. 요청마다 되풀이돼 화면 글에서는 뺀다(사용자 12/15 시연 영상) */
const OBS_DISCLAIMER = /\s*이 관찰만으로 취약점이나 구현 기술을 확정하지 않는다\.?/g;
/** 화면과 보고서에 보일 관찰 글: 맺음 문장을 뺀 서버 글 그대로 */
export const observationText = (text: string) => text.replace(OBS_DISCLAIMER, "").trim();
/** 사전 조건 기본 글('미확인: …')은 되풀이만 해서 두지 않는다(요청 보기 12/09, 보고서와 복사 글 12/15 사용자) */
const UNKNOWN_PREREQ = /^미확인/;
/** 보일 사전 조건: 비었거나 '미확인 …'이면 null */
export function knownPrereq(text: string | null | undefined): string | null {
  const t = text?.trim();
  return t && !UNKNOWN_PREREQ.test(t) ? t : null;
}
export function stepObsOf(text: string): StepObs | null {
  const m = STEP_OBS.exec(text);
  if (!m) return null;
  return { sent: m[1] === "true", status: Number(m[2]), complete: m[3] === "true", decision: m[4], result: m[5] };
}

/**
 * 요청 경로: 같은 근거(evidence_ref)의 관측 행에 실제 요청 경로 원문(observed_endpoint — 서버 표시 사본)이 붙었으면 그것,
 * 없으면(이전 기록 · 보호 값 · query) 단계의 일반화 경로. 취약점 상세 위쪽 '요청 경로'(entryEp)와 같은 규칙이다
 */
export function stepPathOf(entry: RemediationEntry, step: ReproductionStep): string {
  const o = (entry.context?.observations ?? []).find(
    (x) => x.evidence_ref === step.evidence_ref && x.observed_endpoint,
  );
  const raw = o?.observed_endpoint?.trim();
  if (raw) return raw.replace(/^[A-Z]{1,16} (?=\/)/, "");
  return step.path;
}

/**
 * 저장 증거(도구 호출 기록 JSON) 하나: 모델이 보낸 명령과 받은 출력, 그리고 서버가 남긴 호출 참조 · 시도 순번 → 시도 ID.
 * 기록 값(trusted 의 나머지 · workspace)은 화면에 두지 않는다
 */
export type ToolCall = {
  callRef: string | null;
  command: string;
  output: string;
  truncated: boolean;
  /** E② 시도 순번(단계 source_step_id 'attempt-<순번>') → 시도 ID(요청 상세 조회용) */
  attempts: ReadonlyMap<number, string>;
  /** E② 시도 순번 → 서버가 남긴 요청 인증 갈래 · 응답 형식(값이 아니라 정해진 갈래만) */
  traits: ReadonlyMap<number, AttemptTraits>;
};
/** 서버 관측(e2proxy requestAuthContext · diagnosticMediaClass)의 정해진 갈래. 모르는 값은 null */
export type AttemptTraits = { auth: AuthContext | null; media: MediaClass | null };
const AUTH_CONTEXTS = ["authorization", "cookie", "authorization_and_cookie", "custom", "none", "unknown"] as const;
const MEDIA_CLASSES = ["json", "html", "plain_text", "xml", "binary", "other", "unknown"] as const;
export type AuthContext = (typeof AUTH_CONTEXTS)[number];
export type MediaClass = (typeof MEDIA_CLASSES)[number];
const oneOf = <T extends string>(list: readonly T[], v: unknown): T | null =>
  typeof v === "string" && (list as readonly string[]).includes(v) ? (v as T) : null;
const ATTEMPT_REF = /^[0-9a-f]{32}$/;
const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);
function toolCallOf(v: unknown): ToolCall | null {
  if (!obj(v) || typeof v.command !== "string" || typeof v.tool_output !== "string") return null;
  const trusted = obj(v.trusted) ? v.trusted : {};
  const call = obj(trusted.call) ? trusted.call : {};
  const attempts = new Map<number, string>();
  const traits = new Map<number, AttemptTraits>();
  for (const o of Array.isArray(call.observations) ? call.observations : []) {
    if (!obj(o)) continue;
    const seq = o.sequence;
    if (typeof seq !== "number" || !Number.isSafeInteger(seq) || seq <= 0) continue;
    if (typeof o.attempt_ref === "string" && ATTEMPT_REF.test(o.attempt_ref)) attempts.set(seq, o.attempt_ref);
    traits.set(seq, {
      auth: oneOf(AUTH_CONTEXTS, o.request_auth_context),
      media: oneOf(MEDIA_CLASSES, o.response_media_class),
    });
  }
  return {
    callRef: typeof call.call_ref === "string" && call.call_ref ? call.call_ref : null,
    command: v.command,
    output: v.tool_output,
    truncated: v.capture_truncated === true || trusted.output_truncated === true,
    attempts,
    traits,
  };
}
/**
 * 증거 글 → [이 호출, 관련 호출…]. 도구 호출 기록 모양이 아니면 null 이고 화면은 원문을 그대로 보인다(사용자 12/09 — JSON 한
 * 덩어리라 읽기 힘들었다)
 */
export function toolCallsOf(raw: string): ToolCall[] | null {
  let v: unknown;
  try {
    v = JSON.parse(raw);
  } catch {
    return null;
  }
  const main = toolCallOf(v);
  if (!main) return null;
  const rel = (v as { related_calls?: unknown }).related_calls;
  const related = Array.isArray(rel) ? rel.map(toolCallOf) : [];
  if (related.some((x) => !x)) return null;
  return [main, ...(related as ToolCall[])];
}

/** 받은 출력이 JSON 이면 들여 써서 보인다 */
export function prettyOutput(t: string): { text: string; json: boolean } {
  const x = t.trim();
  if (!(x.startsWith("{") || x.startsWith("["))) return { text: t, json: false };
  try {
    return { text: JSON.stringify(JSON.parse(x), null, 2), json: true };
  } catch {
    return { text: t, json: false };
  }
}

/** 요청 보기의 요청 한 줄 */
export type FindingRequest = {
  step: ReproductionStep;
  /** 증거의 몇 번째 호출에서 나간 요청인가(0 = 이 호출, 1.. = 관련 호출). 못 이으면 -1 */
  callIndex: number;
  /** E② 시도 순번(호출 안 순서) — 명령의 curl 과 순서대로 짝짓는다 */
  seq: number | null;
  /** E② 시도 ID — 있으면 요청 상세(실제 경로 · 결정)를 읽는다 */
  attemptRef: string | null;
  traits: AttemptTraits | null;
  obs: StepObs | null;
  /** 저장 항목이 아는 경로(실제 원문 또는 일반화 틀). 요청 상세가 실제 원문을 주면 화면이 그것으로 바꾼다 */
  path: string;
};
const STEP_SEQ = /^attempt-([1-9][0-9]{0,15})$/;
export function findingRequestsOf(entry: RemediationEntry, calls: readonly ToolCall[] | null): FindingRequest[] {
  return (entry.steps ?? []).map((step) => {
    const callIndex = calls && step.call_ref ? calls.findIndex((c) => c.callRef === step.call_ref) : -1;
    const m = STEP_SEQ.exec(step.source_step_id)?.[1];
    const seq = m ? Number(m) : null;
    const call = calls && callIndex >= 0 ? calls[callIndex] : undefined;
    return {
      step,
      callIndex,
      seq,
      attemptRef: (seq !== null && call?.attempts.get(seq)) || null,
      traits: (seq !== null && call?.traits.get(seq)) || null,
      obs: stepObsOf(step.observation),
      path: stepPathOf(entry, step),
    };
  });
}

/** 결과 한 마디: 결과 불명 · 막음 · 안 보냄 · 응답 없음 · 응답 코드. 관찰 글을 못 읽으면 null */
export function resultWord(o: Pick<StepObs, "decision" | "sent" | "status"> | null): string | null {
  if (!o) return null;
  if (o.decision === "unknown") return "결과 불명";
  if (o.decision !== "allowed") return "막음";
  if (!o.sent) return "안 보냄";
  if (!o.status) return "응답 없음";
  return String(o.status);
}
/** 관찰 글을 못 읽은 요청의 결과 칸 */
export const RESULT_UNKNOWN = "결과 모름";
const WORD_ORDER = ["막음", "결과 불명", "안 보냄", "응답 없음", RESULT_UNKNOWN];
/** 요청 요약: 결과별 수(응답 코드 오름차순, 그다음 막음 · 결과 불명 · 안 보냄 · 응답 없음 · 결과 모름) */
export function resultTally(reqs: readonly FindingRequest[]): Array<{ word: string; n: number }> {
  const m = new Map<string, number>();
  for (const r of reqs) {
    const w = resultWord(r.obs) ?? RESULT_UNKNOWN;
    m.set(w, (m.get(w) ?? 0) + 1);
  }
  const rank = (w: string) => (/^\d+$/.test(w) ? Number(w) : 1000 + WORD_ORDER.indexOf(w));
  return [...m.entries()].map(([word, n]) => ({ word, n })).sort((a, b) => rank(a.word) - rank(b.word));
}

/**
 * 호출 이름: 요청 순서대로 처음 나온 호출부터 '호출 1 · 2 …'(증거의 이 호출 · 관련 호출 순서는 보는 사람에게 뜻이 없다). 어느 호출인지
 * 못 이은 요청은 '호출 모름'
 */
export function callNamesOf(reqs: readonly FindingRequest[]): ReadonlyMap<number, string> {
  const names = new Map<number, string>();
  for (const r of reqs) {
    if (names.has(r.callIndex)) continue;
    names.set(
      r.callIndex,
      r.callIndex < 0 ? "호출 모름" : `호출 ${[...names.keys()].filter((k) => k >= 0).length + 1}`,
    );
  }
  return names;
}

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
/**
 * 글 한 줄에 이 경로가 나오는가. 경로 뒤가 경로 글자로 이어지면(/users/v1 ↔ /users/v1/_debug) 다른 경로로 본다. 일반화 틀
 * ({…} 가 든 경로)과 '/' 하나는 글에서 찾지 않는다(아무 줄에나 걸린다)
 */
export function pathHit(path: string): ((line: string) => boolean) | null {
  if (!path || path.length < 2 || path.includes("{")) return null;
  const re = new RegExp(`${escapeRe(path)}(?![A-Za-z0-9_.~%/-])`);
  return (line) => re.test(line);
}
/**
 * 표시할 줄: 이 경로가 나오는 줄. segment 면 그 줄부터 같은 호출의 다른 요청 경로가 나오는 줄 앞까지(출력이 요청마다 이어
 * 찍히는 경우의 그 요청 몫 — 추정). 찾지 못하면 모두 false
 */
export function markedLines(
  lines: readonly string[],
  path: string,
  siblings: readonly string[],
  segment: boolean,
): boolean[] {
  const out = lines.map(() => false);
  const hit = pathHit(path);
  if (!hit) return out;
  const others = siblings
    .filter((p) => p !== path)
    .map(pathHit)
    .filter((f): f is (line: string) => boolean => !!f);
  let on = false;
  lines.forEach((line, i) => {
    if (hit(line)) {
      on = true;
      out[i] = true;
      return;
    }
    if (!segment) return;
    if (others.some((o) => o(line))) {
      on = false;
      return;
    }
    out[i] = on;
  });
  return out;
}

/** 호출 하나를 읽은 것: 명령에서 읽은 curl · 구분 줄, 출력 줄, 구분 줄이 출력에 찍힌 자리 */
export type CallRead = {
  shell: ShellRead;
  /** 출력 줄(줄 끝 \r 뺌 — curl -i 머리 줄) */
  lines: string[];
  /** 구분 줄 번호 → 출력 줄 번호(못 찾으면 -1). 명령 순서대로 앞 구분 줄 뒤에서 찾는다 */
  markAt: number[];
};
export function callReadOf(call: ToolCall): CallRead {
  const shell = readShell(call.command);
  const lines = call.output.split("\n").map((l) => l.replace(/\r$/, ""));
  let from = 0;
  const markAt = shell.markers.map((m) => {
    const at = lines.findIndex((l, i) => i >= from && m.re.test(l));
    if (at >= 0) from = at + 1;
    return at;
  });
  return { shell, lines, markAt };
}

/** 요청 ↔ curl 짝(curl -1 = 못 찾음). occ = 같은 curl 이 몇 번째로 보낸 요청인가(반복문) */
export type CurlPair = { curl: number; occ: number };
const PATH_SLOT = /\{[^/{}]*\}/;
/** 경로가 이 curl 의 경로와 맞는가. 일반화 틀({이름})이면 그 자리를 한 마디 아무 글로 본다 */
function pathFits(path: string, c: CurlReq): boolean {
  if (!PATH_SLOT.test(path)) return c.pathRe.test(path);
  if (c.wild) return true;
  return new RegExp(`^${path.split(new RegExp(PATH_SLOT, "g")).map(escapeRe).join("[^/?#]+")}$`).test(c.path);
}
/**
 * 요청마다 그 요청을 보낸 curl: 같은 호출 안에서 시도 순서대로, 메서드 · 경로가 맞는 아직 안 쓴 첫 curl. 다 썼으면 경로에 모르는
 * 자리가 있는 curl(반복문)을 다시 쓴다. paths 는 화면이 보이는 경로(요청 상세의 실제 경로가 오면 그것)
 */
export function pairCurls(
  reqs: readonly FindingRequest[],
  paths: readonly string[],
  reads: readonly (CallRead | null)[],
): CurlPair[] {
  const out: CurlPair[] = reqs.map(() => ({ curl: -1, occ: 0 }));
  const order = reqs
    .map((_, i) => i)
    .sort((a, b) => {
      const x = reqs[a] as FindingRequest;
      const y = reqs[b] as FindingRequest;
      return (
        x.callIndex - y.callIndex || (x.seq ?? Number.MAX_SAFE_INTEGER) - (y.seq ?? Number.MAX_SAFE_INTEGER) || a - b
      );
    });
  const used = new Map<number, Set<number>>();
  const uses = new Map<string, number>();
  for (const i of order) {
    const r = reqs[i] as FindingRequest;
    const curls = (r.callIndex >= 0 ? reads[r.callIndex] : null)?.shell.curls ?? [];
    const path = (paths[i] ?? r.path).split("?")[0] ?? "";
    const fits = (c: CurlReq) => c.method === r.step.method && pathFits(path, c);
    const taken = used.get(r.callIndex) ?? new Set<number>();
    let k = curls.findIndex((c, j) => !taken.has(j) && fits(c));
    if (k < 0) k = curls.findLastIndex((c) => c.wild && fits(c));
    if (k < 0) continue;
    taken.add(k);
    used.set(r.callIndex, taken);
    const key = `${r.callIndex}:${k}`;
    const n = uses.get(key) ?? 0;
    uses.set(key, n + 1);
    out[i] = { curl: k, occ: n };
  }
  return out;
}

/**
 * 보고서 줄에 쓸 요청 경로(요청마다): 저장 항목이 아는 경로(stepPathOf)가 일반화 틀({이름})이면 ① 진단 요청 기록(E② 저널)이
 * 그 시도의 정확한 경로를 남겼으면 그것(exact — 키는 e2PathKey), ② 아니면 저장 증거의 명령에서 그 요청을 보낸 curl 을 짝지어
 * 그 curl 의 실제 경로. 둘 다 없거나 curl 경로에도 모르는 자리(반복문, 변수)가 있으면 틀 그대로 둔다(지어내지 않음)
 */
export const e2PathKey = (callRef: string, attemptId: string) => `${callRef}\n${attemptId}`;
export function reportPathsOf(entry: RemediationEntry, exact?: ReadonlyMap<string, string>): string[] {
  const calls = entry.evidence ? toolCallsOf(entry.evidence) : null;
  const reqs = findingRequestsOf(entry, calls);
  const reads = (calls ?? []).map(callReadOf);
  const pairs = pairCurls(
    reqs,
    reqs.map((r) => r.path),
    reads,
  );
  return reqs.map((r, i) => {
    if (!PATH_SLOT.test(r.path)) return r.path;
    const logged = r.attemptRef ? exact?.get(e2PathKey(r.step.call_ref, r.attemptRef)) : undefined;
    if (logged) return logged;
    const pair = pairs[i];
    const curl = pair && pair.curl >= 0 && r.callIndex >= 0 ? reads[r.callIndex]?.shell.curls[pair.curl] : undefined;
    return curl && !curl.wild && curl.path ? curl.path : r.path;
  });
}

/** 출력에서 자른 요청 하나의 응답 */
export type ResponseCut = {
  /** 출력 줄 범위 [start, end) — '전체 출력' 탭에서 칠한다 */
  start: number;
  end: number;
  /** 그 범위 글 그대로 */
  raw: string;
  /** curl -i 로 찍힌 상태 줄과 응답 헤더(없으면 null · 빈 목록) */
  statusLine: string | null;
  headers: Array<[string, string]>;
  /** 본문(-w 끝 글 뺌). 본문을 파일로 받았으면(-o) null */
  body: string | null;
  /** 이 범위에 출력이 찍힌 요청 수 — 2 이상이면 요청별로 못 나눴다 */
  shared: number;
  /** 출력을 넘겨받아 바꿨을 수 있는 명령(| head · | python3 …) */
  pipe: readonly string[];
};
const STATUS_LINE = /^HTTP\/\d(?:\.\d)? \d{3}(?: .*)?$/;
/** E² 전송 통제 앞단(MITM)이 CONNECT 에 답한 줄 — 대상 응답이 아니다 */
const CONNECT_OK = /^HTTP\/\d(?:\.\d)? 200 Connection established$/i;
const HEADER_LINE = /^([!#$%&'*+.^_`|~0-9A-Za-z-]+):[ \t]*(.*)$/;
/** 응답 머리(상태 줄 · 헤더)를 앞에서 읽는다. CONNECT 응답은 건너뛴다. 머리 모양이 아니면 그대로 본문 */
function headOf(lines: string[]): { statusLine: string | null; headers: Array<[string, string]>; rest: string[] } {
  let i = 0;
  while (i < lines.length && STATUS_LINE.test(lines[i] as string)) {
    const st = lines[i] as string;
    const headers: Array<[string, string]> = [];
    let j = i + 1;
    for (; j < lines.length && lines[j] !== ""; j++) {
      const m = HEADER_LINE.exec(lines[j] as string);
      if (!m) break;
      headers.push([m[1] as string, m[2] as string]);
    }
    if (j < lines.length && lines[j] !== "") break;
    if (CONNECT_OK.test(st) && !headers.length) {
      i = j + 1;
      continue;
    }
    return { statusLine: st, headers, rest: lines.slice(j + 1) };
  }
  return { statusLine: null, headers: [], rest: lines.slice(i) };
}
/**
 * 출력에서 이 curl 몫: 그 curl 앞 구분 줄(echo) 다음 줄부터 다음 구분 줄 앞까지(앞뒤 빈 줄 뺌). 반복문이면 그 구분 줄의 occ 번째
 * 찍힘. 출력에 안 찍힌 curl(변수 · 파일로 받음)이면 null. 구분 줄을 출력에서 못 찾으면 출력 전체를 몫으로 보고 shared 로 알린다
 */
export function responseCutOf(read: CallRead, curl: number, occ: number): ResponseCut | null {
  const c = read.shell.curls[curl];
  if (!c || c.hidden) return null;
  const { lines, markAt } = read;
  const visible = read.shell.curls.filter((x) => !x.hidden);
  let shared = visible.filter((x) => x.marker === c.marker).length;
  let start = 0;
  let end = lines.length;
  const own = c.marker >= 0 ? read.shell.markers[c.marker] : undefined;
  let at = c.marker >= 0 ? (markAt[c.marker] ?? -1) : -1;
  if (own && at < 0) shared = visible.length;
  else {
    if (own)
      for (let k = 0; k < occ; k++) {
        const nx = lines.findIndex((l, i) => i > at && own.re.test(l));
        if (nx < 0) break;
        at = nx;
      }
    start = at + 1;
    for (const m of markAt) if (m >= start && m < end) end = m;
    if (own && c.wild) {
      const nx = lines.findIndex((l, i) => i >= start && own.re.test(l));
      if (nx >= 0 && nx < end) end = nx;
    }
  }
  while (start < end && !lines[start]?.trim()) start++;
  while (end > start && !lines[end - 1]?.trim()) end--;
  const raw = lines.slice(start, end).join("\n");
  let rest = raw;
  const trailer = c.writeOut?.exec(rest);
  if (trailer) rest = rest.slice(0, trailer.index);
  const head = headOf(rest.split("\n"));
  const body = head.rest.join("\n").replace(/\s+$/, "");
  return {
    start,
    end,
    raw,
    statusLine: head.statusLine,
    headers: head.headers,
    body: c.noBody && !body ? null : body,
    shared,
    pipe: c.pipe,
  };
}

/** 요청 글: 요청 줄(HTTP 판은 명령에 없어 적지 않는다) · 명령에 적힌 헤더 · 본문 */
export type RequestMsg = { line: string; headers: ReadonlyArray<readonly [string, string]>; body: string | null };
/**
 * 보일 경로 · 질의: 경로에 이미 질의가 붙어 있으면(관측 행의 실제 요청 경로 원문 — 질의까지 남음) 그 질의만,
 * 없으면 명령의 질의를 붙인다. 두 곳의 질의를 겹쳐 '?x=1?x=1' 로 보이지 않게 한다
 */
export function pathQueryOf(path: string, cmdQuery: string): { path: string; query: string } {
  const q = path.indexOf("?");
  return q >= 0 ? { path: path.slice(0, q), query: path.slice(q) } : { path, query: cmdQuery };
}

/** 요청 상세의 실제 경로가 있으면 그 경로(질의는 그 경로에 없을 때만 명령의 것), 없으면 명령의 경로 */
export function requestMsgOf(c: CurlReq, method: string, path: string | null): RequestMsg {
  const pq = pathQueryOf(path && !PATH_SLOT.test(path) ? path : c.path, c.query);
  return { line: `${method} ${pq.path}${pq.query}`, headers: c.headers, body: c.body };
}

/** 글 상자 한 줄의 갈래: 요청 · 상태 줄, 헤더, 빈 줄, 본문 */
export type MsgLine = { text: string; kind: "start" | "header" | "gap" | "body" };
const bodyLines = (body: string, pretty: boolean): MsgLine[] =>
  (pretty ? prettyOutput(body).text : body).split("\n").map((text) => ({ text, kind: "body" }));
export function requestLines(m: RequestMsg, pretty: boolean): MsgLine[] {
  return [
    { text: m.line, kind: "start" },
    ...m.headers.map(([k, v]): MsgLine => ({ text: `${k}: ${v}`, kind: "header" })),
    ...(m.body === null ? [] : [{ text: "", kind: "gap" } as MsgLine, ...bodyLines(m.body, pretty)]),
  ];
}
/**
 * 응답 글: curl -i 로 찍힌 상태 줄 · 헤더가 있으면 그것, 없으면 전송 기록의 상태 코드만 'HTTP 200'(판 · 이유 글은 지어내지 않는다).
 * 본문은 출력에서 자른 것
 */
export function responseLines(cut: ResponseCut, status: number | null, pretty: boolean): MsgLine[] {
  const startLine = cut.statusLine ?? (status ? `HTTP ${status}` : null);
  const head: MsgLine[] = [
    ...(startLine ? [{ text: startLine, kind: "start" } as MsgLine] : []),
    ...cut.headers.map(([k, v]): MsgLine => ({ text: `${k}: ${v}`, kind: "header" })),
  ];
  if (cut.body === null || !cut.body) return head;
  return [...head, ...(head.length ? [{ text: "", kind: "gap" } as MsgLine] : []), ...bodyLines(cut.body, pretty)];
}

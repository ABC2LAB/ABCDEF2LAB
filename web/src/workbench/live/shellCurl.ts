// 모델이 보낸 셸 명령(도구 호출 command)에서 curl 요청과 화면에 찍힌 echo 구분 줄을 읽는다 — 취약점 상세 '요청 보기'의 요청 · 응답
// 칸용(사용자 12/09 '버프슈트처럼'). E②는 요청마다 헤더 · 본문을 저장하지 않아, 모델이 보낸 명령에서 요청을 다시 그린다(화면은
// '명령에서 읽음'으로 밝힌다). 셸을 다 흉내 내지 않는다: 줄 잇기, 따옴표, 주석, heredoc 건너뛰기, NAME=값 대입과 $NAME · ${NAME}
// 펼치기, for 변수, 파이프 · 출력 돌리기, $(…) 안의 명령, curl 옵션만 읽는다. 모르는 자리(모르는 변수 · 명령 치환)는 원래 글
// 그대로 두고, 경로를 맞출 때만 아무 값으로 본다. 이 글은 실행하지 않는다.

/** 펼친 글: 모르는 자리는 원래 글(예: $TOKEN)을 그대로 두고 그 범위를 적는다 */
export type Expanded = { text: string; unknown: ReadonlyArray<readonly [number, number]> };

type Part = { lit: string } | { ref: string; src: string } | { sub: string; src: string };
type Word = { parts: Part[]; line: number; end: number };
type Tok = { w: Word } | { op: string; line: number };
type Cmd = {
  words: Word[];
  redirs: Array<{ op: string; target: Word | null }>;
  next: string;
  line: number;
  end: number;
};

/** curl 한 번(주소 하나)의 요청 */
export type CurlReq = {
  /** 명령 글에서 이 curl 이 차지하는 줄(처음 · 끝, 0부터) — '명령' 칸에서 칠한다 */
  line: number;
  endLine: number;
  method: string;
  /** 호스트(포트 포함). 모르는 자리는 원래 글 */
  host: string;
  /** 경로(펼친 글, ? 앞) */
  path: string;
  /** 경로 맞추기: 모르는 자리는 ? # 가 아닌 아무 글 */
  pathRe: RegExp;
  /** 경로에 모르는 자리가 있다(반복문 · 변수) — 같은 curl 이 여러 요청을 보낼 수 있다 */
  wild: boolean;
  /** ? 부터의 질의(없으면 빈 글) */
  query: string;
  headers: Array<[string, string]>;
  body: string | null;
  /** 이 curl 의 출력이 도구 출력에 안 찍힘(> 파일 · $(…) 안) */
  hidden: boolean;
  /** 출력을 넘겨받은 명령 이름(| head · | python3 …) — 출력이 바뀌었을 수 있다 */
  pipe: string[];
  /** 응답 본문을 파일로 보냄(-o) — 출력에는 -w 글만 남는다 */
  noBody: boolean;
  /** -w 형식 — 출력 끝의 이 글을 본문과 나눈다 */
  writeOut: RegExp | null;
  /** 이 curl 앞의 화면 구분 줄(markers 번호), 없으면 -1 */
  marker: number;
};
/** 화면에 찍힌 echo · printf 한 줄 — 출력에서 요청마다 응답을 자르는 기준 */
export type ShellMarker = { re: RegExp; line: number };
export type ShellRead = { curls: CurlReq[]; markers: ShellMarker[] };

const OP = /^(?:&&|\|\||;;|\|&|&>>|&>|\d*>>|\d*>&\d*-?|\d*>\|?|\d*<<<|\d*<<-|\d*<<|\d*<&\d*-?|\d*<>|\d*<|[|;&()])/;
const NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;
/** heredoc(<< · <<-). <<< 는 한 줄 글이라 본문을 건너뛰지 않는다 */
const HEREDOC = /^\d*<<-?$/;
const ASSIGN = /^([A-Za-z_][A-Za-z0-9_]*)(\+?)=/;
const KEYWORDS = new Set(["if", "then", "else", "elif", "do", "while", "until", "!", "time", "{", "}", "done", "fi"]);
const WRAPPERS = new Set(["command", "exec", "nohup", "sudo", "builtin"]);
/** 줄 · 낱말 상한(모델 명령이 아주 길어도 화면이 멈추지 않게) */
const MAX_SCRIPT = 200_000;
const MAX_DEPTH = 4;

const count = (s: string, c: string) => s.split(c).length - 1;

/** $… 한 덩어리: $(…) · $((…)) · ${…} · $NAME · $1 · $@ 등. 아니면 null('$' 글자) */
function readDollar(src: string, i: number): { part: Part; end: number; lines: number } | null {
  const next = src[i + 1];
  if (next === "(") {
    // 짝 맞는 ')' 까지(따옴표 · 중첩 괄호를 건너뛴다)
    let depth = 0;
    let j = i + 1;
    for (; j < src.length; j++) {
      const c = src[j];
      if (c === "\\") {
        j++;
        continue;
      }
      if (c === "'") {
        const e = src.indexOf("'", j + 1);
        j = e < 0 ? src.length : e;
        continue;
      }
      if (c === '"') {
        j++;
        while (j < src.length && src[j] !== '"') j += src[j] === "\\" ? 2 : 1;
        continue;
      }
      if (c === "(") depth++;
      else if (c === ")" && --depth === 0) break;
    }
    const raw = src.slice(i, Math.min(j + 1, src.length));
    const inner = raw.startsWith("$((") ? "" : raw.slice(2, -1);
    return { part: { sub: inner, src: raw }, end: Math.min(j + 1, src.length), lines: count(raw, "\n") };
  }
  if (next === "{") {
    const e = src.indexOf("}", i + 2);
    if (e < 0) return null;
    const raw = src.slice(i, e + 1);
    const name = /^[A-Za-z_][A-Za-z0-9_]*|^\d+|^[@*#?$!-]/.exec(raw.slice(2))?.[0] ?? "";
    return { part: { ref: name, src: raw }, end: e + 1, lines: 0 };
  }
  const m = /^(?:[A-Za-z_][A-Za-z0-9_]*|\d|[@*#?$!-])/.exec(src.slice(i + 1, i + 130));
  if (!m) return null;
  return { part: { ref: m[0], src: `$${m[0]}` }, end: i + 1 + m[0].length, lines: 0 };
}

const ANSI: Readonly<Record<string, string>> = { n: "\n", t: "\t", r: "\r", "\\": "\\", "'": "'", '"': '"', e: "\x1b" };

/** 낱말 하나: 따옴표 밖 공백 · 연산자 글자 앞까지 */
function readWord(src: string, start: number): { parts: Part[]; end: number; lines: number } {
  const parts: Part[] = [];
  let lit = "";
  let lines = 0;
  let i = start;
  const flush = () => {
    if (lit) parts.push({ lit });
    lit = "";
  };
  const dollar = (j: number) => {
    const r = readDollar(src, j);
    if (!r) return null;
    flush();
    parts.push(r.part);
    lines += r.lines;
    return r.end;
  };
  while (i < src.length) {
    const c = src[i] as string;
    if (c === " " || c === "\t" || c === "\n" || c === "\r" || "|;&()<>".includes(c)) break;
    if (c === "\\") {
      if (src[i + 1] === "\n") lines++;
      else lit += src[i + 1] ?? "";
      i += 2;
      continue;
    }
    if (c === "'") {
      const e = src.indexOf("'", i + 1);
      const end = e < 0 ? src.length : e;
      const s = src.slice(i + 1, end);
      lines += count(s, "\n");
      lit += s;
      i = end + 1;
      continue;
    }
    if (c === "$" && src[i + 1] === "'") {
      let j = i + 2;
      while (j < src.length && src[j] !== "'") {
        if (src[j] === "\\" && j + 1 < src.length) {
          lit += ANSI[src[j + 1] as string] ?? src[j + 1];
          j += 2;
          continue;
        }
        if (src[j] === "\n") lines++;
        lit += src[j];
        j++;
      }
      i = j + 1;
      continue;
    }
    if (c === '"') {
      let j = i + 1;
      while (j < src.length && src[j] !== '"') {
        const d = src[j] as string;
        if (d === "\\" && j + 1 < src.length && '"\\$`\n'.includes(src[j + 1] as string)) {
          if (src[j + 1] === "\n") lines++;
          else lit += src[j + 1];
          j += 2;
          continue;
        }
        if (d === "$") {
          const e = dollar(j);
          if (e !== null) {
            j = e;
            continue;
          }
        }
        if (d === "\n") lines++;
        lit += d;
        j++;
      }
      i = j + 1;
      continue;
    }
    if (c === "$") {
      const e = dollar(i);
      if (e !== null) {
        i = e;
        continue;
      }
    }
    if (c === "`") {
      const e = src.indexOf("`", i + 1);
      const end = e < 0 ? src.length : e;
      const raw = src.slice(i, end + 1);
      flush();
      parts.push({ sub: raw.slice(1, -1), src: raw });
      lines += count(raw, "\n");
      i = end + 1;
      continue;
    }
    lit += c;
    i++;
  }
  flush();
  return { parts, end: i, lines };
}

/** 셸 글 → 낱말 · 연산자. heredoc 본문은 건너뛴다(python - <<EOF 안의 글을 명령으로 읽지 않게) */
function lex(src: string): Tok[] {
  const toks: Tok[] = [];
  const pending: Array<{ tag: string; strip: boolean }> = [];
  let i = 0;
  let line = 0;
  while (i < src.length) {
    const c = src[i] as string;
    if (c === "\n") {
      toks.push({ op: "\n", line });
      i++;
      line++;
      for (const h of pending.splice(0)) {
        while (i < src.length) {
          const e = src.indexOf("\n", i);
          const end = e < 0 ? src.length : e;
          const l = src.slice(i, end);
          i = e < 0 ? src.length : e + 1;
          line++;
          if ((h.strip ? l.replace(/^\t+/, "") : l).trimEnd() === h.tag) break;
        }
      }
      continue;
    }
    if (c === " " || c === "\t" || c === "\r") {
      i++;
      continue;
    }
    if (c === "\\" && src[i + 1] === "\n") {
      i += 2;
      line++;
      continue;
    }
    if (c === "#") {
      while (i < src.length && src[i] !== "\n") i++;
      continue;
    }
    const op = OP.exec(src.slice(i, i + 8))?.[0];
    if (op) {
      toks.push({ op, line });
      i += op.length;
      if (HEREDOC.test(op)) {
        while (src[i] === " " || src[i] === "\t") i++;
        const w = readWord(src, i);
        i = w.end;
        const tag = w.parts.map((p) => ("lit" in p ? p.lit : p.src)).join("");
        if (tag) pending.push({ tag, strip: op.endsWith("-") });
      }
      continue;
    }
    const w = readWord(src, i);
    toks.push({ w: { parts: w.parts, line, end: line + w.lines } });
    line += w.lines;
    i = w.end;
  }
  return toks;
}

function commands(toks: Tok[]): Cmd[] {
  const out: Cmd[] = [];
  let cur: Cmd | null = null;
  const at = (line: number): Cmd => {
    if (!cur) cur = { words: [], redirs: [], next: "\n", line, end: line };
    return cur;
  };
  for (let k = 0; k < toks.length; k++) {
    const t = toks[k] as Tok;
    if ("w" in t) {
      const c = at(t.w.line);
      c.words.push(t.w);
      c.end = Math.max(c.end, t.w.end);
      continue;
    }
    const op = t.op;
    if (/^\d*[<>]|^&>/.test(op)) {
      const c = at(t.line);
      c.end = Math.max(c.end, t.line);
      // >&2 · 2>&1 처럼 대상이 연산자 안에 있거나 heredoc(<<) 이면 다음 낱말을 대상으로 먹지 않는다
      const self = (/&\d*-?$/.test(op) && !op.startsWith("&")) || HEREDOC.test(op);
      const nx = toks[k + 1];
      if (!self && nx && "w" in nx) {
        c.redirs.push({ op, target: nx.w });
        c.end = Math.max(c.end, nx.w.end);
        k++;
      } else c.redirs.push({ op, target: null });
      continue;
    }
    const c = cur as Cmd | null;
    if (c) {
      c.next = op;
      out.push(c);
      cur = null;
    }
  }
  const last = cur as Cmd | null;
  if (last) out.push(last);
  return out;
}

const UNKNOWN: Expanded = { text: "", unknown: [] };
type Vars = Map<string, Expanded>;

/** 낱말 펼치기: 아는 변수는 값으로, 모르는 변수 · 명령 치환은 원래 글로 두고 범위를 적는다 */
function expand(w: Word, vars: Vars): Expanded {
  let text = "";
  const unknown: Array<readonly [number, number]> = [];
  for (const p of w.parts) {
    if ("lit" in p) {
      text += p.lit;
      continue;
    }
    const v = "ref" in p && p.ref ? vars.get(p.ref) : undefined;
    if (v && v !== UNKNOWN && !wholeUnknown(v)) {
      for (const [a, b] of v.unknown) unknown.push([text.length + a, text.length + b]);
      text += v.text;
      continue;
    }
    unknown.push([text.length, text.length + p.src.length]);
    text += p.src;
  }
  return { text, unknown };
}
/** 값 전체가 모르는 자리(명령 치환 등)인가 */
const wholeUnknown = (e: Expanded) =>
  e.unknown.length === 1 && e.unknown[0]?.[0] === 0 && e.unknown[0]?.[1] === e.text.length;
/** 낱말이 글자 그대로(따옴표 · 변수 없음)면 그 글 */
function literal(w: Word): string | null {
  return w.parts.every((p) => "lit" in p) ? w.parts.map((p) => (p as { lit: string }).lit).join("") : null;
}
/** 낱말 목록의 i 번째가 글자 그대로면 그 글(없으면 null) */
function literalAt(ws: readonly Word[], i = 0): string | null {
  const w = ws.at(i);
  return w ? literal(w) : null;
}
const known = (e: Expanded) => e.unknown.length === 0;

/** 펼친 글의 일부(아는 · 모르는 범위를 같이 자른다) */
function slice(e: Expanded, a: number, b = e.text.length): Expanded {
  return {
    text: e.text.slice(a, b),
    unknown: e.unknown
      .filter(([s, t]) => t > a && s < b)
      .map(([s, t]) => [Math.max(s, a) - a, Math.min(t, b) - a] as const),
  };
}

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
/** 펼친 글 → 정규식 조각(모르는 자리는 wild) */
function patternOf(e: Expanded, wild: string): string {
  let out = "";
  let at = 0;
  for (const [a, b] of e.unknown) {
    out += escapeRe(e.text.slice(at, a)) + wild;
    at = b;
  }
  return out + escapeRe(e.text.slice(at));
}

/** curl -w 형식의 %{변수} 가 찍는 글 모양(모르는 변수는 한 줄 안의 아무 글) */
const WRITE_OUT_VAR: Readonly<Record<string, string>> = {
  http_code: "\\d{3}",
  response_code: "\\d{3}",
  http_connect: "\\d{3}",
  http_version: "[\\d.]+",
  num_redirects: "\\d+",
};
const WRITE_OUT_ESC: Readonly<Record<string, string>> = { n: "\n", t: "\t", r: "\r", "\\": "\\" };
/**
 * -w 형식 → 출력 끝에서 그 글을 찾는 정규식. 앞뒤 공백 · 줄바꿈은 있어도 없어도 되게 한다(구분 줄 사이를 잘라 붙이면 끝 줄바꿈이
 * 사라진다). 상태 코드 같은 아는 변수가 없고 한 줄짜리면(예: %{url_effective}) 본문 끝을 잘못 자를 수 있어 쓰지 않는다
 */
function writeOutRe(fmt: Expanded): RegExp | null {
  if (!fmt.text || !known(fmt)) return null;
  const text = fmt.text.replace(/\\([ntr\\])/g, (_, c: string) => WRITE_OUT_ESC[c] ?? c).replace(/%%/g, "%");
  const core = text.trim();
  if (!core) return null;
  let out = "";
  let at = 0;
  let spec = false;
  for (const m of core.matchAll(/%\{([a-z_]+)\}/g)) {
    out += escapeRe(core.slice(at, m.index));
    const v = WRITE_OUT_VAR[m[1] as string];
    if (v) spec = true;
    out += v ?? "[^\\n]*?";
    at = (m.index ?? 0) + m[0].length;
  }
  out += escapeRe(core.slice(at));
  if (!spec && !core.includes("\n")) return null;
  // 앞에 줄바꿈이 있던 형식이면 줄 첫머리에서만 찾는다(본문 끝 글자와 붙지 않게)
  const lead = /^\s*\n/.test(text) ? "(?:^|\\n)" : "";
  try {
    return new RegExp(`${lead}${out}\\s*$`);
  } catch {
    return null;
  }
}

const SHORT_ARG = new Set([..."AbcdDeEFHKmorTuUwxXyYzCPQt"]);
const LONG_ARG = new Set([
  "data",
  "data-raw",
  "data-binary",
  "data-ascii",
  "data-urlencode",
  "json",
  "header",
  "request",
  "url",
  "user",
  "cookie",
  "cookie-jar",
  "output",
  "write-out",
  "max-time",
  "connect-timeout",
  "user-agent",
  "referer",
  "form",
  "form-string",
  "proxy",
  "dump-header",
  "retry",
  "retry-delay",
  "retry-max-time",
  "resolve",
  "cacert",
  "capath",
  "cert",
  "key",
  "range",
  "upload-file",
  "oauth2-bearer",
  "config",
  "max-redirs",
  "interface",
  "limit-rate",
  "proxy-user",
  "unix-socket",
  "connect-to",
  "aws-sigv4",
  "variable",
  "trace",
  "trace-ascii",
  "stderr",
  "max-filesize",
  "expect100-timeout",
  "keepalive-time",
  "local-port",
  "noproxy",
  "pinnedpubkey",
  "proto",
  "proto-redir",
  "request-target",
  "service-name",
]);

type CurlOpts = {
  method: string | null;
  urls: Expanded[];
  headers: Array<[string, string]>;
  data: string[];
  form: string[];
  json: string[];
  cookie: Expanded | null;
  user: Expanded | null;
  ua: string | null;
  referer: string | null;
  bearer: string | null;
  head: boolean;
  get: boolean;
  upload: boolean;
  /** -o 파일(본문을 그 파일로). '-' 면 화면 */
  output: Expanded | null;
  writeOut: Expanded | null;
};

/** curl 이 % 로 바꾸지 않는 글자(그 밖은 모두 바꾼다 — 빈칸도 %20) */
const UNRESERVED = /[A-Za-z0-9._~-]/;
function curlEscape(t: string): string {
  return [...new TextEncoder().encode(t)]
    .map((b) => {
      const ch = String.fromCharCode(b);
      return b < 0x80 && UNRESERVED.test(ch) ? ch : `%${b.toString(16).toUpperCase().padStart(2, "0")}`;
    })
    .join("");
}
/** --data-urlencode 값 → curl 이 보내는 글(이름=내용 · =내용 · 내용). 파일(@)에서 읽거나 모르는 자리가 있으면 적힌 그대로 */
function urlencoded(v: Expanded): string {
  const t = v.text;
  const eq = t.indexOf("=");
  const at = t.indexOf("@");
  if (!known(v) || (at >= 0 && (eq < 0 || at < eq))) return t;
  if (eq < 0) return curlEscape(t);
  return eq === 0 ? curlEscape(t.slice(1)) : `${t.slice(0, eq)}=${curlEscape(t.slice(eq + 1))}`;
}

/** curl 낱말(이름 뒤) → 옵션 */
function curlOpts(args: Expanded[]): CurlOpts {
  const o: CurlOpts = {
    method: null,
    urls: [],
    headers: [],
    data: [],
    form: [],
    json: [],
    cookie: null,
    user: null,
    ua: null,
    referer: null,
    bearer: null,
    head: false,
    get: false,
    upload: false,
    output: null,
    writeOut: null,
  };
  const apply = (name: string, v: Expanded) => {
    switch (name) {
      case "X":
      case "request":
        o.method = v.text.toUpperCase();
        break;
      case "H":
      case "header": {
        const m = /^([^:;\s]+)\s*[:;]\s?([\s\S]*)$/.exec(v.text);
        // 'Name:' 만 있으면 curl 이 그 헤더를 빼는 것이라 그리지 않는다
        if (m && !(v.text.trimEnd().endsWith(":") && !m[2])) o.headers.push([m[1] as string, m[2] as string]);
        break;
      }
      case "d":
      case "data":
      case "data-raw":
      case "data-binary":
      case "data-ascii":
        o.data.push(v.text);
        break;
      case "data-urlencode":
        o.data.push(urlencoded(v));
        break;
      case "json":
        o.json.push(v.text);
        break;
      case "F":
      case "form":
      case "form-string":
        o.form.push(v.text);
        break;
      case "b":
      case "cookie":
        o.cookie = v;
        break;
      case "u":
      case "user":
        o.user = v;
        break;
      case "A":
      case "user-agent":
        o.ua = v.text;
        break;
      case "e":
      case "referer":
        o.referer = v.text;
        break;
      case "oauth2-bearer":
        o.bearer = v.text;
        break;
      case "url":
        o.urls.push(v);
        break;
      case "o":
      case "output":
        o.output = v.text === "-" ? null : v;
        break;
      case "w":
      case "write-out":
        o.writeOut = v;
        break;
      case "T":
      case "upload-file":
        o.upload = true;
        break;
    }
  };
  for (let k = 0; k < args.length; k++) {
    const a = args[k] as Expanded;
    const t = a.text;
    if (t === "--") {
      o.urls.push(...args.slice(k + 1));
      break;
    }
    if (t.startsWith("--") && t.length > 2) {
      const eq = t.indexOf("=");
      const name = (eq < 0 ? t.slice(2) : t.slice(2, eq)).replace(/^no-/, "");
      if (eq >= 0) apply(name, slice(a, eq + 1));
      else if (LONG_ARG.has(name)) {
        const v = args[++k];
        if (v) apply(name, v);
      } else if (name === "head") o.head = true;
      else if (name === "get") o.get = true;
      continue;
    }
    if (t.startsWith("-") && t.length > 1) {
      for (let c = 1; c < t.length; c++) {
        const f = t[c] as string;
        if (SHORT_ARG.has(f)) {
          const rest = c + 1 < t.length ? slice(a, c + 1) : args[++k];
          if (rest) apply(f, rest);
          break;
        }
        if (f === "I") o.head = true;
        else if (f === "G") o.get = true;
      }
      continue;
    }
    o.urls.push(a);
  }
  return o;
}

const URL_SHAPE = /^(?:([A-Za-z][A-Za-z0-9+.-]*):\/\/)?([^/?#]*)([^?#]*)(\?[^#]*)?/;
const CRLF = /[\r\n]/;

/**
 * 주소 → 호스트 · 경로 자리. 호스트 자리 안에서 호스트 첫 글자 뒤에 시작하는 모르는 자리(http://host$p · $BASE$EP)부터는 경로로 본다
 * — 반복문 변수가 경로를 싣는 꼴. 포트 자리(:$PORT)는 호스트에 둔다
 */
function splitUrl(u: Expanded): { host: string; pathEx: Expanded; query: string } | null {
  const m = URL_SHAPE.exec(u.text);
  if (!m?.[2] || CRLF.test(u.text)) return null;
  const hostStart = m[1] ? m[1].length + 3 : 0;
  let hostEnd = hostStart + m[2].length;
  const cut = u.unknown.find(([a]) => a > hostStart && a < hostEnd && u.text[a - 1] !== ":");
  if (cut) hostEnd = cut[0];
  const rawHost = u.text.slice(hostStart, hostEnd);
  const restEnd = hostStart + m[2].length + (m[3] ?? "").length;
  return {
    host: rawHost.slice(rawHost.lastIndexOf("@") + 1),
    pathEx: slice(u, hostEnd, restEnd),
    query: m[4] ?? "",
  };
}

/** 옵션 · 주소 하나 → 요청. 주소 모양이 아니면 null */
function curlReq(o: CurlOpts, u: Expanded): Omit<CurlReq, "line" | "endLine" | "hidden" | "pipe" | "marker"> | null {
  const parts = splitUrl(u);
  if (!parts) return null;
  const { host, pathEx } = parts;
  const path = pathEx.text || "/";
  let query = parts.query;
  const data = [...o.data];
  let method = o.method;
  if (o.get && data.length) {
    query += (query ? "&" : "?") + data.join("&");
    data.length = 0;
  }
  let body: string | null = null;
  if (o.json.length) body = o.json.join("");
  else if (data.length) body = data.join("&");
  else if (o.form.length) body = o.form.join("\n");
  if (!method) {
    if (o.head) method = "HEAD";
    else if (o.upload) method = "PUT";
    else method = body !== null ? "POST" : "GET";
  }
  const headers: Array<[string, string]> = [["Host", host]];
  const has = (n: string) => o.headers.some(([k]) => k.toLowerCase() === n.toLowerCase());
  if (o.user && !has("authorization")) {
    // -u 이름:비밀번호 → curl 이 보내는 Basic 값. 모르는 자리가 있으면 원래 글로 둔다
    const raw = o.user.text;
    let v = raw;
    if (known(o.user) && /^[\x20-\x7e]*$/.test(raw)) v = btoa(raw.includes(":") ? raw : `${raw}:`);
    headers.push(["Authorization", `Basic ${v}`]);
  }
  if (o.bearer && !has("authorization")) headers.push(["Authorization", `Bearer ${o.bearer}`]);
  if (o.ua && !has("user-agent")) headers.push(["User-Agent", o.ua]);
  if (o.referer && !has("referer")) headers.push(["Referer", o.referer]);
  if (o.cookie && !has("cookie")) {
    // 값에 '=' 가 없으면 쿠키 파일 이름이다(내용은 명령에 없다). 모르는 변수면 그대로 둔다
    const c = o.cookie;
    headers.push(["Cookie", c.text.includes("=") || !known(c) ? c.text : `‹파일 ${c.text}›`]);
  }
  headers.push(...o.headers);
  if (o.json.length) {
    if (!has("content-type")) headers.push(["Content-Type", "application/json"]);
    if (!has("accept")) headers.push(["Accept", "application/json"]);
  } else if (data.length && !has("content-type")) headers.push(["Content-Type", "application/x-www-form-urlencoded"]);
  else if (o.form.length && !has("content-type")) headers.push(["Content-Type", "multipart/form-data"]);
  return {
    method,
    host,
    path,
    pathRe: new RegExp(`^${patternOf(pathEx, "[^?#]*") || "/"}$`),
    wild: pathEx.unknown.length > 0,
    query,
    headers,
    body,
    noBody: o.output !== null,
    writeOut: o.writeOut ? writeOutRe(o.writeOut) : null,
  };
}

/** 주소 후보: '://' 가 든 것이 있으면 그것(또는 변수로 시작하는 것)만 — 모르는 옵션의 값을 주소로 읽지 않게 */
function urlsOf(o: CurlOpts): Expanded[] {
  const full = o.urls.filter((u) => u.text.includes("://") || u.text.startsWith("$"));
  return full.length ? full : o.urls.slice(0, 1);
}

/** echo · printf 가 화면에 찍는 첫 줄의 모양. 글자가 너무 적으면(아무 줄에나 걸려) null */
function markerRe(name: string, args: Expanded[]): RegExp | null {
  let rest = args;
  let escapes = name === "printf";
  if (name === "echo") {
    while (rest[0] && /^-[neE]+$/.test(rest[0].text)) {
      if (rest[0].text.includes("e")) escapes = true;
      rest = rest.slice(1);
    }
  } else if (rest[0]?.text === "--") rest = rest.slice(1);
  if (!rest.length) return null;
  let parts: Expanded[] = rest;
  if (name === "printf") {
    const fmt = rest[0] as Expanded;
    // printf 형식의 %s 등은 아무 글로 본다
    const wild = [...fmt.text.matchAll(/%[-+ #0-9.]*[a-zA-Z]/g)].map(
      (m) => [m.index ?? 0, (m.index ?? 0) + m[0].length] as const,
    );
    parts = [{ text: fmt.text, unknown: [...fmt.unknown, ...wild].sort((x, y) => x[0] - y[0]) }];
  }
  // 낱말을 한 칸 띄어 잇는다
  let text = "";
  const unknown: Array<readonly [number, number]> = [];
  parts.forEach((p, i) => {
    if (i) text += " ";
    for (const [a, b] of p.unknown) unknown.push([text.length + a, text.length + b]);
    text += p.text;
  });
  let joined: Expanded = { text, unknown };
  if (escapes) {
    // \n 으로 나뉘면 처음 찍히는 글이 있는 줄
    const segs = joined.text.split("\\n");
    let at = 0;
    for (const s of segs) {
      if (s.trim()) {
        joined = slice(joined, at, at + s.length);
        break;
      }
      at += s.length + 2;
    }
  }
  const trimmed = joined.text.trim();
  const lead = joined.text.indexOf(trimmed);
  joined = slice(joined, lead, lead + trimmed.length);
  const fixed = joined.text.replace(/\s/g, "").length - joined.unknown.reduce((n, [a, b]) => n + (b - a), 0);
  if (fixed < 3) return null;
  try {
    return new RegExp(`^\\s*${patternOf(joined, ".*?")}\\s*$`);
  } catch {
    return null;
  }
}

/** 표준 출력이 파일로 가는 돌리기의 대상(>&2 · 2> 는 화면에 남는 것으로 본다 — 도구 출력은 둘을 합쳐 받는다). 없으면 null */
function stdoutFile(c: Cmd, vars: Vars): string | null {
  for (const { op, target } of c.redirs) {
    if (!/^(?:1?>>?\|?|&>>?)$/.test(op) || !target) continue;
    const t = expand(target, vars).text;
    if (t !== "/dev/stderr" && t !== "/dev/tty") return t;
  }
  return null;
}

/** 명령 이름(앞의 if · do 같은 말과 sudo · timeout · env 를 걷은 뒤) */
function commandName(words: Word[]): { name: string; args: Word[] } {
  let w = words;
  while (w.length && (KEYWORDS.has(literalAt(w) ?? "") || WRAPPERS.has(literalAt(w) ?? ""))) w = w.slice(1);
  if (literalAt(w) === "timeout") {
    w = w.slice(1);
    while (w.length && /^-/.test(literalAt(w) ?? "")) w = w.slice(1);
    w = w.slice(1);
  }
  if (literalAt(w) === "env") {
    w = w.slice(1);
    while (w.length && ASSIGN.test(literalAt(w) ?? "")) w = w.slice(1);
  }
  return { name: (literalAt(w) ?? "").replace(/^.*\//, ""), args: w.slice(1) };
}

/** echo "$V" · printf '%s' "$V" 처럼 변수 하나만 찍는가 — 그 변수 이름 */
function printsOnly(name: string, args: Word[]): string | null {
  let rest = args;
  if (name === "echo") while (rest.length && /^-[neE]+$/.test(literalAt(rest) ?? "")) rest = rest.slice(1);
  else if (name === "printf") {
    if (literalAt(rest) === "--") rest = rest.slice(1);
    if (!/^%s(?:\\n)?$/.test(literalAt(rest) ?? "")) return null;
    rest = rest.slice(1);
  } else return null;
  const only = rest.length === 1 ? rest[0]?.parts : undefined;
  const p = only?.length === 1 ? only[0] : undefined;
  return p && "ref" in p && NAME.test(p.ref) ? p.ref : null;
}

/**
 * 셸 글을 읽는다. 명령은 적힌 순서(실행 순서)로 보고, $(…) 안의 명령은 바깥 명령보다 먼저 본다. 반복문은 한 번만 읽고 반복
 * 변수는 모르는 값으로 둔다. 응답을 변수나 파일로 받았다가 뒤에서 echo "$V" · cat 파일 로 찍으면 그 자리를 응답 자리로 본다
 */
export function readShell(src: string): ShellRead {
  const curls: CurlReq[] = [];
  const markers: ShellMarker[] = [];
  const vars: Vars = new Map();
  /** 응답을 통째로 담은 변수 · 파일 → curl 번호 */
  const heldVar = new Map<string, number>();
  const heldFile = new Map<string, number[]>();
  let lastMarker = -1;
  /** 담아 둔 응답이 이 자리에서 찍힌다 */
  const release = (idx: number, pipe: string[]) => {
    const c = curls[idx];
    if (!c) return;
    c.hidden = false;
    c.noBody = false;
    c.marker = lastMarker;
    c.pipe = pipe;
  };
  const run = (text: string, captured: boolean, depth: number, lineBase: number) => {
    if (depth > MAX_DEPTH) return;
    const cmds = commands(lex(text));
    for (let ci = 0; ci < cmds.length; ci++) {
      const c = cmds[ci] as Cmd;
      // 파이프라인: 이 명령 뒤로 | 로 이어진 명령들. 출력은 마지막 명령을 거쳐 찍힌다
      const piped: Cmd[] = [];
      for (let k = ci; k < cmds.length - 1 && /^\|&?$/.test((cmds[k] as Cmd).next); k++) piped.push(cmds[k + 1] as Cmd);
      const tail = piped[piped.length - 1] ?? c;
      const shown = !captured && stdoutFile(tail, vars) === null;
      const pipe = piped.map((x) => commandName(x.words).name).filter(Boolean);
      // $(…) 안의 명령을 먼저(출력은 변수로 가므로 화면 구분 줄 · 응답이 없다). 담긴 curl 을 낱말별로 적어 둔다
      const held = new Map<Word, number[]>();
      for (const w of c.words)
        for (const part of w.parts) {
          if (!("sub" in part) || !part.sub) continue;
          const before = curls.length;
          run(part.sub, true, depth + 1, lineBase + w.line);
          if (curls.length > before)
            held.set(w, [
              ...(held.get(w) ?? []),
              ...Array.from({ length: curls.length - before }, (_, i) => before + i),
            ]);
        }
      let words = c.words;
      while (words.length && KEYWORDS.has(literalAt(words) ?? "")) words = words.slice(1);
      const first = literalAt(words);
      if (first === "for" || first === "select") {
        const v = literalAt(words, 1);
        if (v && NAME.test(v)) vars.set(v, UNKNOWN);
        continue;
      }
      if (first === "read") {
        for (const w of words.slice(1)) {
          const v = literal(w);
          if (v && NAME.test(v)) vars.set(v, UNKNOWN);
        }
        continue;
      }
      if (first && /^(?:export|local|declare|readonly|typeset)$/.test(first)) words = words.slice(1);
      const assigns: Array<[string, Expanded, Word]> = [];
      while (words.length) {
        const w = words[0] as Word;
        const head = w.parts[0];
        const m = head && "lit" in head ? ASSIGN.exec(head.lit) : null;
        if (!m || !head || !("lit" in head)) break;
        const value = expand({ ...w, parts: [{ lit: head.lit.slice(m[0].length) }, ...w.parts.slice(1)] }, vars);
        const name = m[1] as string;
        const prev = vars.get(name);
        const joined: Expanded =
          m[2] && prev && prev !== UNKNOWN
            ? {
                text: prev.text + value.text,
                unknown: [
                  ...prev.unknown,
                  ...value.unknown.map(([x, y]) => [x + prev.text.length, y + prev.text.length] as const),
                ],
              }
            : value;
        assigns.push([name, joined, w]);
        words = words.slice(1);
      }
      if (!words.length) {
        for (const [n, v, w] of assigns) {
          vars.set(n, v);
          // V=$(curl …) — 파이프 없이 응답을 통째로 담았으면 뒤에서 echo "$V" 할 때 찍힌다
          const idx = held.get(w);
          const only = idx?.length === 1 ? curls[idx[0] as number] : undefined;
          if (only && !only.pipe.length && w.parts.length === 2) heldVar.set(n, idx?.[0] as number);
          else heldVar.delete(n);
        }
        continue;
      }
      const { name, args: argWords } = commandName(words);
      const args = argWords.map((w) => expand(w, vars));
      if ((name === "echo" || name === "printf") && shown) {
        const v = printsOnly(name, argWords);
        const idx = v ? heldVar.get(v) : undefined;
        if (idx !== undefined) {
          release(idx, pipe);
          continue;
        }
        const re = piped.length ? null : markerRe(name, args);
        if (re) {
          markers.push({ re, line: lineBase + c.line });
          lastMarker = markers.length - 1;
        }
        continue;
      }
      if (name === "cat" && shown) {
        for (const a of args) for (const idx of heldFile.get(a.text) ?? []) release(idx, pipe);
        continue;
      }
      if (name !== "curl") continue;
      const o = curlOpts(args);
      const file = stdoutFile(tail, vars);
      const start = curls.length;
      for (const u of urlsOf(o)) {
        const r = curlReq(o, u);
        if (r)
          curls.push({
            ...r,
            line: lineBase + c.line,
            endLine: lineBase + c.end,
            hidden: !shown,
            pipe,
            marker: shown ? lastMarker : -1,
          });
      }
      // 응답을 파일로 받았으면(> 파일 · -o 파일) 뒤에서 cat 파일 할 때 찍힌다
      let out: string | null = null;
      if (o.output && known(o.output)) out = o.output.text;
      else if (!captured && !piped.length) out = file;
      if (out && curls.length > start)
        heldFile.set(
          out,
          Array.from({ length: curls.length - start }, (_, i) => start + i),
        );
    }
  };
  run(src.length > MAX_SCRIPT ? src.slice(0, MAX_SCRIPT) : src, false, 0, 0);
  return { curls, markers };
}

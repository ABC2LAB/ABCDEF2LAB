import { expect, it } from "vitest";

import { readShell } from "../live/shellCurl";

/** curl 한 개만 있는 명령의 그 curl */
function only(src: string) {
  const { curls } = readShell(src);
  expect(curls).toHaveLength(1);
  return curls[0] as (typeof curls)[number];
}

it("주소 · 메서드 · 헤더 · 본문: 아는 변수는 값으로, 모르는 변수는 이름 그대로 — curl 이 스스로 붙이는 형식 헤더도 그린다", () => {
  const c = only(
    'BASE=https://t.test\nTOKEN="abc"\ncurl -s -X POST "$BASE/api/x" -H "Authorization: Bearer $TOKEN" -d \'{"a":1}\'',
  );
  expect(c).toMatchObject({ method: "POST", host: "t.test", path: "/api/x", query: "", body: '{"a":1}', line: 2 });
  // -d 는 JSON 이어도 curl 이 폼 형식으로 보낸다(명령 그대로)
  expect(c.headers).toEqual([
    ["Host", "t.test"],
    ["Authorization", "Bearer abc"],
    ["Content-Type", "application/x-www-form-urlencoded"],
  ]);
  expect(only('curl -s "$BASE/users?id=1"')).toMatchObject({ host: "$BASE", path: "/users", query: "?id=1" });
  expect(only("curl -s --json '{\"k\":1}' https://t.test/j").headers).toEqual([
    ["Host", "t.test"],
    ["Content-Type", "application/json"],
    ["Accept", "application/json"],
  ]);
  expect(only("curl -sI https://t.test/h").method).toBe("HEAD");
  expect(only("curl -s -u admin:pw https://t.test/b").headers).toContainEqual(["Authorization", "Basic YWRtaW46cHc="]);
  expect(only('curl -s -b "sid=1; x=2" -A agent -e https://t.test/ref https://t.test/k').headers).toEqual([
    ["Host", "t.test"],
    ["User-Agent", "agent"],
    ["Referer", "https://t.test/ref"],
    ["Cookie", "sid=1; x=2"],
  ]);
  // 여러 줄(\) 명령은 줄 범위로
  expect(only('curl -s \\\n  -H "X-A: 1" \\\n  https://t.test/c')).toMatchObject({ line: 0, endLine: 2 });
});

it("-G 는 본문을 질의로, --data-urlencode 는 curl 처럼 % 로 바꾼다(파일 · 모르는 값은 그대로)", () => {
  const c = only(
    'curl -s -G https://t.test/s -d q=1 --data-urlencode "n=a b/é" --data-urlencode "=x&y" --data-urlencode "@f.txt"',
  );
  expect(c).toMatchObject({ method: "GET", body: null, query: "?q=1&n=a%20b%2F%C3%A9&x%26y&@f.txt" });
  expect(only('curl -s https://t.test/s --data-urlencode "n=$V"').body).toBe("n=$V");
});

it("반복문 · 명령 치환 자리는 경로 틀(wild)로 — 그 자리는 아무 경로 조각", () => {
  const loop = only('for id in 1 2 3; do curl -s "https://t.test/u/$id"; done');
  expect(loop).toMatchObject({ path: "/u/$id", wild: true });
  expect(loop.pathRe.test("/u/77")).toBe(true);
  expect(loop.pathRe.test("/v/77")).toBe(false);
  const sub = only('curl -s "https://t.test/u/$(cat id.txt)/x"');
  expect(sub).toMatchObject({ wild: true });
  expect(sub.pathRe.test("/u/9/x")).toBe(true);
  // 호스트 뒤에 바로 붙은 변수는 경로 자리(http://host$p)
  expect(only('for p in /a /b; do curl -s "https://t.test$p"; done')).toMatchObject({ host: "t.test", path: "$p" });
});

it('화면에 안 찍히는 curl(변수 · 파일로 받음)은 숨김, 뒤에서 echo "$V" · printf · cat 파일로 찍으면 그 자리 구분 줄로', () => {
  const sub = readShell(
    'T=$(curl -s -X POST https://t.test/login -d a | jq -r .t)\ncurl -s https://t.test/me -H "X: $T"',
  );
  expect(sub.curls.map((c) => [c.path, c.hidden, c.pipe])).toEqual([
    ["/login", true, ["jq"]],
    ["/me", false, []],
  ]);
  // 모르는 변수(명령 치환 값)는 이름 그대로
  expect(sub.curls[1]?.headers).toContainEqual(["X", "$T"]);
  const held = readShell('V=$(curl -s https://t.test/v)\necho "=== V ==="\necho "$V"');
  expect(held.curls.map((c) => [c.hidden, c.marker])).toEqual([[false, 0]]);
  const printed = readShell('V=$(curl -s https://t.test/v)\nprintf -- "%s\\n" "$V"');
  expect(printed.curls[0]?.hidden).toBe(false);
  const file = readShell(
    'echo "=== A ==="\ncurl -s -o /tmp/a.json https://t.test/a\necho "=== B ==="\ncat /tmp/a.json',
  );
  expect(file.curls.map((c) => [c.hidden, c.noBody, c.marker])).toEqual([[false, false, 1]]);
  const redirected = readShell("curl -s https://t.test/r > out.txt");
  expect(redirected.curls[0]?.hidden).toBe(true);
  expect(readShell("curl -s https://t.test/r > out.txt\ncat out.txt").curls[0]?.hidden).toBe(false);
  // -o 로 버린 본문 · -w 로 찍은 상태 코드
  const w = only('curl -s -o /dev/null -w "%{http_code}\\n" https://t.test/w');
  expect(w.noBody).toBe(true);
  expect(w.writeOut?.test("404\n")).toBe(true);
});

it("구분 줄: echo · printf(%s 는 아무 글) — 3글자 넘게 고정 글이 있어야 하고, printf -v 는 찍지 않는다", () => {
  const r = readShell(
    'for u in a b; do printf -- "--- %s ---\\n" "$u"; curl -s https://t.test/x; done\nprintf -v X "=== %s ===" a\necho hi\necho -e "\\n=== Z ===\\n"',
  );
  expect(r.markers.map((m) => [m.line, m.re.test("--- user a ---"), m.re.test("=== Z ===")])).toEqual([
    [0, true, false],
    [3, false, true],
  ]);
  expect(r.curls[0]?.marker).toBe(0);
});

it("헤어독 본문 · 주석 · 넘겨받은 명령 이름은 curl 로 보지 않는다, 넘긴 곳은 pipe 로", () => {
  expect(
    readShell("cat <<EOF\ncurl -s https://t.test/not\nEOF\ncurl -s https://t.test/a").curls.map((c) => c.path),
  ).toEqual(["/a"]);
  expect(readShell("# curl -s https://t.test/not\necho done").curls).toEqual([]);
  expect(only("curl -s https://t.test/p | python3 -m json.tool | head -5").pipe).toEqual(["python3", "head"]);
  expect(only("timeout 10 curl -s https://t.test/t").path).toBe("/t");
});

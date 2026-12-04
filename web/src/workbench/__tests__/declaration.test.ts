import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/diagnosis/api", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/lib/diagnosis/api")>();
  return { ...real, apiFetch: vi.fn() };
});

import { ApiError, apiFetch } from "@/lib/diagnosis/api";

import {
  type AccountRoles,
  confirmable,
  credentialFields,
  type DeclarationDraft,
  type DeclarationTarget,
  draftFieldOf,
  draftFromStored,
  emptyCreate,
  emptyRead,
  getDeclaration,
  getDeclarationTargetScope,
  getDeclarationTargets,
  hasCredentialText,
  looksLikeSecretName,
  normalizeDraft,
  parseDeclarationResponse,
  readComparable,
  readOnlyType,
  rejectedFieldOf,
  roleReadiness,
  saveDeclaration,
  saveFailureOf,
  scopeWarnings,
  secretFieldsInTemplate,
  type TypeDraft,
  toRequestBody,
  validateDraft,
} from "../live/declaration";

const api = vi.mocked(apiFetch);
beforeEach(() => api.mockReset());

// e3contract run_test.go declaration() 과 같은 합성 선언(실제 앱 경로 아님)
const ownerOnly = (type: string, path: string): TypeDraft => ({
  type,
  sharing: "owner_only",
  ownerOnlyFields: ["body"],
  create: {
    path,
    method: "POST",
    bodyKind: "json",
    bodyTemplate: '{"title":"t"}',
    markerField: "body",
    idPath: "id",
    idField: "",
  },
  read: { pathTemplate: `${path}/{id}`, dataPath: ".", statusPath: "", normalValue: "" },
});
const shared = (type: string): TypeDraft => ({
  type,
  sharing: "shared",
  ownerOnlyFields: [],
  create: emptyCreate(),
  read: emptyRead(),
});
const base = (): DeclarationDraft => ({
  identity: { path: "/api/me", subjectIdPath: "id" },
  types: [ownerOnly("note", "/api/notes"), shared("post"), ownerOnly("secret", "/api/secrets")],
});
const edit = (f: (d: DeclarationDraft) => void): DeclarationDraft => {
  const d = structuredClone(base());
  f(d);
  return d;
};
const fields = (d: DeclarationDraft) => validateDraft(d).map((i) => i.field);

/** 서버가 낼 저장 레코드(Go Declaration JSON — 공유 종류도 빈 create·read 를 칸째 냄, 빈 목록은 null). */
const storedJson = (over: Record<string, unknown> = {}) => ({
  version: "e3-product-declaration/v1",
  target_ref: "target-1",
  target_approval_revision: "3",
  declared_by: "operator-1",
  declared_at: "2026-11-18T00:00:00.000000Z",
  identity: { path: "/api/me", subject_id_path: "id" },
  types: [
    {
      type: "note",
      sharing: "owner_only",
      owner_only_fields: ["body"],
      create: {
        path: "/api/notes",
        method: "POST",
        body_kind: "json",
        body_template: '{"title":"t"}',
        marker_field: "body",
        id_path: "id",
      },
      read: { path_template: "/api/notes/{id}", data_path: "." },
    },
    {
      type: "post",
      sharing: "shared",
      owner_only_fields: null,
      create: { path: "", method: "", body_kind: "", body_template: "", marker_field: "", id_path: "" },
      read: { path_template: "", data_path: "" },
    },
  ],
  ...over,
});

describe("validateDraft (e3contract Declaration.Validate 화면 사본)", () => {
  it("기본 선언은 통과하고, 공유 종류는 시험 대상이 아니다", () => {
    expect(validateDraft(base())).toEqual([]);
    expect(base().types.map(confirmable)).toEqual([true, false, true]);
  });

  it.each<[string, (d: DeclarationDraft) => void, string]>([
    ["no_types", (d) => (d.types = []), "types"],
    ["dup", (d) => (d.types[2].type = "note"), "types.2.type"],
    ["identity_path", (d) => (d.identity.path = "/api/me?x=1"), "identity.path"],
    ["identity_subject", (d) => (d.identity.subjectIdPath = ""), "identity.subjectIdPath"],
    ["type_name", (d) => (d.types[0].type = "Note"), "types.0.type"],
    ["marker_not_owner", (d) => (d.types[0].create.markerField = "title"), "types.0.create.markerField"],
    ["no_owner_fields", (d) => (d.types[0].ownerOnlyFields = []), "types.0.ownerOnlyFields"],
    ["create_get", (d) => (d.types[0].create.method = "GET" as never), "types.0.create.method"],
    ["create_delete", (d) => (d.types[0].create.method = "DELETE" as never), "types.0.create.method"],
    ["create_dotdot", (d) => (d.types[0].create.path = "/api/../notes"), "types.0.create.path"],
    ["create_template", (d) => (d.types[0].create.path = "/api/{id}"), "types.0.create.path"],
    ["body_not_object", (d) => (d.types[0].create.bodyTemplate = "[1]"), "types.0.create.bodyTemplate"],
    ["body_null", (d) => (d.types[0].create.bodyTemplate = "null"), "types.0.create.bodyTemplate"],
    ["body_has_marker", (d) => (d.types[0].create.bodyTemplate = '{"body":"x"}'), "types.0.create.bodyTemplate"],
    ["read_no_id", (d) => (d.types[0].read.pathTemplate = "/api/notes"), "types.0.read.pathTemplate"],
    ["read_two_ids", (d) => (d.types[0].read.pathTemplate = "/api/{id}/{id}"), "types.0.read.pathTemplate"],
    ["read_other_brace", (d) => (d.types[0].read.pathTemplate = "/api/{x}/{id}"), "types.0.read.pathTemplate"],
    ["read_data", (d) => (d.types[0].read.dataPath = ""), "types.0.read.dataPath"],
    ["status_half", (d) => (d.types[0].read.statusPath = "status"), "types.0.read.statusPath"],
    ["sharing", (d) => (d.types[0].sharing = "public" as never), "types.0.sharing"],
    ["id_path", (d) => (d.types[0].create.idPath = ""), "types.0.create.idPath"],
    // 객체 ID 출처는 둘 중 하나만(id_path 또는 id_field, e3contract Validate와 같음)
    ["id_both", (d) => (d.types[0].create.idField = "title_id"), "types.0.create.idField"],
    [
      "id_field_is_marker",
      (d) => Object.assign(d.types[0].create, { idPath: "", idField: "body" }),
      "types.0.create.idField",
    ],
    [
      "id_field_under_marker",
      (d) => Object.assign(d.types[0].create, { idPath: "", idField: "body.id" }),
      "types.0.create.idField",
    ],
    [
      "id_field_above_marker",
      (d) => {
        Object.assign(d.types[0].create, { idPath: "", idField: "meta", markerField: "meta.body" });
        d.types[0].ownerOnlyFields = ["meta.body"];
      },
      "types.0.create.idField",
    ],
    [
      "id_field_in_body",
      (d) => Object.assign(d.types[0].create, { idPath: "", idField: "title" }),
      "types.0.create.bodyTemplate",
    ],
    [
      "id_field_form_dotted",
      (d) => Object.assign(d.types[0].create, { idPath: "", idField: "a.b", bodyKind: "form", bodyTemplate: "a=1" }),
      "types.0.create.idField",
    ],
    [
      "id_field_form_in_body",
      (d) => Object.assign(d.types[0].create, { idPath: "", idField: "a", bodyKind: "form", bodyTemplate: "a=1" }),
      "types.0.create.bodyTemplate",
    ],
    [
      "form_dotted",
      (d) => {
        d.types[0].create = { ...d.types[0].create, bodyKind: "form", bodyTemplate: "a=1", markerField: "a.b" };
        d.types[0].ownerOnlyFields = ["a.b"];
      },
      "types.0.create.bodyTemplate",
    ],
    [
      "form_has_marker",
      (d) => (d.types[0].create = { ...d.types[0].create, bodyKind: "form", bodyTemplate: "body=1" }),
      "types.0.create.bodyTemplate",
    ],
    [
      "form_semicolon",
      (d) => (d.types[0].create = { ...d.types[0].create, bodyKind: "form", bodyTemplate: "a=1;b=2" }),
      "types.0.create.bodyTemplate",
    ],
    [
      "form_bad_percent",
      (d) => (d.types[0].create = { ...d.types[0].create, bodyKind: "form", bodyTemplate: "a=%zz" }),
      "types.0.create.bodyTemplate",
    ],
    ["body_kind", (d) => (d.types[0].create.bodyKind = "xml" as never), "types.0.create.bodyKind"],
  ])("%s 이면 그 칸을 거부한다", (_, change, field) => {
    expect(fields(edit(change))).toContain(field);
  });

  it("경로 모양: 512바이트 상한(UTF-8), 비ASCII 는 받고 공백·제어 문자·역슬래시는 받지 않는다", () => {
    const at = (path: string) => fields(edit((d) => (d.types[0].create.path = path)));
    expect(at(`/${"a".repeat(511)}`)).not.toContain("types.0.create.path");
    expect(at(`/${"a".repeat(512)}`)).toContain("types.0.create.path");
    expect(at(`/${"가".repeat(170)}`)).not.toContain("types.0.create.path"); // 1 + 510 바이트
    expect(at(`/${"가".repeat(171)}`)).toContain("types.0.create.path"); // 1 + 513 바이트
    expect(at("/api/메모")).not.toContain("types.0.create.path");
    for (const bad of ["api/notes", "/api/no tes", "/api/notes\u0007", "/api\\notes", "/api/notes#x", "/api/./notes"])
      expect(at(bad)).toContain("types.0.create.path");
  });

  it("form 틀: '+'·정상 % 는 받고, 표식 칸은 풀린 이름으로 비교한다", () => {
    const form = (bodyTemplate: string) =>
      fields(edit((d) => (d.types[0].create = { ...d.types[0].create, bodyKind: "form", bodyTemplate })));
    expect(form("title=a+b&memo=%EA%B0%80")).not.toContain("types.0.create.bodyTemplate");
    expect(form("b%6Fdy=1")).toContain("types.0.create.bodyTemplate"); // b%6Fdy = body
  });

  it("공유 종류는 요청 칸을 보지 않는다(정규화가 비운다)", () => {
    const d = edit((x) => (x.types[1].create.path = "/api/posts"));
    expect(validateDraft(d)).toEqual([]);
    expect(normalizeDraft(d).types.find((t) => t.type === "post")?.create).toEqual(emptyCreate());
  });
});

describe("자격 차단(절대규칙 2)", () => {
  it.each([
    ['{"title":"t","password":"x"}', "password"],
    ['{"title":"t","user":{"accessToken":"x"}}', "user.accessToken"],
    ['{"title":"t","api_key":"x"}', "api_key"],
    ['{"title":"t","h":"Bearer abc"}', "h"],
    ['{"title":"t","note":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.x"}', "note"],
    ['{"title":"t","pwd":"x"}', "pwd"],
  ])("JSON %s → 저장을 막고 칸 이름만 알린다", (tpl, name) => {
    const d = edit((x) => (x.types[0].create.bodyTemplate = tpl));
    const msg = validateDraft(d).find((i) => i.field === "types.0.create.bodyTemplate")?.message ?? "";
    expect(msg).toContain(name);
    expect(msg).not.toMatch(/Bearer abc|eyJhbGci/); // 값 원문은 문구에 없다
  });

  it("form 틀의 자격 이름·값도 막는다", () => {
    expect(secretFieldsInTemplate("form", "title=a&session_id=1")).toEqual(["session_id"]);
    expect(secretFieldsInTemplate("form", "title=a&h=Basic%20eA")).toEqual(["h"]);
  });

  // 5차 리뷰: 서버 dlp.CredentialText 가 가리는 형식(#705 CredentialField 가 저장을 거부) — 결과는 Go 로 같은 입력을 돌려 맞춘 값
  it.each<[string, boolean]>([
    ['{"note":"Cookie: sid=abc"}', true],
    ["Cookie: a=b", true],
    ["set-cookie:x", true],
    ["Authorization: Basic eA==", true],
    ["Proxy-Authorization:\tx", true],
    ["COO\u212AIE: z", true], // Go (?i) 는 켈빈 기호를 k 로 접는다
    ["authorization:''", true],
    ['password="a b"', true],
    ["api-key=1", true],
    ["client_secret: x", true],
    ["session_id=1", true],
    ["Bearer abc", true],
    ["\u017Fbearer x", true], // ſ 는 Go \b 에서 단어 문자가 아니다
    ["eyJa.b.c", true],
    ["-----BEGIN RSA PRIVATE KEY-----\nx\n-----END RSA PRIVATE KEY-----", true],
    ["x", false],
    ["author=1", false],
    ['{"cookie_consent":true}', false],
    ["/api/notes/{id}", false],
    ['{"title":"t"}', false],
    ["token\u00a0=1", false], // Go \s 는 NBSP 를 공백으로 보지 않는다
    ["", false],
  ])("hasCredentialText(%j) = %s (서버와 같음)", (v, want) => {
    expect(hasCredentialText(v)).toBe(want);
  });

  it("본문 틀 말고 다른 칸의 자격 형식도 서버처럼 막고, 칸 이름만 알린다", () => {
    const cases: [string, (d: DeclarationDraft) => void][] = [
      [
        "types.0.create.bodyTemplate",
        (d) => (d.types[0].create.bodyTemplate = '{"title":"t","note":"Cookie: sid=synthetic"}'),
      ],
      [
        "types.0.read.normalValue",
        (d) => {
          d.types[0].read.statusPath = "status";
          d.types[0].read.normalValue = "Cookie: sid=synthetic";
        },
      ],
      [
        "types.0.create.bodyTemplate",
        (d) => {
          d.types[0].create.bodyKind = "form";
          d.types[0].create.bodyTemplate = "title=a&h=Cookie%3A%20sid%3Dx&cookie=sid";
        },
      ],
    ];
    for (const [field, f] of cases) {
      const issue = validateDraft(edit(f)).find((i) => /자격 값 모양/.test(i.message));
      expect(issue?.field).toBe(field);
      expect(issue?.message).not.toContain("synthetic");
    }
    // 공유 종류는 요청 칸을 보내지 않으므로 보지 않는다(서버도 정규화 뒤 빈 칸)
    expect(
      validateDraft(edit((d) => (d.types[1].create.bodyTemplate = "Cookie: sid=x"))).some((i) =>
        /자격 값 모양/.test(i.message),
      ),
    ).toBe(false);
  });

  // 6차 리뷰: 검사 문구는 입력 원문을 되풀이하지 않는다(자격 값을 잘못 넣은 칸이 경고에 다시 보이지 않게)
  it("검사 문구에 입력 원문을 넣지 않는다(겹친 이름 · 형식 밖 필드 · 자격 모양 키 이름)", () => {
    const leak = "Bearer synthetic-bearer-value";
    const jwt = "eyJsynthetic.eyJpayload.sig";
    const cases: ((d: DeclarationDraft) => void)[] = [
      (d) => {
        d.types[0].type = leak;
        d.types[2].type = leak;
      },
      (d) => (d.types[0].ownerOnlyFields = ["body", leak]),
      (d) => (d.types[0].ownerOnlyFields = ["body", jwt, jwt]),
      (d) => (d.types[0].create.bodyTemplate = `{"title":"t","Authorization: ${leak}":"x"}`),
      (d) => {
        d.types[0].create.bodyKind = "form";
        d.types[0].create.bodyTemplate = `title=t&${encodeURIComponent(`token: ${leak}`)}=x`;
      },
    ];
    for (const f of cases) {
      const issues = validateDraft(edit(f));
      expect(issues.length).toBeGreaterThan(0);
      for (const i of issues) {
        expect(i.message).not.toContain("synthetic");
        expect(i.message).not.toContain("eyJ");
      }
    }
    // 겹침은 몇 번째인지로 알린다
    expect(
      validateDraft(
        edit((d) => {
          d.types[0].type = leak;
          d.types[2].type = leak;
        }),
      ).find((i) => i.field === "types.2.type")?.message,
    ).toBe("자원 종류 이름이 1번 종류와 겹칩니다.");
    expect(validateDraft(edit((d) => (d.types[0].ownerOnlyFields = ["body", "body"]))).map((i) => i.message)).toContain(
      "소유자 전용 필드 2번째가 앞의 필드와 겹칩니다.",
    );
  });

  it("author · passenger · passage · title 같은 정상 이름은 막지 않는다", () => {
    for (const k of ["author", "passenger", "passage", "title", "subtitle", "description"])
      expect(looksLikeSecretName(k)).toBe(false);
    for (const k of ["pass", "auth", "Auth-Token", "sessionId", "SID", "otp"])
      expect(looksLikeSecretName(k)).toBe(true);
  });
});

/** #705 조회 응답(productDeclarationView) — 최상위 감사·판 칸은 안쪽 레코드와 같은 값. */
type Json = Record<string, unknown>;
const activeRes = (decl: Json = storedJson(), over: Json = {}) => ({
  state: "active",
  target_revision: Number(decl.target_approval_revision),
  declared_by: decl.declared_by,
  declared_at: decl.declared_at,
  declaration: decl,
  ...over,
});
const invalidRes = (reason: string, decl: Json = storedJson()) => ({
  ...activeRes(decl),
  state: "invalid",
  invalid_reason: reason,
});
const noneRes = { state: "none", declaration: null };

describe("normalizeDraft · toRequestBody", () => {
  it("종류·소유자 전용 필드를 오름차순으로 맞추고, 서버가 채우는 칸은 보내지 않는다", () => {
    const d = edit((x) => {
      x.types = [x.types[2], x.types[0], x.types[1]];
      x.types[0].ownerOnlyFields = ["memo", "body"];
    });
    expect(normalizeDraft(d).types.map((t) => t.type)).toEqual(["note", "post", "secret"]);
    const body = toRequestBody(d, 7);
    // #705: {"target_revision": N, "declaration": {"identity", "types"}} — 서버가 채우는 칸은 보내면 거부된다
    expect(Object.keys(body).sort()).toEqual(["declaration", "target_revision"]);
    expect(body.target_revision).toBe(7);
    const decl = body.declaration as Json;
    expect(Object.keys(decl).sort()).toEqual(["identity", "types"]);
    const types = decl.types as Record<string, unknown>[];
    expect(types[1]).toEqual({ type: "post", sharing: "shared" });
    expect(types[2].owner_only_fields).toEqual(["body", "memo"]);
    expect(types[0].read).toEqual({ path_template: "/api/notes/{id}", data_path: "." });
  });

  it("상태 칸을 쓰면 둘 다 보낸다", () => {
    const d = edit((x) => (x.types[0].read = { ...x.types[0].read, statusPath: "status", normalValue: "success" }));
    expect(((toRequestBody(d, 1).declaration as Json).types as Record<string, Json>[])[0].read).toMatchObject({
      status_path: "status",
      normal_value: "success",
    });
  });
});

describe("parseDeclarationResponse (닫힌 파서)", () => {
  it("서버 none · active · invalid 를 화면 none · current · invalidated 로 나눈다", () => {
    expect(parseDeclarationResponse(noneRes, "target-1")).toEqual({ state: "none" });
    const cur = parseDeclarationResponse(activeRes(), "target-1");
    expect(cur.state).toBe("current");
    if (cur.state === "current") {
      expect(cur.declaration.declaredBy).toBe("operator-1");
      expect(cur.declaration.targetApprovalRevision).toBe("3");
      expect(cur.declaration.types.map((t) => t.type)).toEqual(["note", "post"]);
    }
    for (const reason of ["target_reapproved", "target_expired"]) {
      const inv = parseDeclarationResponse(invalidRes(reason), "target-1");
      expect(inv.state).toBe("invalidated");
      if (inv.state === "invalidated") expect(inv.reason).toBe(reason);
    }
  });

  it.each<[string, unknown]>([
    ["모르는 상태", { state: "draft" }],
    ["예전 가정 상태 이름(current)", { state: "current", declaration: storedJson() }],
    ["none 인데 declaration 칸 없음", { state: "none" }],
    ["none 인데 선언이 있음", { state: "none", declaration: storedJson() }],
    ["모르는 최상위 키", { ...noneRes, extra: 1 }],
    ["active 에 최상위 감사 칸 없음", { state: "active", declaration: storedJson() }],
    ["최상위 판이 안쪽과 다름", activeRes(storedJson(), { target_revision: 4 })],
    ["최상위 선언자가 안쪽과 다름", activeRes(storedJson(), { declared_by: "operator-2" })],
    ["최상위 시각이 안쪽과 다름", activeRes(storedJson(), { declared_at: "2026-11-18T00:00:01Z" })],
    ["판이 다름", activeRes(storedJson({ version: "e3-product-declaration/v0" }))],
    ["모르는 선언 키", activeRes({ ...storedJson(), note: "x" })],
    ["감사 칸 없음", activeRes({ ...storedJson(), declared_by: undefined })],
    ["시각 깨짐", activeRes(storedJson({ declared_at: "어제" }))],
    ["정렬 어긋남", activeRes(storedJson({ types: [...storedJson().types].reverse() }))],
    [
      "공유 종류에 요청 칸",
      activeRes(
        storedJson({
          types: [
            storedJson().types[0],
            { type: "post", sharing: "shared", create: { ...storedJson().types[0].create } },
          ],
        }),
      ),
    ],
    [
      "규칙 위반(조회 틀에 {id} 없음)",
      activeRes(
        storedJson({
          types: [{ ...storedJson().types[0], read: { path_template: "/api/notes", data_path: "." } }],
        }),
      ),
    ],
    ["무효 사유 없음", { ...activeRes(), state: "invalid" }],
    ["모르는 무효 사유", invalidRes("target_deleted")],
    ["배열", []],
    // 5차 리뷰: 다른 대상의 정상 모양 선언(target_ref 가 요청 대상과 다름)
    ["유효 선언의 대상이 다름", activeRes(storedJson({ target_ref: "target-2" }))],
    ["무효 선언의 대상이 다름", invalidRes("target_reapproved", storedJson({ target_ref: "target-2" }))],
  ])("%s → invalid(빈 선언으로 바꾸지 않는다)", (_, res) => {
    expect(parseDeclarationResponse(res, "target-1")).toEqual({ state: "invalid" });
  });
});

describe("API", () => {
  const target: DeclarationTarget = {
    id: "t-1",
    origin: "https://app.example",
    state: "approved",
    revision: 3,
    pathPrefixes: ["/api"],
    methods: ["GET", "POST"],
    scopeKnown: true,
  };

  it("404 target_not_found 는 대상 없음, 코드 없는 404·405·501 은 라우트 없음 — 둘 다 선언 없음과 다르다. 그 밖은 던진다", async () => {
    api.mockRejectedValueOnce(new ApiError(404, "target_not_found"));
    await expect(getDeclaration("t-1")).resolves.toEqual({ state: "not_found" });
    for (const status of [404, 405, 501]) {
      api.mockRejectedValueOnce(new ApiError(status, `HTTP ${status}`));
      await expect(getDeclaration("t-1")).resolves.toEqual({ state: "unavailable" });
    }
    api.mockRejectedValueOnce(new ApiError(503, "product_control_unavailable"));
    await expect(getDeclaration("t-1")).rejects.toBeInstanceOf(ApiError);
    api.mockResolvedValueOnce(noneRes);
    await expect(getDeclaration("t/1")).resolves.toEqual({ state: "none" });
    expect(api).toHaveBeenLastCalledWith(
      "/api/product/targets/t%2F1/declaration",
      expect.objectContaining({ cache: "no-store" }),
    );
  });

  it("대상 목록은 승인된 · 판이 있는 대상만", async () => {
    api.mockResolvedValueOnce({
      targets: [
        {
          id: "a",
          origin: "https://a.example",
          state: "approved",
          revision: 2,
          path_prefixes: ["/api"],
          methods: ["GET"],
        },
        { id: "b", origin: "https://b.example", state: "pending", revision: 1 },
        { id: "c", origin: "https://c.example", state: "approved", revision: 0 },
        { id: "d", origin: "https://d.example", state: "approved", revision: "2" },
      ],
    });
    const out = await getDeclarationTargets();
    expect(out.map((t) => t.id)).toEqual(["a"]);
    expect(out[0]).toMatchObject({ revision: 2, pathPrefixes: ["/api"], methods: ["GET"] });
  });

  it("저장은 PUT 하나, 검사를 못 넘으면 보내지 않는다", async () => {
    api.mockResolvedValueOnce(undefined);
    await saveDeclaration(target, base());
    expect(api).toHaveBeenCalledTimes(1);
    const [path, init] = api.mock.calls[0];
    expect(path).toBe("/api/product/targets/t-1/declaration");
    expect(init?.method).toBe("PUT");
    expect(JSON.parse(String(init?.body))).toMatchObject({ target_revision: 3, declaration: { identity: {} } });
    api.mockClear();
    await expect(
      saveDeclaration(
        target,
        edit((d) => (d.types = [])),
      ),
    ).rejects.toThrow();
    expect(api).not.toHaveBeenCalled();
    // 쿠키 헤더를 붙여넣은 선언은 요청을 만들기 전에 멈춘다(값이 서버로 가지 않는다)
    await expect(
      saveDeclaration(
        target,
        edit((d) => (d.types[0].create.bodyTemplate = '{"title":"t","note":"Cookie: sid=synthetic"}')),
      ),
    ).rejects.toThrow();
    expect(api).not.toHaveBeenCalled();
  });

  it("저장 오류 종류", () => {
    expect(saveFailureOf(new ApiError(404, "target_not_found"))).toBe("not_found");
    expect(saveFailureOf(new ApiError(404, "HTTP 404"))).toBe("unavailable");
    expect(saveFailureOf(new ApiError(403, "operator_required"))).toBe("forbidden");
    expect(saveFailureOf(new ApiError(409, "target_not_approved"))).toBe("not_approved");
    expect(saveFailureOf(new ApiError(409, "declaration_target_revision_mismatch"))).toBe("conflict");
    // 모르는 409 를 '판이 바뀜'으로 추정하지 않는다
    expect(saveFailureOf(new ApiError(409, "something_else"))).toBe("failed");
    expect(saveFailureOf(new ApiError(400, "invalid_declaration", "types[0].create.path"))).toBe("rejected");
    expect(saveFailureOf(new ApiError(422, "x"))).toBe("failed");
    expect(saveFailureOf(new ApiError(500, "x"))).toBe("failed");
    expect(saveFailureOf(new Error("x"))).toBe("failed");
  });

  it("서버가 짚은 칸 → 화면 칸 이름(값 없이 위치만)", () => {
    expect(rejectedFieldOf(new ApiError(400, "invalid_declaration", "types[0].create.body_template"))).toBe(
      "types[0].create.body_template",
    );
    expect(rejectedFieldOf(new ApiError(409, "target_not_approved"))).toBeNull();
    expect(draftFieldOf("types[0].create.body_template")).toBe("types.0.create.bodyTemplate");
    expect(draftFieldOf("identity.subject_id_path")).toBe("identity.subjectIdPath");
    expect(draftFieldOf("types[2].owner_only_fields[1]")).toBe("types.2.ownerOnlyFields");
    expect(draftFieldOf("target_revision")).toBe("targetRevision");
    expect(draftFieldOf("x=secret")).toBeNull();
  });

  it("승인 범위 경고는 접두 밖 경로 · 승인 밖 메서드만(참고)", () => {
    const d = edit((x) => {
      x.identity.path = "/me";
      x.types[0].create.method = "PUT";
      x.types[2].read.pathTemplate = "/apix/{id}";
    });
    expect(scopeWarnings(d, target).map((w) => w.field)).toEqual([
      "identity.path",
      "types.0.create.method",
      "types.2.read.pathTemplate",
    ]);
    expect(scopeWarnings(base(), target)).toEqual([]);
  });

  it("경로·메서드를 단건 조회로 확인하기 전(목록 값뿐)에는 경고를 만들지 않는다(1차 리허설 F3)", () => {
    const d = edit((x) => {
      x.identity.path = "/me";
      x.types[0].create.method = "PUT";
    });
    // 대상 목록 응답은 경로·메서드를 비워 보낸다 — 빈 목록을 "승인 없음"으로 읽으면 POST 경고가 잘못 뜬다
    expect(scopeWarnings(d, { ...target, pathPrefixes: [], methods: [], scopeKnown: false })).toEqual([]);
  });

  it("단건 GET /api/product/targets/{id}로 승인 경로·메서드를 읽고, 형식 밖이면 null", async () => {
    api.mockResolvedValueOnce({
      target: { id: "t1", revision: 2, path_prefixes: ["/api", "=/"], methods: ["GET", "POST"] },
    } as never);
    expect(await getDeclarationTargetScope("t1")).toEqual({
      revision: 2,
      pathPrefixes: ["/api", "=/"],
      methods: ["GET", "POST"],
    });
    expect(api).toHaveBeenLastCalledWith("/api/product/targets/t1", expect.objectContaining({ cache: "no-store" }));
    api.mockResolvedValueOnce({ target: { id: "other", revision: 2, path_prefixes: [], methods: [] } } as never);
    expect(await getDeclarationTargetScope("t1")).toBeNull();
  });
});

describe("계정 역할(계약 §4, 선택 칸)", () => {
  const roles = { owner_account_label: "tester-a", cross_account_label: "tester-b", accounts_same_privilege: true };

  it("역할이 든 저장본을 읽고, 화면 값으로 옮겨 다시 저장해도 지우지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(storedJson(roles)), "target-1");
    expect(cur.state).toBe("current");
    if (cur.state !== "current") return;
    expect(cur.declaration.roles).toEqual({
      ownerAccountLabel: "tester-a",
      crossAccountLabel: "tester-b",
      accountsSamePrivilege: true,
    });
    const body = toRequestBody(draftFromStored(cur.declaration), 3) as { declaration: Record<string, unknown> };
    expect(body.declaration).toMatchObject(roles);
  });

  it("역할 없는 저장본은 그대로 읽고, 저장 본문에 역할 칸을 넣지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(storedJson()), "target-1");
    expect(cur.state).toBe("current");
    if (cur.state !== "current") return;
    expect(cur.declaration.roles).toBeUndefined();
    const body = toRequestBody(draftFromStored(cur.declaration), 3) as { declaration: Record<string, unknown> };
    expect(Object.keys(body.declaration).sort()).toEqual(["identity", "types"]);
  });

  it("등급 확인이 거짓이면 본문에서 빼고(서버 정본과 같음) 역할은 보낸다", () => {
    const cur = parseDeclarationResponse(
      activeRes(storedJson({ owner_account_label: "tester-a", cross_account_label: "tester-b" })),
      "target-1",
    );
    if (cur.state !== "current") throw new Error("current 아님");
    expect(cur.declaration.roles?.accountsSamePrivilege).toBe(false);
    const body = toRequestBody(draftFromStored(cur.declaration), 3) as { declaration: Record<string, unknown> };
    expect(body.declaration).not.toHaveProperty("accounts_same_privilege");
    expect(body.declaration).toMatchObject({ owner_account_label: "tester-a", cross_account_label: "tester-b" });
  });

  it.each<[string, Record<string, unknown>]>([
    ["한쪽만", { owner_account_label: "tester-a" }],
    ["같은 계정", { owner_account_label: "tester-a", cross_account_label: "tester-a" }],
    ["라벨 모양", { owner_account_label: "tester a", cross_account_label: "tester-b" }],
    ["등급 확인만", { accounts_same_privilege: true }],
    ["등급 확인이 문자열", { ...roles, accounts_same_privilege: "yes" }],
    ["등급 확인이 false로 직접", { ...roles, accounts_same_privilege: false }],
  ])("계약 밖 역할 칸(%s)은 깨진 응답이다", (_name, over) => {
    expect(parseDeclarationResponse(activeRes(storedJson(over)), "target-1").state).toBe("invalid");
  });

  const withRoles = (r: Partial<AccountRoles>) =>
    edit((d) => {
      d.roles = { ownerAccountLabel: "", crossAccountLabel: "", accountsSamePrivilege: false, ...r };
    });
  const roleIssues = (d: DeclarationDraft) =>
    validateDraft(d).filter((i) =>
      ["ownerAccountLabel", "crossAccountLabel", "accountsSamePrivilege"].includes(i.field),
    );

  it.each<[string, Partial<AccountRoles>, string]>([
    ["한쪽만(A)", { ownerAccountLabel: "tester-a" }, "crossAccountLabel"],
    ["한쪽만(B)", { crossAccountLabel: "tester-b" }, "ownerAccountLabel"],
    ["같은 계정", { ownerAccountLabel: "tester-a", crossAccountLabel: "tester-a" }, "crossAccountLabel"],
    ["라벨 모양", { ownerAccountLabel: "tester a", crossAccountLabel: "tester-b" }, "ownerAccountLabel"],
    ["역할 없이 등급 확인", { accountsSamePrivilege: true }, "accountsSamePrivilege"],
  ])("화면 검사도 서버와 같은 역할 규칙으로 막는다: %s", (_name, r, field) => {
    const found = roleIssues(withRoles(r));
    expect(found.map((i) => i.field)).toContain(field);
    for (const i of found) expect(i.message).not.toMatch(/tester/); // 문구에 입력 원문 없음
  });

  it("규칙에 맞는 역할(둘 다 · 등급 확인 유무)과 빈 역할은 통과한다", () => {
    expect(roleIssues(withRoles({ ownerAccountLabel: "tester-a", crossAccountLabel: "tester-b" }))).toEqual([]);
    expect(
      roleIssues(withRoles({ ownerAccountLabel: "a:1", crossAccountLabel: "b/2", accountsSamePrivilege: true })),
    ).toEqual([]);
    expect(roleIssues(withRoles({}))).toEqual([]);
  });

  it("라벨에 자격 모양이 있으면 서버 CredentialField 처럼 그 칸으로 막는다(라벨 형식은 맞아도)", () => {
    const d = withRoles({ ownerAccountLabel: "password:synthetic", crossAccountLabel: "tester-b" });
    expect(credentialFields(d)).toEqual(["ownerAccountLabel"]);
    expect(validateDraft(d).find((i) => /자격 값 모양/.test(i.message))?.field).toBe("ownerAccountLabel");
  });

  it("화면 저장 경로(normalizeDraft → 저장 본문)에서도 역할을 지우지 않는다 — 셋 다 비면 칸을 뺀다", () => {
    const cur = parseDeclarationResponse(activeRes(storedJson(roles)), "target-1");
    if (cur.state !== "current") throw new Error("current 아님");
    // 화면은 saveDeclaration(target, normalizeDraft(draft)) 로 보낸다 — 이 경로에서 역할이 빠지면 저장본의 역할이 지워진다
    const body = toRequestBody(normalizeDraft(draftFromStored(cur.declaration)), 3) as {
      declaration: Record<string, unknown>;
    };
    expect(body.declaration).toMatchObject(roles);
    const cleared = toRequestBody(normalizeDraft(withRoles({})), 3) as { declaration: Record<string, unknown> };
    expect(Object.keys(cleared.declaration).sort()).toEqual(["identity", "types"]);
  });

  it("확정 단계 준비 상태: 역할 없음 · 등급 확인 없음 · 정함", () => {
    expect(roleReadiness(undefined)).toBe("undeclared");
    expect(roleReadiness({ ownerAccountLabel: "a", crossAccountLabel: "", accountsSamePrivilege: true })).toBe(
      "undeclared",
    );
    expect(roleReadiness({ ownerAccountLabel: "a", crossAccountLabel: "b", accountsSamePrivilege: false })).toBe(
      "privilege_unconfirmed",
    );
    expect(roleReadiness({ ownerAccountLabel: "a", crossAccountLabel: "b", accountsSamePrivilege: true })).toBe(
      "declared",
    );
  });
});

// 요청 본문 칸 ID(create.id_field, #757): 서버는 id_path를 늘 내보내고(빈 값 포함) id_field는 그 선언에만 싣는다.
describe("객체 ID 출처 id_field", () => {
  const withIDField = () => {
    const j = storedJson() as Record<string, unknown> & { types: Record<string, unknown>[] };
    j.types[0] = { ...j.types[0], create: { ...(j.types[0].create as Json), id_path: "", id_field: "title_id" } };
    return j;
  };

  it("id_field 선언을 읽고 다시 저장해도 id_field를 지우지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(withIDField()), "target-1");
    expect(cur.state).toBe("current");
    if (cur.state !== "current") return;
    expect(cur.declaration.types[0].create).toMatchObject({ idPath: "", idField: "title_id" });
    const draft = draftFromStored(cur.declaration);
    expect(validateDraft(draft)).toEqual([]);
    const body = toRequestBody(draft, 3) as { declaration: { types: { create?: Json }[] } };
    expect(body.declaration.types[0].create).toMatchObject({ id_path: "", id_field: "title_id" });
  });

  it("공유 종류 create에 id_field 칸이 있으면 계약 밖이다(서버는 빈 값을 내보내지 않음)", () => {
    const j = storedJson() as Record<string, unknown> & { types: Record<string, unknown>[] };
    j.types[1] = { ...j.types[1], create: { ...(j.types[1].create as Json), id_field: "" } };
    expect(parseDeclarationResponse(activeRes(j), "target-1").state).toBe("invalid");
  });

  it("id_path 선언·공유 종류는 칸 모양이 그대로이고 저장 본문에 id_field를 넣지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(storedJson()), "target-1");
    if (cur.state !== "current") throw new Error("current 아님");
    expect(cur.declaration.types[0].create.idField).toBe("");
    const body = toRequestBody(draftFromStored(cur.declaration), 3) as { declaration: { types: { create?: Json }[] } };
    expect(body.declaration.types[0].create).not.toHaveProperty("id_field");
  });

  it.each<[string, Json]>([
    ["둘 다", { id_path: "id", id_field: "title_id" }],
    ["둘 다 없음", { id_path: "" }],
    ["id_field 문자열 아님", { id_path: "", id_field: 1 }],
    // 서버는 빈 id_field를 내보내지 않는다(omitempty)
    ["id_field 빈 값", { id_path: "id", id_field: "" }],
  ])("ID 출처가 어긋난 응답은 계약 밖이다: %s", (_name, create) => {
    const j = storedJson() as Record<string, unknown> & { types: Record<string, unknown>[] };
    j.types[0] = { ...j.types[0], create: { ...(j.types[0].create as Json), ...create } };
    expect(parseDeclarationResponse(activeRes(j), "target-1").state).toBe("invalid");
  });

  it("자격 모양 검사에 ID 칸도 들어간다(서버 CredentialField와 같음)", () => {
    const d = base();
    Object.assign(d.types[0].create, { idPath: "", idField: "session_id=1" });
    expect(credentialFields(d)).toContain("types.0.create.idField");
  });

  it("서버 칸 이름 create.id_field를 화면 칸으로 옮긴다", () => {
    expect(draftFieldOf("types[0].create.id_field")).toBe("types.0.create.idField");
  });
});

// 조회 쿼리 ID(read.id_query, docs/contracts/e3-read-query-id-decision.md §3.5): 서버는 쿼리 ID 조회 선언에만 칸을 싣는다(omitempty).
describe("조회 쿼리 ID id_query", () => {
  const withIDQuery = () => {
    const j = storedJson() as Record<string, unknown> & { types: Record<string, unknown>[] };
    j.types[0] = {
      ...j.types[0],
      read: { path_template: "/api/note_report", id_query: "report_id", data_path: "." },
    };
    return j;
  };

  it("id_query 선언을 읽고 화면 값으로 옮겨 다시 저장해도 id_query를 지우지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(withIDQuery()), "target-1");
    expect(cur.state).toBe("current");
    if (cur.state !== "current") return;
    expect(cur.declaration.types[0].read).toMatchObject({ pathTemplate: "/api/note_report", idQuery: "report_id" });
    const draft = draftFromStored(cur.declaration);
    expect(draft.types[0].read.idQuery).toBe("report_id");
    expect(validateDraft(draft)).toEqual([]);
    for (const d of [draft, normalizeDraft(draft)]) {
      const body = toRequestBody(d, 3) as { declaration: { types: { read?: Json }[] } };
      expect(body.declaration.types[0].read).toEqual({
        path_template: "/api/note_report",
        id_query: "report_id",
        data_path: ".",
      });
    }
  });

  it("경로 {id} 선언·공유 종류는 칸 모양이 그대로이고 저장 본문에 id_query를 넣지 않는다", () => {
    const cur = parseDeclarationResponse(activeRes(storedJson()), "target-1");
    if (cur.state !== "current") throw new Error("current 아님");
    expect(cur.declaration.types[0].read).not.toHaveProperty("idQuery");
    const body = toRequestBody(draftFromStored(cur.declaration), 3) as { declaration: { types: { read?: Json }[] } };
    expect(body.declaration.types[0].read).not.toHaveProperty("id_query");
  });

  it.each<[string, Json]>([
    // 서버는 빈 id_query를 내보내지 않는다(omitempty). 경로 {id} 선언이라 칸 검사(validateDraft)로는 걸리지 않는 모양이다
    ["id_query 빈 값", { path_template: "/api/notes/{id}", id_query: "" }],
    ["id_query 문자열 아님", { id_query: 1 }],
    ["모르는 칸", { id_query_value: "x" }],
    // 서버가 저장하지 않는 키 모양(#689)
    ["id_query 모양 밖", { path_template: "/api/note_report", id_query: "report id" }],
  ])("어긋난 read 응답은 계약 밖이다: %s", (_name, read) => {
    const j = withIDQuery();
    j.types[0] = { ...j.types[0], read: { ...(j.types[0].read as Json), ...read } };
    expect(parseDeclarationResponse(activeRes(j), "target-1").state).toBe("invalid");
  });

  it("공유 종류 read에 id_query 칸이 있으면 계약 밖이다", () => {
    const j = storedJson() as Record<string, unknown> & { types: Record<string, unknown>[] };
    j.types[1] = { ...j.types[1], read: { ...(j.types[1].read as Json), id_query: "" } };
    expect(parseDeclarationResponse(activeRes(j), "target-1").state).toBe("invalid");
  });

  it.each<[string, { pathTemplate: string; idQuery?: string }, string[]]>([
    ["경로 {id} 하나", { pathTemplate: "/api/notes/{id}" }, []],
    ["id_query + {id} 없는 경로", { pathTemplate: "/api/note_report", idQuery: "report_id" }, []],
    // 화면에서 ID 위치를 '쿼리 칸'으로 고르면 빈 키 칸이 생긴다 — 쿼리 칸 조회로 보고 키를 요구한다(경로 {id} 선언으로 새지 않게)
    ["쿼리 칸인데 키 빈 값", { pathTemplate: "/api/note_report", idQuery: "" }, ["types.0.read.idQuery"]],
    [
      "쿼리 칸인데 키 빈 값 · {id} 경로",
      { pathTemplate: "/api/notes/{id}", idQuery: "" },
      ["types.0.read.idQuery", "types.0.read.pathTemplate"],
    ],
    ["id_query + {id} 경로", { pathTemplate: "/api/notes/{id}", idQuery: "report_id" }, ["types.0.read.pathTemplate"]],
    [
      "id_query + query 붙은 경로",
      { pathTemplate: "/api/note_report?x=1", idQuery: "report_id" },
      ["types.0.read.pathTemplate"],
    ],
    ["키 모양 밖(공백)", { pathTemplate: "/api/note_report", idQuery: "report id" }, ["types.0.read.idQuery"]],
    ["키 모양 밖(%)", { pathTemplate: "/api/note_report", idQuery: "report%5Fid" }, ["types.0.read.idQuery"]],
    ["키 65자", { pathTemplate: "/api/note_report", idQuery: "k".repeat(65) }, ["types.0.read.idQuery"]],
  ])("validateDraft: %s", (_name, read, fields) => {
    const d = edit((x) => Object.assign(x.types[0].read, read));
    expect(validateDraft(d).map((i) => i.field)).toEqual(fields);
  });

  it("자격 모양 검사에 쿼리 키 칸도 들어간다(서버 CredentialField와 같음)", () => {
    const d = base();
    Object.assign(d.types[0].read, { pathTemplate: "/api/note_report", idQuery: "session_id=1" });
    expect(credentialFields(d)).toContain("types.0.read.idQuery");
    expect(credentialFields(edit((x) => Object.assign(x.types[0].read, { idQuery: "report_id" })))).toEqual([]);
  });

  it("서버 칸 이름 read.id_query를 화면 칸으로 옮긴다", () => {
    expect(draftFieldOf("types[0].read.id_query")).toBe("types.0.read.idQuery");
  });
});

// 읽기 기반 수평 확정(R1): 소유자 칸(read.owner_path)을 선언하면 생성 요청 없이 조회만 하는 종류로도 둘 수 있다.
const readOnly = (): TypeDraft => ({
  type: "order",
  sharing: "owner_only",
  ownerOnlyFields: ["address", "phone"],
  create: emptyCreate(),
  read: { ...emptyRead(), pathTemplate: "/api/orders/{id}", ownerPath: "UserId" },
});
const storedOrder = {
  type: "order",
  sharing: "owner_only",
  owner_only_fields: ["address", "phone"],
  create: { path: "", method: "", body_kind: "", body_template: "", marker_field: "", id_path: "" },
  read: { path_template: "/api/orders/{id}", data_path: ".", owner_path: "UserId" },
};

describe("읽기 전용 종류 · 소유자 ID 칸 (R1, selected-access-review §4-1)", () => {
  it("소유자 ID 칸이 있으면 생성 칸 없이 통과하고, 표식 시험이 아니라 읽기 비교 대상이다", () => {
    const d = edit((x) => x.types.push(readOnly()));
    expect(validateDraft(d)).toEqual([]);
    const t = readOnly();
    expect([readOnlyType(t), readComparable(t), confirmable(t)]).toEqual([true, true, false]);
  });

  it("소유자 ID 칸이 없거나 소유자 전용 필드와 겹치면 받지 않는다", () => {
    const noOwner = edit((x) => x.types.push({ ...readOnly(), read: { ...readOnly().read, ownerPath: "" } }));
    expect(fields(noOwner)).toContain("types.3.create.markerField");
    const overlap = edit((x) =>
      x.types.push({ ...readOnly(), read: { ...readOnly().read, ownerPath: "address.city" } }),
    );
    expect(fields(overlap)).toContain("types.3.read.ownerPath");
    const badName = edit((x) => x.types.push({ ...readOnly(), read: { ...readOnly().read, ownerPath: "user id" } }));
    expect(fields(badName)).toContain("types.3.read.ownerPath");
  });

  it("저장 요청은 생성 칸을 빈 값으로, 소유자 ID 칸은 있을 때만 보낸다", () => {
    const body = toRequestBody(
      edit((x) => x.types.push(readOnly())),
      3,
    ) as {
      declaration: { types: Array<{ type: string; create?: Record<string, string>; read?: Record<string, string> }> };
    };
    const order = body.declaration.types.find((t) => t.type === "order");
    expect(order?.create).toEqual({
      path: "",
      method: "",
      body_kind: "",
      body_template: "",
      marker_field: "",
      id_path: "",
    });
    expect(order?.read).toEqual({ path_template: "/api/orders/{id}", data_path: ".", owner_path: "UserId" });
    const note = body.declaration.types.find((t) => t.type === "note");
    expect(note?.read && "owner_path" in note.read).toBe(false);
  });

  it("쿼리 ID 고정 경로도 읽기 비교 대상이고, 배열 원소 칸은 둘 다 · 겹치지 않을 때만 받아 그대로 보낸다", () => {
    const query: TypeDraft = {
      ...readOnly(),
      read: {
        ...readOnly().read,
        pathTemplate: "/api/orders",
        idQuery: "order_id",
        itemPath: "items",
        itemIdField: "id",
      },
    };
    expect(readComparable(query)).toBe(true);
    // 쿼리 칸을 골랐는데 키가 비었으면 경로 조각 조회로 보지 않는다(#1080 경준 리뷰, #1076 뜻: 키 칸 유무로 위치를 정함)
    expect(readComparable({ ...query, read: { ...query.read, pathTemplate: "/api/orders/{id}", idQuery: "" } })).toBe(false);
    expect(validateDraft(edit((x) => x.types.push(query)))).toEqual([]);
    const body = toRequestBody(
      edit((x) => x.types.push(query)),
      3,
    ) as {
      declaration: { types: Array<{ type: string; read?: Record<string, string> }> };
    };
    expect(body.declaration.types.find((t) => t.type === "order")?.read).toEqual({
      path_template: "/api/orders",
      id_query: "order_id",
      data_path: ".",
      owner_path: "UserId",
      item_path: "items",
      item_id_field: "id",
    });
    for (const [read, field] of [
      [{ itemPath: "items", itemIdField: "" }, "types.3.read.itemPath"],
      [{ itemPath: "items", itemIdField: "address" }, "types.3.read.itemIdField"],
      [{ itemPath: "items", itemIdField: "UserId" }, "types.3.read.itemIdField"],
    ] as const) {
      const bad = edit((x) => x.types.push({ ...readOnly(), read: { ...readOnly().read, ...read } }));
      expect(fields(bad)).toContain(field);
    }
    const stored = storedJson();
    (stored.types as unknown[]).splice(1, 0, {
      ...storedOrder,
      read: { ...storedOrder.read, item_path: "items", item_id_field: "id" },
    });
    const load = parseDeclarationResponse(activeRes(stored), "target-1");
    const order = load.state === "current" ? load.declaration.types.find((t) => t.type === "order") : undefined;
    expect([order?.read.itemPath, order?.read.itemIdField]).toEqual(["items", "id"]);
  });

  it("저장본의 읽기 전용 종류를 읽고, 빈 소유자 ID 칸 · 소유자 ID 칸 없는 빈 생성 칸은 계약 밖이다", () => {
    const withOrder = storedJson();
    // 종류는 이름순이다(note · order · post)
    (withOrder.types as unknown[]).splice(1, 0, storedOrder);
    const load = parseDeclarationResponse(activeRes(withOrder), "target-1");
    expect(load.state).toBe("current");
    const order = load.state === "current" ? load.declaration.types.find((t) => t.type === "order") : undefined;
    expect(order && readOnlyType(order)).toBe(true);
    expect(order?.read.ownerPath).toBe("UserId");
    for (const read of [
      { ...storedOrder.read, owner_path: "" },
      { path_template: "/api/orders/{id}", data_path: "." },
    ]) {
      const bad = storedJson();
      (bad.types as unknown[]).splice(1, 0, { ...storedOrder, read });
      expect(parseDeclarationResponse(activeRes(bad), "target-1").state).toBe("invalid");
    }
  });
});

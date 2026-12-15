"use client";

// 정책 선언 화면 (운영자 전용). 승인된 대상 하나에 자원 종류별 접근 정책(공유·소유자 전용, 시험 객체 생성·조회 요청 모양)을
//   선언한다. E③ 확정 단계는 실행 시작 때 이 선언의 동결본을 읽는다(#698 §3, #596 §4).
// 데이터·규칙은 workbench/live/declaration seam 에서만 온다. 화면은 그리기만(표현/데이터 분리).
// ※ 저장 허용·동결은 서버가 정한다. 화면 검사는 미리 보여 주는 것뿐이고, 승인 범위 경고는 참고다(실제 허용은 E²).
// ※ 절대규칙 2: 자격 값은 받지도 보내지도 않는다. 본문 틀에 자격으로 보이는 칸이 있으면 저장을 막는다. 내보내기·공유 없음.
// ※ 디자인은 윤재상 기준으로 맞출 뼈대다 — 기존 workbench 클래스·토큰만 쓴다.

import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";

import { cx } from "../../lib/cx";
import {
  type AccountRoles,
  BODY_KIND_LABEL,
  type BodyKind,
  CREATE_METHODS,
  type CreateMethod,
  confirmable,
  type DeclarationDraft,
  type DeclarationLoad,
  type DeclarationTarget,
  type DraftIssue,
  draftFieldOf,
  draftFromStored,
  emptyDraft,
  emptyType,
  getDeclaration,
  getDeclarationTargetScope,
  getDeclarationTargets,
  invalidatedReasonText,
  normalizeDraft,
  type RoleReadiness,
  readComparable,
  readOnlyType,
  rejectedFieldOf,
  roleReadiness,
  SAVE_FAILURE_TEXT,
  type SaveFailure,
  SHARING_LABEL,
  type Sharing,
  type StoredDeclaration,
  saveDeclaration,
  saveFailureOf,
  scopeWarnings,
  type TypeDraft,
  validateDraft,
} from "../../live/declaration";
import { dateTimeOf } from "../../live/map";
import { useShell } from "../../shell";
import { useWb } from "../../store";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";
import { BackButton, UrlHead } from "./urlParts";

/** 한 번 읽은 선언. key = 그 요청을 시작한 대상 + 진입 세대 + 다시 읽기 횟수 — 지금 요청의 결과만 그린다. */
type Read = { key: string; load: DeclarationLoad | "failed" };

/** 칸 하나: 이름 + 입력 + 그 칸의 문제(오류는 빨강, 승인 범위 경고는 참고). */
function Field({
  label,
  issues,
  warnings,
  wide,
  children,
}: {
  label: string;
  issues: string[];
  warnings?: string[];
  /** 격자에서 한 줄을 다 쓰는 칸(본문 틀처럼 긴 입력) */
  wide?: boolean;
  children: ReactNode;
}) {
  return (
    <div className={cx(s.field, wide && s["decl-wide"])}>
      <span className={s.lbl}>{label}</span>
      {children}
      {issues.map((m) => (
        <span key={m} className={s.err} role="alert">
          {m}
        </span>
      ))}
      {(warnings ?? []).map((m) => (
        <span key={m} className={s.help} data-warn="">
          ⚠ {m}
        </span>
      ))}
    </div>
  );
}

/** 이름 위, 값 아래 한 칸(현재 선언 요약, 대상 승인 범위). */
function Fact({ k, children }: { k: string; children: ReactNode }) {
  return (
    <div>
      <dt>{k}</dt>
      <dd>{children}</dd>
    </div>
  );
}

/** 문제 목록에서 한 칸의 문구만. */
const at = (list: DraftIssue[], field: string): string[] => list.filter((i) => i.field === field).map((i) => i.message);
const splitFields = (v: string): string[] =>
  v
    .split(/[,\s]+/)
    .map((x) => x.trim())
    .filter(Boolean);

/**
 * 종류의 시험 여부 배지 — 소유자 전용 + 표식 칸이 소유자 전용 필드면 확정 단계 시험 대상, 표식 칸 없이 소유자 칸만 있으면 기존
 * 객체를 읽기만 해서 비교하는 대상(R1).
 */
function TypeBadge({ t }: { t: TypeDraft }) {
  if (t.sharing !== "owner_only") return <span className={cx(s.tag, s.ex)}>공유 — 시험하지 않음(건너뜀)</span>;
  if (confirmable(t)) return <span className={cx(s.tag, s.in)}>확정 단계 시험 대상</span>;
  if (readComparable(t)) return <span className={cx(s.tag, s.in)}>읽기 비교 대상(생성 요청 없음)</span>;
  return <span className={cx(s.tag, s.ap)}>표식 칸 미지정 — 시험 불가</span>;
}

/** 객체 ID 출처(e3contract.CreateSpec): 생성 응답 JSON 경로(id_path) 또는 생성 요청 본문 칸(id_field) 중 하나. */
type IdSource = "path" | "field";
const ID_SOURCE_LABEL: Record<IdSource, string> = { path: "응답 경로", field: "요청 본문 칸" };
function idSourceOf(c: TypeDraft["create"], picked: IdSource): IdSource {
  if (c.idField !== "") return "field";
  if (c.idPath !== "") return "path";
  return picked;
}

/**
 * 조회할 객체 ID 위치(e3contract.ReadSpec, docs/contracts/e3-read-query-id-decision.md): 조회 경로 틀의 {id} 조각 또는 쿼리 칸
 * 하나(read.id_query). 쿼리 칸이면 경로는 {id} 없는 고정 경로이고 조회는 `<경로>?<키>=<ID>` 한 모양으로만 보낸다(#1068).
 */
type IdPlace = "path" | "query";
const ID_PLACE_LABEL: Record<IdPlace, string> = { path: "경로 조각 {id}", query: "쿼리 칸" };
/** 자원 종류 하나의 입력. */
function TypeEditor({
  t,
  index,
  issues,
  warnings,
  onChange,
  onRemove,
}: {
  t: TypeDraft;
  index: number;
  issues: DraftIssue[];
  warnings: DraftIssue[];
  onChange: (next: TypeDraft) => void;
  onRemove: () => void;
}) {
  const f = (name: string) => at(issues, `types.${index}.${name}`);
  const w = (name: string) => at(warnings, `types.${index}.${name}`);
  const setCreate = (patch: Partial<TypeDraft["create"]>) => onChange({ ...t, create: { ...t.create, ...patch } });
  const setRead = (patch: Partial<TypeDraft["read"]>) => onChange({ ...t, read: { ...t.read, ...patch } });
  // ID 위치는 선언 값에서 바로 읽는다: 쿼리 키 칸이 있으면(비어 있어도) 쿼리 칸이다. 따로 화면 상태를 두지 않아, 화면이 '쿼리 칸'인데
  // 경로 {id} 선언으로 저장되는 일이 없다(빈 키는 저장 전 검사가 막는다). 경로 조각으로 돌리면 키 칸을 뺀다(경로 틀은 운영자가 고친다)
  const idPlace: IdPlace = t.read.idQuery !== undefined ? "query" : "path";
  const pickIdPlace = (next: IdPlace) => {
    if (next === idPlace) return;
    if (next === "query") {
      setRead({ idQuery: "" });
      return;
    }
    const read = { ...t.read };
    delete read.idQuery;
    onChange({ ...t, read });
  };
  const owner = t.sharing === "owner_only";
  // 객체 ID 출처는 채워진 칸이 정한다. 둘 다 비었을 때만 운영자가 고른 쪽을 쓴다(선언에는 출처 칸이 따로 없다)
  const [picked, setPicked] = useState<IdSource>(() => idSourceOf(t.create, "path"));
  // 채워진 칸(저장본에서 온 것이든 운영자가 친 것이든)의 출처를 고른 쪽으로 기억한다 — 칸 이름을 다 지웠다가 다시 쳐도 출처가
  // '응답 경로'로 돌아가 id_field 이름이 id_path 로 들어가지 않게(#775 윤재상 리뷰). 렌더 중에 맞춰 같은 렌더에서 쓴다
  const filled: IdSource | null =
    t.create.idField !== "" || t.create.idPath !== "" ? idSourceOf(t.create, picked) : null;
  if (filled && filled !== picked) setPicked(filled);
  const idSource = idSourceOf(t.create, filled ?? picked);
  // 출처를 바꾸면 적던 이름을 옮긴다 — 두 칸이 같이 남지 않게(서버는 둘 다 있으면 거부)
  const pickIdSource = (next: IdSource) => {
    setPicked(next);
    if (next === idSource) return;
    const name = idSource === "path" ? t.create.idPath : t.create.idField;
    setCreate(next === "path" ? { idPath: name, idField: "" } : { idPath: "", idField: name });
  };
  return (
    <fieldset className={s["decl-type"]} aria-label={`자원 종류 ${index + 1}`} data-type-index={index}>
      <div className={s["decl-type-h"]}>
        <b>자원 종류 {index + 1}</b>
        <TypeBadge t={t} />
        <button className={cx(s.btn, s.sm)} type="button" onClick={onRemove}>
          종류 빼기
        </button>
      </div>
      <div className={s["decl-grid"]}>
        <Field label="자원 종류 이름" issues={f("type")}>
          <input
            className={cx(s.inp, s.mono, s["w-sel"])}
            aria-label={`자원 종류 ${index + 1} 이름`}
            placeholder="note"
            value={t.type}
            onChange={(e) => onChange({ ...t, type: e.target.value })}
          />
        </Field>
        <Field label="공유 방식" issues={f("sharing")}>
          <select
            className={cx(s.inp, s["w-sel"])}
            aria-label={`자원 종류 ${index + 1} 공유 방식`}
            value={t.sharing}
            onChange={(e) => onChange({ ...t, sharing: e.target.value as Sharing })}
          >
            {(Object.keys(SHARING_LABEL) as Sharing[]).map((k) => (
              <option key={k} value={k}>
                {SHARING_LABEL[k]}
              </option>
            ))}
          </select>
        </Field>
        {owner ? (
          <Field label="소유자 전용 필드" issues={f("ownerOnlyFields")}>
            <input
              className={cx(s.inp, s.mono, s["w-url"])}
              aria-label={`자원 종류 ${index + 1} 소유자 전용 필드`}
              placeholder="body, detail.memo"
              value={t.ownerOnlyFields.join(", ")}
              onChange={(e) => onChange({ ...t, ownerOnlyFields: splitFields(e.target.value) })}
            />
          </Field>
        ) : null}
      </div>
      {owner ? (
        <>
          {/* 소유자 칸을 적으면 생성 칸을 비워 읽기 비교만 할 수 있다(#1077 경준 리뷰: 생성 칸이 그대로 보여 헷갈림) */}
          <div className={s["decl-grp"]}>
            <h3>시험 객체 생성{t.read.ownerPath ? " (선택)" : ""}</h3>
            <div className={s["decl-grid"]}>
              <Field label="생성 경로" issues={f("create.path")} warnings={w("create.path")}>
                <input
                  className={cx(s.inp, s.mono, s["w-path"])}
                  aria-label={`자원 종류 ${index + 1} 생성 경로`}
                  value={t.create.path}
                  onChange={(e) => setCreate({ path: e.target.value })}
                  placeholder="/api/things"
                />
              </Field>
              <Field label="생성 메서드" issues={f("create.method")} warnings={w("create.method")}>
                <select
                  className={cx(s.inp, s["w-sel"])}
                  aria-label={`자원 종류 ${index + 1} 생성 메서드`}
                  value={t.create.method}
                  onChange={(e) => setCreate({ method: e.target.value as CreateMethod })}
                >
                  {CREATE_METHODS.map((m) => (
                    <option key={m} value={m}>
                      {m}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="본문 모양" issues={f("create.bodyKind")}>
                <select
                  className={cx(s.inp, s["w-sel"])}
                  aria-label={`자원 종류 ${index + 1} 본문 모양`}
                  value={t.create.bodyKind}
                  onChange={(e) => setCreate({ bodyKind: e.target.value as BodyKind })}
                >
                  {(Object.keys(BODY_KIND_LABEL) as BodyKind[]).map((k) => (
                    <option key={k} value={k}>
                      {BODY_KIND_LABEL[k]}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="표식 칸" issues={f("create.markerField")}>
                <select
                  className={cx(s.inp, s.mono, s["w-sel"])}
                  aria-label={`자원 종류 ${index + 1} 표식 칸`}
                  value={t.create.markerField}
                  onChange={(e) => setCreate({ markerField: e.target.value })}
                >
                  <option value="">표식 칸 선택…</option>
                  {t.ownerOnlyFields.map((x) => (
                    <option key={x} value={x}>
                      {x}
                    </option>
                  ))}
                </select>
              </Field>
              <Field wide label="본문 틀" issues={f("create.bodyTemplate")}>
                <textarea
                  className={cx(s.inp, s.mono)}
                  style={{ height: "auto", minHeight: 72, padding: "8px 12px" }}
                  aria-label={`자원 종류 ${index + 1} 본문 틀`}
                  value={t.create.bodyTemplate}
                  onChange={(e) => setCreate({ bodyTemplate: e.target.value })}
                />
              </Field>
              <Field
                label={idSource === "path" ? "객체 ID — 생성 응답 경로" : "객체 ID — 요청 본문 칸"}
                issues={[...f("create.idPath"), ...f("create.idField")]}
              >
                <div className={s.now}>
                  <select
                    className={cx(s.inp, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 객체 ID 출처`}
                    value={idSource}
                    onChange={(e) => pickIdSource(e.target.value as IdSource)}
                  >
                    {(Object.keys(ID_SOURCE_LABEL) as IdSource[]).map((k) => (
                      <option key={k} value={k}>
                        {ID_SOURCE_LABEL[k]}
                      </option>
                    ))}
                  </select>
                  <input
                    className={cx(s.inp, s.mono, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 객체 ID 위치`}
                    value={idSource === "path" ? t.create.idPath : t.create.idField}
                    onChange={(e) =>
                      setCreate(idSource === "path" ? { idPath: e.target.value } : { idField: e.target.value })
                    }
                    placeholder={idSource === "path" ? "id" : "title"}
                  />
                </div>
              </Field>
            </div>
          </div>
          <div className={s["decl-grp"]}>
            <h3>객체 조회</h3>
            <div className={s["decl-grid"]}>
              <Field label="객체 ID 위치" issues={f("read.idQuery")}>
                <div className={s.now}>
                  <select
                    className={cx(s.inp, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 조회 ID 위치`}
                    value={idPlace}
                    onChange={(e) => pickIdPlace(e.target.value as IdPlace)}
                  >
                    {(Object.keys(ID_PLACE_LABEL) as IdPlace[]).map((k) => (
                      <option key={k} value={k}>
                        {ID_PLACE_LABEL[k]}
                      </option>
                    ))}
                  </select>
                  {idPlace === "query" ? (
                    <input
                      className={cx(s.inp, s.mono, s["w-sel"])}
                      aria-label={`자원 종류 ${index + 1} 쿼리 ID 키`}
                      value={t.read.idQuery ?? ""}
                      onChange={(e) => setRead({ idQuery: e.target.value })}
                      placeholder="report_id"
                    />
                  ) : null}
                </div>
              </Field>
              <Field
                label={idPlace === "query" ? "조회 경로(고정)" : "조회 경로 틀"}
                issues={f("read.pathTemplate")}
                warnings={w("read.pathTemplate")}
              >
                <input
                  className={cx(s.inp, s.mono, s["w-path"])}
                  aria-label={`자원 종류 ${index + 1} 조회 경로 틀`}
                  value={t.read.pathTemplate}
                  onChange={(e) => setRead({ pathTemplate: e.target.value })}
                  placeholder={idPlace === "query" ? "/api/things" : "/api/things/{id}"}
                />
              </Field>
              <Field label="응답 속 데이터 위치" issues={f("read.dataPath")}>
                <input
                  className={cx(s.inp, s.mono, s["w-sel"])}
                  aria-label={`자원 종류 ${index + 1} 데이터 위치`}
                  placeholder="."
                  value={t.read.dataPath}
                  onChange={(e) => setRead({ dataPath: e.target.value })}
                />
              </Field>
              <Field label="응답 속 소유자 ID 칸 (선택)" issues={f("read.ownerPath")}>
                <input
                  className={cx(s.inp, s.mono, s["w-sel"])}
                  aria-label={`자원 종류 ${index + 1} 소유자 ID 칸`}
                  value={t.read.ownerPath ?? ""}
                  onChange={(e) => setRead({ ownerPath: e.target.value })}
                  placeholder="UserId"
                />
              </Field>
              <Field label="배열 위치 / 원소 ID 칸 (선택)" issues={[...f("read.itemPath"), ...f("read.itemIdField")]}>
                <div className={s.now}>
                  <input
                    className={cx(s.inp, s.mono, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 배열 위치`}
                    value={t.read.itemPath ?? ""}
                    onChange={(e) => setRead({ itemPath: e.target.value })}
                    placeholder="items"
                  />
                  <input
                    className={cx(s.inp, s.mono, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 원소 ID 칸`}
                    value={t.read.itemIdField ?? ""}
                    onChange={(e) => setRead({ itemIdField: e.target.value })}
                    placeholder="id"
                  />
                </div>
              </Field>
              <Field label="상태 칸 / 정상 값 (선택)" issues={f("read.statusPath")}>
                <div className={s.now}>
                  <input
                    className={cx(s.inp, s.mono, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 상태 칸`}
                    value={t.read.statusPath}
                    onChange={(e) => setRead({ statusPath: e.target.value })}
                    placeholder="status"
                  />
                  <input
                    className={cx(s.inp, s.mono, s["w-sel"])}
                    aria-label={`자원 종류 ${index + 1} 정상 값`}
                    value={t.read.normalValue}
                    onChange={(e) => setRead({ normalValue: e.target.value })}
                    placeholder="success"
                  />
                </div>
              </Field>
            </div>
          </div>
        </>
      ) : null}
    </fieldset>
  );
}

/** 계정 역할 상태 문구(계약 §4). 확정 단계는 역할 없음·등급 확인 없음이면 꺼진다. 인증 결과는 실행 때 서버가 따로 본다. */
const ROLE_READINESS_TEXT: Record<RoleReadiness, string> = {
  undeclared: "확정 단계 꺼짐 — 계정 역할을 정하지 않았습니다",
  privilege_unconfirmed: "확정 단계 꺼짐 — 두 계정이 같은 권한 등급이라는 확인이 없습니다",
  declared: "계정 역할 정함 — 두 계정이 실행 때 인증되어야 확정 단계가 돕니다",
};

/** 표 맨 끝 칸: 이 종류를 확정 단계가 어떻게 시험하는지 짧게(입력 화면의 TypeBadge 와 같은 기준). */
function TypeTestTag({ t }: { t: TypeDraft }) {
  if (t.sharing !== "owner_only") return <span className={cx(s.tag, s.ex)}>건너뜀</span>;
  if (confirmable(t)) return <span className={cx(s.tag, s.in)}>확정 시험</span>;
  if (readComparable(t)) return <span className={cx(s.tag, s.in)}>읽기 비교</span>;
  return <span className={cx(s.tag, s.ap)}>시험 불가</span>;
}

/** 표의 시험 객체 생성 칸: 공유는 —, 읽기 비교만이면 없음, 그 밖엔 메서드와 경로 + 표식 칸. */
function CreateCell({ t }: { t: TypeDraft }) {
  if (t.sharing !== "owner_only") return "—";
  if (readOnlyType(t)) return "없음";
  return (
    <>
      <span className={s.mono}>
        {t.create.method} {t.create.path}
      </span>
      <small>
        표식 <span className={s.mono}>{t.create.markerField}</span>
      </small>
    </>
  );
}

/** 조회 경로 틀을 한 줄로: 쿼리 칸 조회면 키를 붙여 보인다. */
const readPathOf = (t: TypeDraft): string =>
  t.read.idQuery !== undefined ? `${t.read.pathTemplate}?${t.read.idQuery}={id}` : t.read.pathTemplate;

/**
 * 저장된 선언을 읽기 화면으로(서버 값, 사용자 12/15 '가독성'): 신원 확인, 시험 계정, 확정 단계 줄과 자원 종류 표.
 * 입력 칸은 [수정]을 눌러야 열린다.
 */
function StoredView({ d }: { d: StoredDeclaration }) {
  const tested = d.types.filter((t) => confirmable(t) || readComparable(t)).length;
  return (
    <>
      <dl className={s["decl-meta"]}>
        <Fact k="선언자">
          <span className={s.mono}>{d.declaredBy}</span>
        </Fact>
        {/* 서버 값(UTC ISO)을 로컬 시간으로. 못 읽으면 서버 값 그대로 */}
        <Fact k="선언 시간">{dateTimeOf(d.declaredAt) || d.declaredAt}</Fact>
        <Fact k="대상 승인 판">{d.targetApprovalRevision}</Fact>
      </dl>
      <dl className={s["decl-rows"]}>
        <Fact k="신원 확인">
          <span className={s.mono}>GET {d.identity.path}</span>
          <span className={s["decl-arrow"]} aria-hidden="true">
            →
          </span>
          <span className={s.mono}>{d.identity.subjectIdPath}</span>
        </Fact>
        <Fact k="시험 계정">
          {d.roles ? (
            <>
              <span className={s["decl-acct"]}>
                <small>소유 / 생성 계정</small> <span className={s.mono}>{d.roles.ownerAccountLabel}</span>
              </span>
              <span className={s["decl-acct"]}>
                <small>교차 조회 계정</small> <span className={s.mono}>{d.roles.crossAccountLabel}</span>
              </span>
            </>
          ) : (
            "정하지 않음"
          )}
        </Fact>
        <Fact k="확정 단계">{ROLE_READINESS_TEXT[roleReadiness(d.roles)]}</Fact>
      </dl>
      <h3 className={s["decl-cap"]}>
        자원 종류 {d.types.length}개(시험 대상 {tested}개)
      </h3>
      <div className={s.tblwrap}>
        <table className={s["decl-tbl"]}>
          <thead>
            <tr>
              <th scope="col">자원 종류</th>
              <th scope="col">공유</th>
              <th scope="col">소유자 전용 필드</th>
              <th scope="col">시험 객체 생성</th>
              <th scope="col">객체 조회</th>
              <th scope="col">시험</th>
            </tr>
          </thead>
          <tbody>
            {d.types.map((t) => {
              const owner = t.sharing === "owner_only";
              return (
                <tr key={t.type}>
                  <th scope="row" className={s.mono}>
                    {t.type}
                  </th>
                  <td>{SHARING_LABEL[t.sharing]}</td>
                  <td className={s.mono}>{owner ? t.ownerOnlyFields.join(", ") : "—"}</td>
                  <td>
                    <CreateCell t={t} />
                  </td>
                  <td>
                    {owner ? (
                      <>
                        <span className={s.mono}>GET {readPathOf(t)}</span>
                        {t.read.ownerPath ? (
                          <small>
                            소유자 ID <span className={s.mono}>{t.read.ownerPath}</span>
                          </small>
                        ) : null}
                      </>
                    ) : (
                      "—"
                    )}
                  </td>
                  <td>
                    <TypeTestTag t={t} />
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </>
  );
}

const NO_ROLES: AccountRoles = { ownerAccountLabel: "", crossAccountLabel: "", accountsSamePrivilege: false };

/**
 * 확정 단계 계정 역할 입력(계약 §4, 선택 칸). 서버가 계정을 이름순 등으로 고르면 관리자가 교차 조회자가 되어 거짓 확정이
 * 날 수 있어서, 운영자가 두 계정과 같은 권한 등급임을 정한다. 라벨은 등록된 시험 계정의 이름이고 자격 값이 아니다.
 */
function RolesEditor({
  roles,
  issues,
  onChange,
}: {
  roles: AccountRoles | undefined;
  issues: DraftIssue[];
  onChange: (next: AccountRoles) => void;
}) {
  const r = roles ?? NO_ROLES;
  return (
    <div className={s["decl-grp"]}>
      <h3>확정 단계 시험 계정 (선택)</h3>
      <div className={s["decl-grid"]}>
        <Field label="소유 / 생성 계정 (A)" issues={at(issues, "ownerAccountLabel")}>
          <input
            className={cx(s.inp, s.mono, s["w-sel"])}
            aria-label="소유 / 생성 계정"
            placeholder="tester-a"
            value={r.ownerAccountLabel}
            onChange={(e) => onChange({ ...r, ownerAccountLabel: e.target.value })}
          />
        </Field>
        <Field label="교차 조회 계정 (B)" issues={at(issues, "crossAccountLabel")}>
          <input
            className={cx(s.inp, s.mono, s["w-sel"])}
            aria-label="교차 조회 계정"
            placeholder="tester-b"
            value={r.crossAccountLabel}
            onChange={(e) => onChange({ ...r, crossAccountLabel: e.target.value })}
          />
        </Field>
        <Field label="권한 등급 확인" issues={at(issues, "accountsSamePrivilege")}>
          <label className={s.ckline}>
            <input
              type="checkbox"
              aria-label="두 계정이 같은 권한 등급"
              checked={r.accountsSamePrivilege}
              onChange={(e) => onChange({ ...r, accountsSamePrivilege: e.target.checked })}
            />
            <span>두 계정은 같은 권한 등급입니다(예: 둘 다 일반 회원, 관리자 아님)</span>
          </label>
        </Field>
      </div>
      <p className={s.help} data-role-readiness={roleReadiness(roles)}>
        {ROLE_READINESS_TEXT[roleReadiness(roles)]}
      </p>
    </div>
  );
}

/** 정책 선언 (운영자 전용). */
export function PolicyDeclarationLive() {
  const { route, goTo } = useShell();
  const visible = route === "declaration";
  const [targets, setTargets] = useState<DeclarationTarget[] | "failed" | null>(null);
  const [targetId, setTargetId] = useState("");
  const listed = Array.isArray(targets) ? (targets.find((t) => t.id === targetId) ?? null) : null;
  // 승인 경로·메서드는 단건 조회로 채운다(목록 응답은 비움, 1차 리허설 F3). 같은 판일 때만 합친다
  const [scope, setScope] = useState<{
    key: string;
    value: Awaited<ReturnType<typeof getDeclarationTargetScope>> | "failed";
  } | null>(null);
  const [attempt, setAttempt] = useState(0);
  const scopeKey = visible && listed ? `${listed.id}|${listed.revision}` : "";
  const scopeNow = scope && scope.key === scopeKey ? scope.value : null;
  // 합친 대상은 같은 입력이면 같은 객체여야 한다 — 아래 선언 조회 effect가 대상 객체에 걸려 있어, 렌더마다 새 객체면 다시
  // 읽기를 끝없이 되풀이한다
  const target = useMemo(
    () =>
      listed && scopeNow && scopeNow !== "failed" && scopeNow.revision === listed.revision
        ? { ...listed, pathPrefixes: scopeNow.pathPrefixes, methods: scopeNow.methods, scopeKnown: true }
        : listed,
    [listed, scopeNow],
  );
  // 진입 세대: 화면에 다시 들어올 때마다 올린다. 렌더 중에 맞춰서 같은 렌더에서 지난 진입의 결과를 버린다
  const [entry, setEntry] = useState({ visible, gen: 0 });
  if (entry.visible !== visible) setEntry({ visible, gen: visible ? entry.gen + 1 : entry.gen });
  const request = visible && target ? `${target.id}|${target.revision}|${entry.gen}|${attempt}` : "";
  const [read, setRead] = useState<Read | null>(null);
  const [draft, setDraft] = useState<DeclarationDraft>(emptyDraft);
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [saveError, setSaveError] = useState<SaveFailure | null>(null);
  // 서버가 저장을 거부하며 짚은 칸(400 invalid_declaration 의 field). 값은 오지 않는다 — 칸 이름만
  const [serverField, setServerField] = useState<string | null>(null);
  // 저장 결과 문구: clean = 저장한 내용 그대로, newer = 저장을 기다리는 동안 더 고친 입력이 있어 그 입력을 남김
  const [saved, setSaved] = useState<"" | "clean" | "newer">("");
  // 저장된 선언이 있으면 읽기 화면으로 보이고, [수정]을 눌러야 입력 칸을 연다(사용자 12/15 '가독성')
  const [editing, setEditing] = useState(false);
  // 지금 화면 대상. 저장 응답은 저장을 시작한 대상이 아직 화면 대상일 때만 반영한다(대상을 바꾼 뒤 늦게 온 응답은 버림)
  const currentTarget = useRef("");
  currentTarget.current = targetId;
  // 저장 성공 뒤 다시 읽은 서버 값으로 입력을 맞춘다(손댄 입력이어도) — 저장을 누른 뒤 더 고치지 않았을 때만
  const reseedAfterSave = useRef(false);
  // 입력 세대: 고칠 때마다 올린다. 저장 응답이 올 때 저장 시작 세대와 다르면 그 사이 고친 입력을 서버 값으로 덮지 않는다
  const editGen = useRef(0);

  // 승인된 대상 목록(화면에 들어올 때마다 다시 읽는다 — 그사이 재승인·철회를 놓치지 않게)
  // biome-ignore lint/correctness/useExhaustiveDependencies: entry.gen 은 진입마다 다시 읽는 트리거
  useEffect(() => {
    if (!visible) return;
    const controller = new AbortController();
    let live = true;
    getDeclarationTargets(controller.signal)
      .then((t) => {
        if (live) setTargets(t);
      })
      .catch(() => {
        if (live) setTargets("failed");
      });
    return () => {
      live = false;
      controller.abort();
    };
  }, [visible, entry.gen]);

  useEffect(() => {
    if (!scopeKey || !listed) return;
    const controller = new AbortController();
    let live = true;
    getDeclarationTargetScope(listed.id, controller.signal)
      .then((value) => {
        if (live) setScope({ key: scopeKey, value: value ?? "failed" });
      })
      .catch(() => {
        if (live) setScope({ key: scopeKey, value: "failed" });
      });
    return () => {
      live = false;
      controller.abort();
    };
  }, [scopeKey, listed]);

  useEffect(() => {
    if (!request || !target) return;
    const controller = new AbortController();
    let live = true;
    getDeclaration(target.id, controller.signal)
      .then((load) => {
        if (live) setRead({ key: request, load });
      })
      .catch(() => {
        if (live) setRead({ key: request, load: "failed" });
      });
    return () => {
      live = false;
      controller.abort();
    };
  }, [request, target]);

  const now = read && request && read.key === request ? read.load : null;
  const stored =
    now && now !== "failed" && (now.state === "current" || now.state === "invalidated") ? now.declaration : null;

  // 새 조회 결과가 오면 입력을 서버 값으로 맞춘다 — 대상이 바뀌었거나, 아직 손대지 않았거나, 방금 저장했을 때만.
  // 다시 들어와 같은 대상을 다시 읽었을 때 저장 안 한 입력을 덮지 않는다. 무효·없음·준비 전·깨짐은 빈 선언에서 시작
  const [seeded, setSeeded] = useState({ key: "", target: "" });
  if (now && read && seeded.key !== read.key && target) {
    const reseed = seeded.target !== target.id || !touched || reseedAfterSave.current;
    setSeeded({ key: read.key, target: target.id });
    if (reseed) {
      reseedAfterSave.current = false;
      setDraft(now !== "failed" && now.state === "current" ? draftFromStored(now.declaration) : emptyDraft());
      setTouched(false);
    }
  }

  const serverIssue: DraftIssue[] = serverField
    ? [{ field: draftFieldOf(serverField) ?? "", message: `서버가 이 칸을 받지 않았습니다(${serverField}).` }]
    : [];
  const issues = [...(touched ? validateDraft(draft) : []), ...serverIssue];
  const allIssues = validateDraft(draft);
  const warnings = target ? scopeWarnings(draft, target) : [];
  // 기존 선언을 확인한 경우(없음·유효·무효)에만 입력을 연다. 조회 실패·모양 깨짐·라우트 없음·대상 없음에서 빈 입력을
  // 열면 기존 내용을 모른 채 전체 교체 PUT 이 나갈 수 있다
  const canEdit =
    !!target &&
    now !== null &&
    now !== "failed" &&
    (now.state === "none" || now.state === "current" || now.state === "invalidated");
  // 저장된 유효 선언은 [수정]을 누르거나 저장 안 한 입력이 있을 때만 입력을 연다. 없음, 무효는 바로 입력
  const isCurrent = now !== null && now !== "failed" && now.state === "current";
  const showForm = canEdit && (!isCurrent || editing || touched);

  const pickTarget = (id: string) => {
    setTargetId(id);
    setEditing(false);
    setSaveError(null);
    setServerField(null);
    setSaved("");
  };
  // 새 점검에서 '정책 선언'으로 오면 그 대상을 미리 고른다(사용자 11/23). 한 번 온 요청은 한 번만 쓴다
  const focus = useWb((st) => st.focusTarget);
  const usedFocus = useRef(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: pickTarget 은 렌더마다 새로 만들지만 하는 일이 같다
  useEffect(() => {
    if (!visible || !Array.isArray(targets) || !focus || focus.seq === usedFocus.current) return;
    usedFocus.current = focus.seq;
    if (targets.some((t) => t.id === focus.id)) pickTarget(focus.id);
  }, [visible, targets, focus]);
  const update = (next: DeclarationDraft) => {
    editGen.current++;
    reseedAfterSave.current = false;
    setDraft(next);
    setTouched(true);
    setSaved("");
    setSaveError(null);
    setServerField(null);
  };
  const save = () => {
    if (!target || busy) return;
    setTouched(true);
    if (allIssues.length) return;
    const forTarget = target.id;
    const startGen = editGen.current;
    setBusy(true);
    setSaveError(null);
    setServerField(null);
    saveDeclaration(target, normalizeDraft(draft))
      .then(() => {
        if (forTarget !== currentTarget.current) return;
        // 로컬 값을 믿지 않고 서버 값을 다시 읽어 보인다. 기다리는 동안 더 고쳤으면 그 입력은 덮지 않고 남긴다
        const clean = editGen.current === startGen;
        setSaved(clean ? "clean" : "newer");
        reseedAfterSave.current = clean;
        // 저장한 그대로면 다시 읽은 서버 값을 읽기 화면으로 보인다
        if (clean) setEditing(false);
        setAttempt((n) => n + 1);
      })
      .catch((e: unknown) => {
        if (forTarget !== currentTarget.current) return;
        setSaveError(saveFailureOf(e));
        setServerField(rejectedFieldOf(e));
      })
      .finally(() => setBusy(false));
  };

  // 고치던 입력을 버리고 저장된 선언(읽기 화면)으로 돌아간다
  const cancelEdit = () => {
    if (now === null || now === "failed" || now.state !== "current") return;
    editGen.current++;
    setDraft(draftFromStored(now.declaration));
    setTouched(false);
    setEditing(false);
    setSaveError(null);
    setServerField(null);
    setSaved("");
  };

  return (
    <>
      <UrlHead title="정책 선언" crumb="정책 선언" acts={<BackButton to="새 점검" onClick={() => goTo("new")} />} />
      {/* 오른쪽 패널 칸 없이 본문만(눌러 여는 상세가 없다), 입력은 화면 폭을 다 쓰는 격자로(사용자 12/15) */}
      <div className={cx(s.vb, s.solo)}>
        <div className={s.vm}>
          <section className={s.isec} aria-label="대상 선택">
            <h2>대상 선택</h2>
            {targets === "failed" ? <p className={s.empty}>대상 목록을 불러오지 못했습니다.</p> : null}
            {targets === null ? <p className={s.empty}>대상 목록 불러오는 중…</p> : null}
            {Array.isArray(targets) && targets.length === 0 ? (
              <p className={s.empty}>승인된 대상이 없습니다. 대상을 먼저 등록 / 승인하세요.</p>
            ) : null}
            <div className={s["decl-target"]}>
              {Array.isArray(targets) && targets.length > 0 ? (
                <select
                  className={cx(s.inp, s["w-url"])}
                  aria-label="선언할 대상"
                  value={targetId}
                  onChange={(e) => pickTarget(e.target.value)}
                >
                  <option value="">대상 선택…</option>
                  {targets.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.origin}
                    </option>
                  ))}
                </select>
              ) : null}
              {target?.scopeKnown ? (
                <dl className={s["decl-facts"]}>
                  <Fact k="승인 경로">
                    <span className={s.mono}>{target.pathPrefixes.join(", ") || "—"}</span>
                  </Fact>
                  <Fact k="승인 메서드">
                    <span className={s.mono}>{target.methods.join("/") || "—"}</span>
                  </Fact>
                  <Fact k="승인 판">{target.revision}</Fact>
                </dl>
              ) : null}
            </div>
            {target && !target.scopeKnown ? (
              <p className={s.help}>
                {scopeNow === "failed"
                  ? "승인 경로/메서드를 읽지 못했습니다 — 승인 범위 경고를 계산하지 않습니다."
                  : "승인 경로/메서드를 읽는 중…"}{" "}
                / 승인 판 <span className={s.mono}>{target.revision}</span>
              </p>
            ) : null}
          </section>

          {target ? (
            <section className={s.isec} aria-label="현재 선언">
              <div className={s["decl-vh"]}>
                <h2>현재 선언</h2>
                {isCurrent && canEdit && !showForm ? (
                  <button className={cx(s.btn, s.sm)} type="button" onClick={() => setEditing(true)}>
                    수정
                  </button>
                ) : null}
              </div>
              {now === null ? <p className={s.empty}>불러오는 중…</p> : null}
              {now === "failed" ? (
                <div className={cx(s.note, s.warn)} role="alert">
                  <Icon name="alert" />
                  <span className={s["lv-grow"]}>선언을 불러오지 못했습니다. 선언이 없다는 뜻이 아닙니다.</span>
                  <button className={cx(s.btn, s.sm)} type="button" onClick={() => setAttempt((n) => n + 1)}>
                    다시 읽기
                  </button>
                </div>
              ) : null}
              {now !== null && now !== "failed" && now.state === "unavailable" ? (
                <div className={cx(s.note, s.warn)} role="status">
                  <Icon name="alert" />
                  <span>서버에 선언 저장 기능이 아직 없습니다. 선언이 없다는 뜻이 아닙니다.</span>
                </div>
              ) : null}
              {now !== null && now !== "failed" && now.state === "not_found" ? (
                <div className={cx(s.note, s.warn)} role="alert">
                  <Icon name="alert" />
                  <span>이 대상을 찾지 못했습니다(삭제됐거나 다른 운영자의 대상). 선언이 없다는 뜻이 아닙니다.</span>
                </div>
              ) : null}
              {now !== null && now !== "failed" && now.state === "invalid" ? (
                <div className={cx(s.note, s.warn)} role="alert">
                  <Icon name="alert" />
                  <span className={s["lv-grow"]}>
                    저장된 선언의 모양을 확인할 수 없어 표시하지 않습니다(fail-closed). 기존 선언을 확인하기 전에는
                    입력을 열지 않습니다.
                  </span>
                  <button className={cx(s.btn, s.sm)} type="button" onClick={() => setAttempt((n) => n + 1)}>
                    다시 읽기
                  </button>
                </div>
              ) : null}
              {now !== null && now !== "failed" && now.state === "none" ? (
                <p className={s.empty}>이 대상에는 아직 선언이 없습니다.</p>
              ) : null}
              {now !== null && now !== "failed" && now.state === "invalidated" ? (
                <div className={cx(s.note, s.warn)} role="status">
                  <Icon name="alert" />
                  <span>{invalidatedReasonText(now.reason)} — 다시 선언해야 확정 단계가 돕니다.</span>
                </div>
              ) : null}
              {stored ? <StoredView d={stored} /> : null}
              {saved === "clean" && !saveError && !showForm ? (
                <p className={s.help} role="status">
                  저장했습니다. 서버에 저장된 선언을 다시 읽어 보입니다.
                </p>
              ) : null}
            </section>
          ) : null}

          {showForm ? (
            <section className={s.isec} aria-label="선언 입력">
              <h2>선언 입력</h2>
              <div className={s["decl-grp"]}>
                <h3>신원 확인</h3>
                <div className={s["decl-grid"]}>
                  <Field
                    label="신원 확인 경로 (GET)"
                    issues={at(issues, "identity.path")}
                    warnings={at(warnings, "identity.path")}
                  >
                    <input
                      className={cx(s.inp, s.mono, s["w-path"])}
                      aria-label="신원 확인 경로"
                      value={draft.identity.path}
                      onChange={(e) => update({ ...draft, identity: { ...draft.identity, path: e.target.value } })}
                      placeholder="/api/me"
                    />
                  </Field>
                  <Field label="응답 속 사용자 식별자 위치" issues={at(issues, "identity.subjectIdPath")}>
                    <input
                      className={cx(s.inp, s.mono, s["w-sel"])}
                      aria-label="사용자 식별자 위치"
                      placeholder="id"
                      value={draft.identity.subjectIdPath}
                      onChange={(e) =>
                        update({ ...draft, identity: { ...draft.identity, subjectIdPath: e.target.value } })
                      }
                    />
                  </Field>
                </div>
              </div>
              <RolesEditor roles={draft.roles} issues={issues} onChange={(roles) => update({ ...draft, roles })} />
              {at(issues, "types").map((m) => (
                <p key={m} className={s.err} role="alert">
                  {m}
                </p>
              ))}
              {draft.types.map((t, i) => (
                <TypeEditor
                  // biome-ignore lint/suspicious/noArrayIndexKey: 종류는 이름이 비거나 겹칠 수 있어 자리로 구분한다
                  key={i}
                  t={t}
                  index={i}
                  issues={issues}
                  warnings={warnings}
                  onChange={(next) => update({ ...draft, types: draft.types.map((x, j) => (j === i ? next : x)) })}
                  onRemove={() => update({ ...draft, types: draft.types.filter((_, j) => j !== i) })}
                />
              ))}
              <div className={s["decl-acts"]}>
                <button
                  className={cx(s.btn, s.sm)}
                  type="button"
                  onClick={() => update({ ...draft, types: [...draft.types, emptyType()] })}
                >
                  자원 종류 추가
                </button>
                <button
                  className={cx(s.btn, s.pri)}
                  type="button"
                  disabled={busy || (touched && allIssues.length > 0)}
                  onClick={save}
                >
                  {busy ? "저장 중…" : "선언 저장"}
                </button>
                {isCurrent ? (
                  <button className={cx(s.btn, s.sm)} type="button" disabled={busy} onClick={cancelEdit}>
                    취소
                  </button>
                ) : null}
              </div>
              {saveError ? (
                <p className={s.err} role="alert">
                  {SAVE_FAILURE_TEXT[saveError]}
                  {serverField ? (
                    <>
                      {" "}
                      문제 칸: <span className={s.mono}>{serverField}</span>
                    </>
                  ) : null}
                </p>
              ) : null}
              {saved === "clean" && !saveError ? (
                <p className={s.help} role="status">
                  저장했습니다. 서버에 저장된 선언을 다시 읽어 보입니다.
                </p>
              ) : null}
              {saved === "newer" && !saveError ? (
                <p className={s.help} role="status">
                  저장했습니다. 저장을 누른 뒤 고친 입력은 그대로 두었고 아직 저장 전입니다.
                </p>
              ) : null}
            </section>
          ) : null}
        </div>
      </div>
    </>
  );
}

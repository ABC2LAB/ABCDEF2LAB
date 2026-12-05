"use client";

// 계정별 진단 현황 · 접근 행렬 구획 (계약 docs/contracts/multi-account-authorization.md §3-1). 제품 접근통제 지도 아래에 같은 표
// 모양(productAccessMapView 의 표 스타일)으로 둔다. 자료는 계정별 현황 seam(getAccountCoverage)에서만 온다.
// ※ 칸은 관찰이지 판정이 아니다: 2xx 는 '응답 관찰'이고 접근 성공 · 정책 위반은 확정 단계 판정만 정한다. 로그인 실패 · 미탐색 ·
//   역할 미지정 계정의 영역은 미검증이고 '취약점 없음' · '정상 접근통제'로 적지 않는다.
// ※ 운영자 전용: 계정 자격 · 세션 값은 응답에 없다(라벨 · 역할 · 수만).

import { ApiError } from "@/lib/diagnosis/api";

import { cx } from "../../lib/cx";
import {
  type AccessCell,
  type AccessCellState,
  type AccountCoverage,
  ANONYMOUS_COLUMN,
  accountSplitLines,
  CELL_TEXT,
  EXPLORE_STATE_TEXT,
  getAccountCoverage,
  NOT_SENT_COLUMN,
  ROLE_TEXT,
  UNVERIFIED_TEXT,
} from "../../live/accountCoverage";
import { ACCOUNT_AUTH_LABEL } from "../../live/urlMap";
import { usePoll } from "../../live/usePoll";
import { Icon } from "../../ui/icons";
import s from "../../workbench.module.css";
import { tableStyle, tdStyle, thCol, thRow, wrapStyle } from "./productAccessMapView";

const CELL_ORDER: readonly AccessCellState[] = [
  "response_observed",
  "denied_observed",
  "other_status",
  "result_unknown",
  "blocked",
];

const columnText = (c: string) => {
  if (c === ANONYMOUS_COLUMN) return "비로그인";
  if (c === NOT_SENT_COLUMN) return "보내지 않음";
  return c;
};

const roleText = (a: AccountCoverage["accounts"][number]) => {
  if (a.roleReconfirmRequired) return "다시 확인 필요";
  return a.role ? ROLE_TEXT[a.role] : "미지정";
};

/** 로그인 결과 글. 계정별 현황만 내는 '로그인 기록 확인 불가'(history_unavailable)를 더한다 — 파서가 목록 밖 값은 받지 않는다 */
const AUTH_TEXT: Readonly<Record<string, string>> = {
  ...ACCOUNT_AUTH_LABEL,
  history_unavailable: "로그인 기록 확인 불가",
};
const authText = (v: string) => (v ? (AUTH_TEXT[v] ?? v) : "기록 없음");

/**
 * 탐색 칸: 상태 · 요청 수 · 그중 그 계정 세션으로 확인된 요청 수. 로그인 직후 확인 요청 1건만으로도 서버가 '탐색함'으로 셀 수 있어
 * (#1052 리뷰 P3-1), 확인 요청 수를 같이 보여 '탐색함'이 넓은 탐색으로 읽히지 않게 한다.
 */
export const explorationText = (e: NonNullable<AccountCoverage["accounts"][number]["exploration"]>): string =>
  `${EXPLORE_STATE_TEXT[e.state] ?? e.state} · 요청 ${e.requests} · 그 계정 세션 확인 ${e.confirmedRequests}`;

const accountLoginText = (a: AccountCoverage["accounts"][number]) => {
  const exploration = a.exploration?.auth ?? "";
  const diagnosis = a.diagnosis.auth;
  if (exploration && diagnosis && exploration !== diagnosis)
    return `탐색 ${authText(exploration)} · 진단 ${authText(diagnosis)}`;
  return authText(diagnosis || exploration);
};

/** 칸 하나: 상태별 수 + 마지막 응답 코드. 요청이 없으면 '요청 안 함'. */
export function accessCellText(cell: AccessCell | undefined): string {
  if (!cell) return "요청 안 함";
  const parts = CELL_ORDER.filter((k) => (cell.counts[k] ?? 0) > 0).map((k) => `${CELL_TEXT[k]} ${cell.counts[k]}`);
  if (!parts.length) return "요청 안 함";
  return cell.lastStatus ? `${parts.join(" · ")} (${cell.lastStatus})` : parts.join(" · ");
}

/** 다중 계정 진단 요약 한 줄. 결속 계정이 없으면 null. */
export function coverageSummaryText(c: AccountCoverage): string | null {
  const { entered, explored, diagnosed, allAccountsCovered } = c.summary;
  if (entered === 0) return null;
  if (c.journal === "invalid")
    return `입력한 계정 ${entered}개 중 그 계정 세션으로 탐색한 계정 ${explored}개입니다. 진단 기록을 확인할 수 없어 다중 계정 진단 범위는 모릅니다.`;
  if (allAccountsCovered) return `입력한 계정 ${entered}개 모두 그 계정 세션으로 탐색 · 진단 요청을 보냈습니다.`;
  return `입력한 계정 ${entered}개 중 그 계정 세션으로 탐색한 계정 ${explored}개 · 진단 요청을 보낸 계정 ${diagnosed}개입니다. 다중 계정 진단 완료가 아닙니다.`;
}

export function AccountCoverageSection({ taskId, active }: { taskId: string | null; active: boolean }) {
  const poll = usePoll((signal) => getAccountCoverage(taskId as string, signal), [taskId], {
    enabled: active && !!taskId,
  });
  if (!taskId) return null;
  // 404 = 이 경로가 없는 서버(소스 서버 · 옛 판) 또는 아직 결속 전 → 구획을 두지 않는다. 읽는 동안에도 두지 않는다(위 지도 구획의
  // '불러오는 중' 안내와 겹치지 않게).
  if (poll.error instanceof ApiError && poll.error.status === 404) return null;
  // 재조회 실패 뒤 usePoll이 보존한 이전 응답은 현재의 계정 현황으로 표시하지 않는다.
  const c = poll.error ? null : poll.data;
  if (!c && !poll.error) return null;
  return (
    <section className={s.isec} aria-label="계정별 진단 현황">
      <h2>계정별 진단 현황 (시험 계정 · 관찰)</h2>
      <p className={s.help}>
        그 계정 세션으로 실제로 보낸 요청만 셉니다(전송 통제 관찰). 칸은 관찰이고 판정이 아닙니다 — 접근 성공 · 위반은
        확정 단계 판정만 정합니다. 미검증 영역은 '취약점 없음'이 아닙니다.
      </p>
      {poll.error ? (
        <p className={s.help}>
          계정별 현황을 읽지 못했습니다.{" "}
          <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
            계정별 현황 다시 읽기
          </button>
        </p>
      ) : null}
      {c ? <AccountCoverageBody c={c} /> : null}
      {c ? (
        // 탭을 열 때 한 번 읽는다(위 지도와 같은 규칙). 점검 중 수치는 이 버튼으로 다시 읽는다.
        <p className={s.help}>
          <button className={cx(s.btn, s.sm)} type="button" onClick={poll.reload}>
            계정별 현황 다시 읽기
          </button>
        </p>
      ) : null}
    </section>
  );
}

function AccountCoverageBody({ c }: { c: AccountCoverage }) {
  const summary = coverageSummaryText(c);
  return (
    <>
      {c.accounts.length === 0 ? (
        <p className={s.empty}>이 점검에는 결속된 시험 계정이 없습니다(공개 영역만 진단).</p>
      ) : null}
      {summary ? (
        <div className={cx(s.note, !c.summary.allAccountsCovered && s.warn)} role="note">
          <Icon name={c.summary.allAccountsCovered ? "info" : "alert"} />
          <span className={s["lv-grow"]}>{summary}</span>
        </div>
      ) : null}
      {c.journal === "invalid" ? <p className={s.help}>전송 통제 기록을 검증하지 못해 진단 칸을 모릅니다.</p> : null}
      {c.accounts.length > 0 ? (
        <div style={wrapStyle}>
          <table style={tableStyle} aria-label="계정별 로그인 · 탐색 · 진단">
            <thead>
              <tr>
                <th scope="col" style={{ ...thCol, textAlign: "left" }}>
                  계정
                </th>
                <th scope="col" style={thCol}>
                  역할(운영자 진술)
                </th>
                <th scope="col" style={thCol}>
                  로그인
                </th>
                <th scope="col" style={thCol}>
                  탐색
                </th>
                <th scope="col" style={thCol}>
                  진단 요청
                </th>
                <th scope="col" style={thCol}>
                  미검증 사유
                </th>
              </tr>
            </thead>
            <tbody>
              {c.accounts.map((a) => (
                <tr key={a.label}>
                  <th scope="row" style={thRow} className={s.mono}>
                    {a.label}
                  </th>
                  <td style={tdStyle}>{roleText(a)}</td>
                  <td style={tdStyle}>{accountLoginText(a)}</td>
                  <td style={tdStyle}>{a.exploration ? explorationText(a.exploration) : "모름"}</td>
                  <td style={tdStyle}>
                    {c.journal === "invalid"
                      ? "기록 확인 불가"
                      : `${a.diagnosis.requests}건 · 경로 ${a.diagnosis.paths}`}
                    {c.journal !== "invalid" && a.diagnosis.denied ? ` · 거부 ${a.diagnosis.denied}` : ""}
                  </td>
                  <td style={tdStyle}>
                    {a.unverified.length ? a.unverified.map((r) => UNVERIFIED_TEXT[r]).join(" · ") : "없음"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      {accountSplitLines(c).map((line) => (
        <p className={s.help} key={line}>
          {line}
        </p>
      ))}
      {c.journal !== "invalid" &&
        (c.matrix.rows.length ? (
          <div style={wrapStyle}>
            <table style={tableStyle} aria-label="요청 경로 × 계정 접근 관찰">
              <thead>
                <tr>
                  <th scope="col" style={{ ...thCol, textAlign: "left" }}>
                    요청(실제 경로)
                  </th>
                  {c.matrix.columns.map((col) => (
                    <th scope="col" style={thCol} key={col} className={col.startsWith("(") ? undefined : s.mono}>
                      {columnText(col)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {c.matrix.rows.map((r) => (
                  <tr key={`${r.method} ${r.path}`}>
                    <th scope="row" style={thRow} className={s.mono}>
                      {`${r.method} ${r.path}`}
                    </th>
                    {c.matrix.columns.map((col) => (
                      <td style={tdStyle} key={col}>
                        {accessCellText(r.cells[col])}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className={s.empty}>진단 요청 기록이 아직 없습니다.</p>
        ))}
      {c.journal === "invalid" ? null : (
        <p className={s.help}>
          {[
            c.diagnosis.unattributed
              ? `세션이 섞이거나 한 계정에 묶지 못한 요청 ${c.diagnosis.unattributed}건(어느 계정에도 넣지 않음)`
              : "",
            c.diagnosis.attributionUnknown ? `계정 기록이 없는 요청 ${c.diagnosis.attributionUnknown}건` : "",
            c.matrix.pathUnavailable ? `경로를 표시할 수 없는 시도 ${c.matrix.pathUnavailable}건` : "",
            c.matrix.rowsOmitted ? `표에 다 싣지 못한 경로 ${c.matrix.rowsOmitted}개` : "",
            c.exploration.mixedSessions ? `탐색에서 세션이 섞인 요청 ${c.exploration.mixedSessions}건` : "",
          ]
            .filter(Boolean)
            .join(" · ") || "모든 요청이 한 계정 또는 비로그인으로 귀속됐습니다."}
        </p>
      )}
    </>
  );
}

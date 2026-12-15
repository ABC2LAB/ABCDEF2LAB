#!/usr/bin/env python3
"""화면 리허설 자동화(2026-11-21 사용자): 순서표 단계를 **화면 조작**으로 따라간다(헤드리스 크로미움, Playwright).

목적은 작업대 화면(프런트)이 실제 서버와 붙어 동작하는지 보는 것이라 값 입력·버튼은 화면으로 한다. 셸로 하는 것은
dns.sh(소유 확인 TXT 게시)·reset-vampi.sh(대상 리셋)뿐이다. 화면에 칸이 없는 단계(로그인 방식·계정 자격, 사용자 11/21)는
표에 '화면 없음 = 실패'로 남기고 그 값만 제품 API로 넣는다.

단계마다: 전체 페이지 캡처(비밀번호 칸은 가림, 로그인 단계는 로그인 뒤에만 찍음), 기대 문구 있음·없음, 화면 오류(alert) 표시,
브라우저 콘솔 오류, 실패한 네트워크 요청(4xx·5xx·끊김)을 단계별로 모으고, 서버 로그와 맞춰 볼 시각(UTC·한국)을 남긴다.
결과: shots-<시각>/results.json·results.md(단계·기대·실제·통과·캡처·서버 로그 시각). 제품 코드는 고치지 않는다.

사용(레포 밖 리허설 폴더에서, up.sh로 띄운 뒤):
  .venv/bin/python rh_ui.py --plan ui-plan.vampi.json [--steps 1-8] [--shots 기존 shots 폴더(이어 하기)]
브라우저 상태(점검 손잡이 등)는 private/browser-profile에 두어 여러 번 나눠 돌려도 이어진다(down.sh가 지움).
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

from playwright.sync_api import Page, sync_playwright

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = Path(jp.STATE)  # 설치 상태(private/·로그인 파일)
I = Path(jp.INSTALL)  # 설치 대본(dns.sh·ui-plan)
PRIV = R / "private"
KST = dt.timezone(dt.timedelta(hours=9))
SECRETISH = [(re.compile(r"(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+"), r"\1[가림]"),
             (re.compile(r"[A-Za-z0-9_\-+/=]{32,}"), "[긴 값 가림]")]


def now() -> dt.datetime:
    return dt.datetime.now(dt.timezone.utc)


def mask(text: str) -> str:
    for pattern, repl in SECRETISH:
        text = pattern.sub(repl, text)
    return text[:400]


def login_values() -> dict:
    text = (PRIV / "login.txt").read_text(encoding="utf-8")
    out = {"admin": re.search(r"관리자 비밀번호: (\S+)", text).group(1), "accounts": {}}
    for m in re.finditer(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)", text):
        out["accounts"][m.group(1)] = {"username": m.group(2), "password": m.group(3)}
    return out


class Recorder:
    """페이지 이벤트(콘솔 오류·실패 요청)를 시각과 함께 쌓고, 단계마다 그 구간만 잘라 결과 행을 만든다."""

    def __init__(self, page: Page, shots: Path, state: dict):
        self.page, self.shots, self.state = page, shots, state
        self.events: list[dict] = []
        page.on("console", lambda m: m.type == "error" and self.events.append(
            {"at": now().isoformat(), "kind": "console", "text": mask(m.text)}))
        page.on("pageerror", lambda e: self.events.append({"at": now().isoformat(), "kind": "pageerror", "text": mask(str(e))}))
        page.on("response", self._response)
        page.on("requestfailed", lambda r: self.events.append(
            {"at": now().isoformat(), "kind": "requestfailed", "text": f"{r.method} {r.url.split('?')[0]} {r.failure}"}))

    def _response(self, resp) -> None:
        if resp.status >= 400:
            self.events.append({"at": now().isoformat(), "kind": "http", "status": resp.status,
                                "text": f"{resp.request.method} {resp.url.split('?')[0].replace(BASE, '')} → {resp.status}"})

    def shot(self, name: str) -> str:
        path = self.shots / f"{name}.png"
        self.page.screenshot(path=str(path), full_page=True, mask=[self.page.locator("input[type=password]")])
        return path.name

    def snapshot(self, name: str) -> None:
        try:
            (self.shots / f"{name}.aria.txt").write_text(self.page.locator("body").aria_snapshot(), encoding="utf-8")
        except Exception as exc:  # 스냅숏은 진단 보조라 실패해도 단계는 이어 간다
            print(f"  스냅숏 실패 {name}: {exc}", file=sys.stderr)


class Step:
    """단계 하나: with 블록 안에서 화면을 조작하고 check()로 기대를 적는다. 예외는 실패로 남기고 다음 단계로 간다."""

    def __init__(self, rec: Recorder, num: str, title: str, expect: str, shot: bool = True):
        self.rec, self.num, self.title, self.expect, self.do_shot = rec, num, title, expect, shot
        self.checks: list[tuple[str, bool]] = []
        self.notes: list[str] = []
        self.forced: str | None = None

    def __enter__(self):
        self.start = now()
        self.mark = len(self.rec.events)
        print(f"[{self.start.astimezone(KST):%H:%M:%S}] {self.num} {self.title}", flush=True)
        return self

    def check(self, label: str, ok: bool) -> bool:
        self.checks.append((label, bool(ok)))
        return bool(ok)

    def note(self, text: str) -> None:
        self.notes.append(mask(text))

    def fail(self, why: str) -> None:
        self.forced = why

    def __exit__(self, kind, exc, tb):
        end = now()
        if exc is not None:
            self.notes.append(f"예외: {mask(f'{kind.__name__}: {exc}')}")
        shot = ""
        if self.do_shot:
            try:
                shot = self.rec.shot(f"{self.num.replace('/', '-')}")
                self.rec.snapshot(self.num.replace('/', '-'))
            except Exception as e:
                self.notes.append(f"캡처 실패: {mask(str(e))}")
        alerts = []
        try:
            for el in self.rec.page.get_by_role("alert").all():
                t = el.inner_text().strip()
                if t:
                    alerts.append(mask(t))
        except Exception:
            pass
        events = self.rec.events[self.mark:]
        console = [e["text"] for e in events if e["kind"] in ("console", "pageerror")]
        failed = [e["text"] for e in events if e["kind"] in ("http", "requestfailed")]
        passed = (exc is None and self.forced is None and all(ok for _, ok in self.checks))
        row = {"step": self.num, "title": self.title, "expect": self.expect,
               "actual": "; ".join([f"{'✓' if ok else '✗'} {label}" for label, ok in self.checks] + self.notes
                                   + ([f"실패: {self.forced}"] if self.forced else [])),
               "pass": passed, "shot": shot, "alerts": alerts, "console_errors": console, "failed_requests": failed,
               "utc": f"{self.start:%H:%M:%S}~{end:%H:%M:%S}",
               "kst": f"{self.start.astimezone(KST):%H:%M:%S}~{end.astimezone(KST):%H:%M:%S}"}
        self.rec.state.setdefault("rows", []).append(row)
        save(self.rec.shots, self.rec.state)
        print(f"    → {'통과' if passed else '실패'} {row['actual'][:300]}", flush=True)
        return True  # 예외는 행에 남기고 삼킨다(다음 단계로)


def save(shots: Path, state: dict) -> None:
    (shots / "results.json").write_text(json.dumps(state, ensure_ascii=False, indent=1), encoding="utf-8")
    lines = ["| 단계 | 기대 | 실제 | 통과 | 캡처 | 서버 로그 시각(한국) | 콘솔 오류 | 실패 요청 |", "|---|---|---|---|---|---|---|---|"]
    for r in state.get("rows", []):
        cell = lambda v: str(v).replace("|", "\\|").replace("\n", " ")
        lines.append(f"| {r['step']} {cell(r['title'])} | {cell(r['expect'])} | {cell(r['actual'])} | {'통과' if r['pass'] else '**실패**'} "
                     f"| {r['shot']} | {r['kst']} | {len(r['console_errors'])} | {cell('; '.join(r['failed_requests'][:6]))} |")
    (shots / "results.md").write_text("\n".join(lines) + "\n", encoding="utf-8")


# ---------- 제품 API(화면에 칸이 없는 값만) ----------
def api(method: str, path: str, body=None, token: str | None = None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode())
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {}


def admin_token(values: dict) -> str:
    status, body = api("POST", "/api/auth/login", {"username": "ABC2LAB", "password": values["admin"]})
    if status != 200:
        raise RuntimeError(f"관리자 API 로그인 {status}")
    return body["token"]


def target_id(token: str, origin: str) -> str:
    status, body = api("GET", "/api/product/targets", token=token)
    found = [t for t in body.get("targets", []) if t.get("origin") == origin and t.get("state") == "approved"]
    if status != 200 or not found:
        raise RuntimeError(f"승인된 대상 없음({status})")
    return found[-1]["id"]


# ---------- 화면 조작 도우미 ----------
def select_target(page: Page, name: str, plan: dict) -> None:
    """대상 고르기 상자에서 계획의 대상(호스트 이름)이 든 항목을 고른다(11/30: 한 설치에 대상 셋 — 첫 항목 고정이면 다른 대상을 고름)."""
    host = re.sub(r"^https?://", "", plan["target_url"]).split("/")[0].split(":")[0]
    box = page.get_by_role("combobox", name=name)
    labels = box.locator("option").all_inner_texts()
    idx = [i for i, t in enumerate(labels) if host in t]
    if len(idx) != 1:
        raise RuntimeError(f"대상 항목을 하나로 못 고름({host}): {len(idx)}개")
    box.select_option(index=idx[0])


def goto(page: Page, hash_: str, wait_ms: int = 2000) -> None:
    page.goto(BASE + "/" + hash_)
    page.wait_for_timeout(wait_ms)


def main_text(page: Page) -> str:
    try:
        return page.locator("main").inner_text(timeout=10000)
    except Exception:
        return ""


def has(page: Page, text: str) -> bool:
    return text in main_text(page)


def rail_count(page: Page, label: str) -> int | None:
    try:
        name = page.get_by_role("button", name=re.compile(rf"^{label} \d+건")).first.get_attribute("aria-label") or \
            page.get_by_role("button", name=re.compile(rf"^{label} \d+건")).first.inner_text()
    except Exception:
        return None
    m = re.search(r"(\d+)", name or "")
    return int(m.group(1)) if m else None


def fill_new_scan(page: Page, plan: dict, scan: dict, st: Step) -> None:
    """새 점검 1·2쪽을 채우고 '승인 범위 확인'까지 누른다(시작은 하지 않는다)."""
    goto(page, "#new")
    if page.get_by_role("button", name="새로 입력").count():
        page.get_by_role("button", name="새로 입력").click()
        page.wait_for_timeout(1500)
    page.get_by_role("textbox", name="사이트 주소").fill(plan["target_url"])
    page.get_by_role("textbox", name="점검 이름 (선택)").fill(scan["name"])
    page.wait_for_timeout(3000)
    page.get_by_role("button", name="다음", exact=True).click()
    page.wait_for_timeout(2500)
    page.get_by_role("radio", name=re.compile("^" + scan["mode"])).check()
    page.get_by_role("textbox", name="제외 경로", exact=True).fill("\n".join(plan["exclusions"]))
    # 로그인 칸 기본은 '로그인 없이 점검'이다(2026-12-15). 시험 계정을 넣은 회차는 '로그인해서 점검'을 직접 고른다
    # (안 고르면 시험 계정 없이 돈다)
    if plan.get("accounts"):
        auth = page.get_by_role("radio", name="로그인해서 점검", exact=True)
        if auth.count():
            auth.first.check()
            st.note("로그인해서 점검 고름" + ("" if auth.first.is_checked() else "(안 골라짐)"))
        else:
            st.note("로그인 여부 칸 없음")
    # 외부 모델 회차의 시험 계정 외부 전송 동의(external_test_accounts). 이 칸은 '승인 범위 확인' 전에만 보인다(1차 첫 시도에서
    # 놓쳐 시험 계정 없이 돌았다 — 2026-11-21). 대상에 시험 계정이 있고 서버 진술 문장을 받았을 때만 나온다.
    ext_radio = page.get_by_role("radio", name="외부 API")
    external = ext_radio.count() > 0 and ext_radio.first.is_checked()
    consent = page.get_by_role("checkbox", name=re.compile("계정 비밀번호는 모델에 전달되지 않습니다"))
    consented = False
    if consent.count():
        consent.first.check()
        consented = consent.first.is_checked()
        st.note("시험 계정 외부 전송 동의 체크" + ("" if consented else "(체크 안 됨)"))
    else:
        st.note("시험 계정 외부 전송 동의 칸 없음")
    st.state_flags = {"external": external, "consented": consented}
    # 권한 확인 한 줄(12/15, 전엔 #866 시작 확인 두 칸: 제외 경로 검토, 복사본/백업). 체크해야 '승인 범위 확인'이 켜진다.
    # 리허설 대상(VAmPI)은 매번 새로 띄운 연습 대상이라 운영자 확인을 대신 체크한다.
    for label in ("이 대상에 모의 점검을 수행할 권한이",):
        box = page.get_by_role("checkbox", name=re.compile(label))
        if box.count():
            box.first.check()
            st.note(f"권한 확인 체크: {label}")
    page.get_by_role("button", name="승인 범위 확인", exact=True).click()
    page.wait_for_timeout(5000)


def consent_and_start(page: Page, st: Step) -> bool:
    """점검 요약 패널의 동의 칸을 모두 체크하고 '점검 시작'을 누른다. 체크한 칸 이름을 남긴다."""
    panel = page.get_by_role("complementary", name="점검 요약")
    boxes = panel.get_by_role("checkbox").all()
    for box in boxes:
        if box.is_enabled() and not box.is_checked():
            box.check()
            st.note(f"동의 체크: {(box.get_attribute('aria-label') or box.evaluate('e => e.labels && e.labels[0] ? e.labels[0].innerText : \"\"'))[:80]}")
    start = panel.get_by_role("button", name="점검 시작")
    if not start.is_enabled():
        st.note("점검 시작 버튼이 꺼져 있음")
        return False
    start.click()
    page.wait_for_timeout(6000)
    return True


def wait_scan_done(page: Page, rec: Recorder, st: Step, limit_s: int, tag: str) -> bool:
    """진행 중 0건이 될 때까지 기다린다(화면 레일 숫자). 5분마다 진행 화면을 캡처한다."""
    began = time.monotonic()
    last_shot = 0.0
    seen_running = False
    while time.monotonic() - began < limit_s:
        page.reload()
        page.wait_for_timeout(4000)
        running = rail_count(page, "진행 중")
        if running:
            seen_running = True
        if time.monotonic() - last_shot > 300:
            rec.shot(f"{tag}-progress-{int(time.monotonic() - began)}s")
            rec.snapshot(f"{tag}-progress-{int(time.monotonic() - began)}s")
            last_shot = time.monotonic()
        if running:
            read_candidates(page, rec.state, tag)
        if seen_running and running == 0:
            st.note(f"끝남(약 {int(time.monotonic() - began)}초)")
            return True
        if not seen_running and time.monotonic() - began > 120:
            st.note("진행 중 표시를 2분 동안 못 봄")
            return running == 0
        time.sleep(20)
    st.note(f"{limit_s}초 안에 안 끝남")
    return False


def read_candidates(page: Page, state: dict, tag: str) -> None:
    """진행 화면의 발견 후보 줄을 읽어 둔다(단계 9: 줄마다 '검토 필요', 확정처럼 보이지 않음)."""
    goto(page, "#live", 3000)
    rows = [re.sub(r"\s+", " ", t) for t in page.locator("#lFinds li").all_inner_texts()]
    seen = state.setdefault("candidates", {}).setdefault(tag, [])
    for r in rows:
        if r not in seen:
            seen.append(r)


def verdict_text(page: Page, scan_name: str | None = None) -> dict:
    """보고서의 '재현 검증 결과'(전 이름 '제품 확정 단계 판정')와 지도의 '제품 확정 단계 표' 글. 이 브라우저가 이어 보는 점검이 없으면(다른 실행,
    브라우저 재시작 뒤) 끝난 점검 목록에서 그 점검 이름 줄을 눌러 다시 연다."""
    out = {"reopened": False}
    goto(page, "#report", 5000)
    if scan_name and page.get_by_role("region", name="재현 검증 결과").count() == 0:
        # F14b(#853): 이어 보는 점검이 없으면 레일 '끝난 점검'에 서버 끝난 점검 수와 목록 안내가 보여야 한다
        rail = page.get_by_role("complementary", name="주 메뉴")
        out["rail_unfollowed_ended"] = re.sub(r"\s+", " ", rail.inner_text()) if rail.count() else ""
        goto(page, "#finished", 4000)
        row = page.get_by_role("button", name=re.compile(re.escape(scan_name)))
        if row.count():
            row.first.click()
            page.wait_for_timeout(3000)
            out["reopened"] = True
        goto(page, "#report", 5000)
    sec = page.get_by_role("region", name="재현 검증 결과")
    out["report"] = re.sub(r"\s+", " ", sec.inner_text()) if sec.count() else ""
    # 접근통제 지도는 따로 된 화면(#accessmap)이 없어지고 보고서 [접근통제 지도] 탭 하나다(12/15). 읽은 뒤 [취약점 목록] 탭으로
    # 돌려 둔다 — 탭은 같은 점검 안에서 이어져서, 다음 호출의 '재현 검증 결과'(취약점 목록 탭)가 숨겨진 채 읽히지 않게
    tab = page.get_by_role("tab", name="접근통제 지도")
    if tab.count():
        tab.first.click()
        page.wait_for_timeout(5000)
    sec = page.get_by_role("region", name="제품 확정 단계 표")
    out["map"] = re.sub(r"\s+", " ", sec.inner_text()) if sec.count() else ""
    back = page.get_by_role("tab", name=re.compile(r"^취약점 목록"))
    if back.count():
        back.first.click()
    return out


def drive_approval_scan(page: Page, rec: Recorder, plan: dict, limit_s: int, resume: dict | None = None) -> dict:
    """사용자 승인 모드 점검을 화면으로 끌고 간다: 범위 확인(경로 고르기) → 쓰기 요청 승인 하나·거부 하나 →
    생성 경로(POST create_path) 요청은 처음 본 뒤 create_wait_seconds 기다렸다 승인 → 진행 중 0건까지."""
    log = {"selection": None, "decisions": [], "first_seen": {}}
    if resume is not None:  # 이어 하기: 범위 선택은 이미 보냈고, 쓰기 승인·거부를 한 번씩 했다면 그 상태를 이어 받는다
        log["selection"] = resume.get("selection")  # 범위 선택 전에 끊겼으면 이어서 고른다
        done = resume.get("decisions", [])
        approved_prev = any(d.get("action") == "allow" and not d.get("create") for d in done)
        denied_prev = any(d.get("action") == "deny" for d in done)
    else:
        approved_prev = denied_prev = False
    began = time.monotonic()
    seen_running = False
    approved_other, denied_other = approved_prev, denied_prev
    last_shot = 0.0
    while time.monotonic() - began < limit_s:
        # 범위 확인
        if log["selection"] is None:
            goto(page, "#scope", 3000)
            start = page.get_by_role("button", name="선택한 범위로 점검 시작")
            if start.count():
                picked = []
                # 범위 확인 화면: 경로마다 버튼("GET /books/v1, 승인 후 전송, 요청·응답 보기")이 있고, 누르면 오른쪽 '경로 상세'에
                # "<메서드> <경로> 점검에 포함" 체크가 나온다(1차 첫 시도에서 체크박스만 찾다 못 고름 — 2026-11-22).
                buttons = page.get_by_role("region", name="발견한 API").get_by_role("button")
                names = [b.get_attribute("aria-label") or b.inner_text() for b in buttons.all()]
                for name in names:
                    m = re.match(r"^(GET|HEAD|POST|PUT|PATCH|DELETE) (\S+?),", name or "")
                    if not m:
                        continue
                    method, path = m.groups()
                    if not any(path == sp or path.startswith(sp.rstrip("/") + "/") for sp in plan["scope_paths"]):
                        continue
                    if "점검에 포함" in name:
                        picked.append(f"{method} {path}(이미 포함)")
                        continue
                    page.get_by_role("button", name=name, exact=True).click()
                    page.wait_for_timeout(800)
                    box = page.get_by_role("checkbox", name=f"{method} {path} 점검에 포함")
                    if box.count() and box.first.is_enabled() and not box.first.is_checked():
                        box.first.check()
                        page.wait_for_timeout(500)
                        picked.append(f"{method} {path}")
                rec.shot("19-scope")
                rec.snapshot("19-scope")
                enabled = start.is_enabled()
                if enabled:
                    start.click()
                    page.wait_for_timeout(4000)
                log["selection"] = {"at": now().isoformat(), "picked": picked[:20], "button_enabled": enabled}
        # 승인 대기
        goto(page, "#live", 3000)
        running = rail_count(page, "진행 중")
        if running:
            seen_running = True
            read_candidates(page, rec.state, "scan3")
            goto(page, "#live", 2000)
        blocks = page.locator('[class*="decide"]').filter(has=page.get_by_role("button", name="승인", exact=True))
        if blocks.count():
            # F13: '승인 필요로 보류' 칸의 설명이 실제 대기 요청 메서드로 쓰였는지 보려고, 대기 중인 요청 메서드와 그 칸 글을 같이 남긴다
            cell = page.locator('[class*="cell"]').filter(has_text="승인 필요로 보류")
            methods = sorted({m.group(1) for m in (re.search(r"\b(GET|HEAD|POST|PUT|PATCH|DELETE)\b", re.sub(r"\s+", " ", blocks.nth(j).inner_text())) for j in range(blocks.count())) if m})
            entry = {"pending_methods": methods, "cell": re.sub(r"\s+", " ", cell.first.inner_text()) if cell.count() else ""}
            if entry not in log.setdefault("held_cells", []):
                log["held_cells"].append(entry)
        for i in range(blocks.count()):
            b = blocks.nth(i)
            text = re.sub(r"\s+", " ", b.inner_text())
            m = re.search(r"\b(GET|HEAD|POST|PUT|PATCH|DELETE)\b\s*(\S+)", text)
            method, path = (m.group(1), m.group(2)) if m else ("?", "?")
            key = f"{method} {path} #{i}"
            first = log["first_seen"].setdefault(key, time.monotonic())
            is_create = method == "POST" and path.startswith(plan["create_path"])
            if is_create:
                if time.monotonic() - first < plan["create_wait_seconds"]:
                    continue
                action = "allow"
            elif not approved_other:
                action, approved_other = "allow", True
            elif not denied_other:
                action, denied_other = "deny", True
            else:
                action = "deny"
            rec.shot(f"20-approval-{len(log['decisions']) + 1}-before")
            btn = b.get_by_role("button", name="승인" if action == "allow" else "거부", exact=True)
            if btn.count() == 0:
                break  # 목록이 그새 바뀜 — 다시 읽는다(1차: 여기서 20초 기다리다 예외로 승인 처리가 끊김)
            if not btn.first.is_enabled():
                log["decisions"].append({"what": f"{method} {path}", "action": action, "result": "버튼 꺼짐"})
                continue
            btn.first.click()
            page.wait_for_timeout(3000)
            waited = int(time.monotonic() - first)
            after = main_text(page)
            log["decisions"].append({"what": f"{method} {path}", "action": action, "waited_s": waited, "create": is_create,
                                     "at": now().isoformat(), "denied_msg": "이 요청을 거부했습니다" in after})
            rec.shot(f"20-approval-{len(log['decisions'])}-after")
            rec.state["approval_log"] = log
            save(rec.shots, rec.state)
            break  # 목록이 바뀌었으니 다시 읽는다
        if time.monotonic() - last_shot > 300:
            rec.shot(f"scan3-progress-{int(time.monotonic() - began)}s")
            last_shot = time.monotonic()
        if seen_running and running == 0:
            log["ended_after_s"] = int(time.monotonic() - began)
            return log
        time.sleep(5)
    log["timeout"] = True
    return log


# ---------- 단계 ----------
def run_steps(page: Page, rec: Recorder, plan: dict, values: dict, wanted: set[str]) -> None:
    state = rec.state
    origin = re.match(r"https?://[^/]+", plan["target_url"]).group(0)

    def want(n: str) -> bool:
        return n in wanted

    if want("1"):
        with Step(rec, "1", "관리자 로그인", "작업대 첫 화면이 열린다(로그인 안 됨 표시 없음)") as st:
            goto(page, "")
            if page.get_by_role("textbox", name="비밀번호").count():
                page.get_by_role("textbox", name="비밀번호").fill(values["admin"])
                page.get_by_role("button", name="로그인", exact=True).click()
                page.wait_for_timeout(3000)
            st.check("'로그인 안 됨' 없음", page.get_by_role("button", name="로그인 안 됨").count() == 0)
            st.check("대시보드 보임", page.get_by_role("heading", name="대시보드").count() > 0)

    if want("2"):
        with Step(rec, "2", "대상 등록(화면)", "등록되고 소유 확인 TXT 이름·값이 보인다. 쓰기 동의 문구가 실제 집행과 같다") as st:
            goto(page, "#new")
            page.get_by_role("textbox", name="사이트 주소").fill(plan["target_url"])
            page.wait_for_timeout(2500)
            # 11/24 화면 개편(#920, #922): 경로, 근거, 유효 시간 칸 없이 동의 두 칸(#targetAttest, #targetReversible)만 있다.
            # 승인 경로는 입력한 주소의 경로다. 12/15 부터 권한 확인 줄(#targetAttest)은 오른쪽 약관 동의 맨 위에 늘 있고,
            # '사이트 주소' 줄 오른쪽 끝 'URL 인증'을 누르면 바로 등록한다(전엔 '대상 등록').
            page.locator("#targetAttest").check()
            consent = page.locator("label:has(#targetReversible)").inner_text()
            for text in plan["consent_must_have"]:
                st.check(f"동의 문구에 '{text}'", text in consent)
            for text in plan["consent_must_not_have"]:
                st.check(f"동의 문구에 '{text}' 없음", text not in consent)
            st.note("동의 문구: " + consent.replace("\n", " ")[:300])
            if plan["reversible"]:
                page.locator("#targetReversible").check()
            rec.shot("2-form")
            page.get_by_role("button", name="URL 인증", exact=True).click()
            page.wait_for_timeout(3000)
            name = page.locator("#targetChallengeName").inner_text(timeout=10000).strip()
            value = page.locator("#targetChallengeValue").inner_text().strip()
            state["challenge"] = {"name": name, "value": value}
            st.check("TXT 이름·값 보임", bool(name and value))

    if want("3"):
        with Step(rec, "3", "TXT 게시(셸 dns.sh)", "dns_txt 204", shot=False) as st:
            ch = state.get("challenge") or {}
            out = subprocess.run([str(I / "dns.sh"), ch.get("name", ""), ch.get("value", "")], capture_output=True, text=True, timeout=60)
            st.note(out.stdout.strip()[-200:])
            st.check("204", '"dns_txt": 204' in out.stdout)

    if want("4"):
        with Step(rec, "4", "대상 승인(화면 'TXT 레코드 확인')", "승인됨, 승인된 대상 줄에 경로·메서드·상한") as st:
            goto(page, "#new")
            page.get_by_role("textbox", name="사이트 주소").fill(plan["target_url"])
            page.wait_for_timeout(2500)
            # 등록한 대상은 주소 밑에 TXT 레코드와 'TXT 레코드 확인'이 바로 나온다('URL 인증'은 새로 등록하니 누르지 않는다)
            page.get_by_role("button", name="TXT 레코드 확인").click()
            page.wait_for_timeout(8000)
            text = main_text(page)
            # 11/30 화면 문구: 승인 뒤 '서버가 소유 / 범위 / DNS / TLS 를 확인해 승인했습니다.'와 '승인 철회' 버튼(옛 '승인된 대상' 줄은 없어짐)
            st.check("승인 완료 문구 보임", "확인해 승인했습니다" in text)
            st.check("'승인 철회' 버튼 보임", page.get_by_role("button", name="승인 철회").count() > 0)
            st.check("쓰기 메서드(POST) 승인됨", "POST" in text)

    token = None
    # 7단계도 저장된 선언을 API로 읽어 소유자 칸을 확인한다(화면의 '현재 선언' 영역은 요약만 보여 종류별 칸이 없다).
    if want("5") or want("6") or want("7"):
        token = admin_token(values)
        state["target_id"] = target_id(token, origin)

    if want("5"):
        with Step(rec, "5", "로그인 방식(화면)", "화면에서 로그인 방식을 저장한다('저장했습니다')") as st:
            goto(page, "#classify")
            fresh = page.get_by_role("combobox", name="분류할 대상").count() > 0
            st.check("해시 이동만으로 승인 대상이 보임(F2, 새로고침 없이)", fresh)
            if not fresh:
                page.reload()
                page.wait_for_timeout(3000)
            select_target(page, "분류할 대상", plan)
            page.wait_for_timeout(2500)
            sec = page.get_by_role("region", name="대상 로그인 방식")
            if sec.count() == 0:
                st.fail("화면 없음 — 작업대에 로그인 방식 입력 칸이 없음(서버 PUT /targets/{id}/login만 있음). 사용자 결정으로 API로 넣음")
                status, _ = api("PUT", f"/api/product/targets/{state['target_id']}/login", plan["login"], token)
                st.note(f"API PUT login → {status}")
            else:
                lg = plan["login"]
                page.locator("#loginPath").fill(lg["path"])
                page.locator("#loginFormat").select_option(lg["format"])
                page.locator("#loginUsernameField").fill(lg["username_field"])
                page.locator("#loginPasswordField").fill(lg["password_field"])
                page.locator("#loginSessionKind").select_option("header")
                page.locator("#loginJsonField").fill(lg["json_field"])
                page.locator("#loginHeader").fill(lg["header"])
                page.locator("#loginPrefix").fill(lg["prefix"])
                sec.get_by_role("button", name="로그인 방식 저장").click()
                page.wait_for_timeout(2500)
                st.check("'저장했습니다' 보임", sec.get_by_role("status").filter(has_text="저장했습니다").count() > 0)
                st.check("오류 알림 없음", sec.get_by_role("alert").count() == 0)

    if want("6"):
        with Step(rec, "6", "계정 둘 등록·시험 표시(화면)", "두 계정이 시험 계정(승인)으로 분류된다") as st:
            goto(page, "#classify")
            fresh = page.get_by_role("combobox", name="분류할 대상").count() > 0
            st.check("해시 이동만으로 승인 대상이 보임(새로고침 없이)", fresh)
            if not fresh:
                st.note("대상 목록 갱신 안 됨: '" + re.sub(r"\s+", " ", page.get_by_role("region", name="대상 선택").inner_text())[:80] + "' → 새로고침 뒤 진행")
                page.reload()
                page.wait_for_timeout(3000)
            select_target(page, "분류할 대상", plan)
            page.wait_for_timeout(2500)
            for label in plan["accounts"]:
                page.get_by_role("textbox", name="새 계정 라벨").fill(label)
                page.get_by_role("button", name="계정 등록").click()
                page.wait_for_timeout(2500)
            for label in plan["accounts"]:
                row = page.get_by_role("list", name="계정 목록").get_by_role("listitem").filter(has_text=label)
                row.get_by_role("button", name="시험 표시").click()
                page.wait_for_timeout(1500)
                boxes = row.get_by_role("checkbox")
                for i in range(boxes.count()):
                    boxes.nth(i).check()
                row.get_by_role("button", name="동의하고 표시").click()
                page.wait_for_timeout(2500)
            text = main_text(page)
            m = re.search(r"시험 계정\(승인\)\s*(\d+)", text)
            st.check("시험 계정(승인) 2", bool(m and int(m.group(1)) == len(plan["accounts"])))
        with Step(rec, "6b", "계정 자격(화면)", "두 계정 자격을 화면에서 넣고 '자격 설정됨(값 비표시)'로 보인다") as st:
            listing = page.get_by_role("list", name="계정 목록")
            if listing.get_by_role("button", name=re.compile("^자격 (다시 )?입력$")).count() == 0:
                st.fail("화면 없음 — 작업대에 계정 자격 입력 칸이 없음(서버 PUT …/accounts/{label}/credential만 있음). 사용자 결정으로 API로 넣음")
                for label in plan["accounts"]:
                    acc = values["accounts"][label]
                    status, _ = api("PUT", f"/api/product/targets/{state['target_id']}/accounts/{label}/credential",
                                    {"username": acc["username"], "password": acc["password"]}, token)
                    st.note(f"API PUT credential {label} → {status}")
            else:
                for label in plan["accounts"]:
                    acc = values["accounts"][label]
                    row = listing.get_by_role("listitem").filter(has_text=label)
                    row.get_by_role("button", name=re.compile("^자격 (다시 )?입력$")).click()
                    page.wait_for_timeout(1000)
                    row.get_by_role("textbox", name="사용자명").fill(acc["username"])
                    row.locator('input[aria-label="비밀번호"]').fill(acc["password"])
                    row.get_by_role("button", name="자격 등록").click()
                    page.wait_for_timeout(2500)
                    st.check(f"{label} 자격 칸이 보낸 뒤 비워짐",
                             row.locator('input[aria-label="비밀번호"]').count() == 0 or row.locator('input[aria-label="비밀번호"]').input_value() == "")
                text = main_text(page)
                st.check("'자격 등록됨' 표시 2", text.count("자격 등록됨") >= len(plan["accounts"]))
                st.check("비밀번호 값이 화면에 없음", not any(values["accounts"][l]["password"] in text for l in plan["accounts"]))

    if want("7"):
        d = plan["declaration"]
        k = d["kind"]
        with Step(rec, "7", "정책 선언(화면)", "저장 뒤 선언이 활성(현재)으로 보인다") as st:
            goto(page, "#declaration")
            select_target(page, "선언할 대상", plan)
            page.wait_for_timeout(2500)
            target_line = re.sub(r"\s+", " ", page.get_by_role("region", name="대상 선택").inner_text())
            st.note("대상 줄: " + target_line[:160])
            st.check("대상 줄에 승인 경로·메서드가 보임", "승인 경로 —" not in target_line and "승인 메서드 —" not in target_line)
            page.get_by_role("textbox", name="신원 확인 경로").fill(d["identity_path"])
            page.get_by_role("textbox", name="사용자 식별자 위치").fill(d["subject_path"])
            page.get_by_role("textbox", name="소유 / 생성 계정").fill(d["owner"])
            page.get_by_role("textbox", name="교차 조회 계정").fill(d["cross"])
            page.get_by_role("checkbox", name="두 계정이 같은 권한 등급").check()
            page.get_by_role("textbox", name="자원 종류 1 이름").fill(k["name"])
            page.get_by_role("combobox", name="자원 종류 1 공유 방식").select_option(label=k["sharing"])
            page.get_by_role("textbox", name="자원 종류 1 소유자 전용 필드").fill(k["owner_fields"])
            page.get_by_role("textbox", name="자원 종류 1 생성 경로").fill(k["create_path"])
            page.get_by_role("combobox", name="자원 종류 1 생성 메서드").select_option(label=k["create_method"])
            st.check("승인된 POST에 'POST 가 없습니다' 경고 없음", not has(page, "대상 승인에 POST 가 없습니다"))
            page.get_by_role("combobox", name="자원 종류 1 본문 모양").select_option(label=k["body_format"])
            page.get_by_role("textbox", name="자원 종류 1 본문 틀").fill(k["body_template"])
            page.wait_for_timeout(800)
            page.get_by_role("combobox", name="자원 종류 1 표식 칸").select_option(label=k["marker_field"])
            page.get_by_role("combobox", name="자원 종류 1 객체 ID 출처").select_option(label=k["id_source"])
            page.wait_for_timeout(500)
            page.get_by_role("textbox", name="자원 종류 1 객체 ID 위치").fill(k["id_location"])
            page.get_by_role("textbox", name="자원 종류 1 조회 경로 틀").fill(k["read_path"])
            page.get_by_role("textbox", name="자원 종류 1 데이터 위치").fill(k["data_location"])
            # 12/7 사용자: 조회 응답의 소유자 칸(read.owner_path, 읽기 기반 비교 R1). 계획에 있을 때만 채운다(다른 대상 계획은 그대로).
            if k.get("owner_path"):
                page.get_by_role("textbox", name="자원 종류 1 소유자 ID 칸").fill(k["owner_path"])
            rec.shot("7-form")
            page.get_by_role("button", name="선언 저장").click()
            page.wait_for_timeout(4000)
            current = page.get_by_role("region", name="현재 선언").inner_text()
            st.note("현재 선언: " + re.sub(r"\s+", " ", current)[:200])
            st.check("현재 선언에 종류 1개·A·B", "자원 종류 1개" in current and d["owner"] in current and d["cross"] in current)
            st.check("'아직 선언이 없습니다' 아님", "아직 선언이 없습니다" not in current)
            if k.get("owner_path"):
                # 12/9: 화면의 '현재 선언' 영역은 선언자·시각·종류 수·A/B 요약만 보여 종류별 칸(소유자 ID 칸)이 없다 — 화면 글로 보면
                # 늘 실패했다(12/8·12/9 체인). 저장된 선언을 API로 읽어 그 종류의 read.owner_path가 계획 값과 같은지 본다.
                status, body = api("GET", f"/api/product/targets/{state['target_id']}/declaration", token=token)
                types = ((body.get("declaration") if isinstance(body, dict) else None) or {}).get("types") or []
                stored = {(t or {}).get("type"): ((t or {}).get("read") or {}).get("owner_path") for t in types if isinstance(t, dict)}
                st.note(f"API GET declaration → {status}, 종류 {sorted(stored, key=str)}")
                st.check("저장된 선언(API)에 소유자 ID 칸", status == 200 and stored.get(k["name"]) == k["owner_path"])

    for idx, (start_step, report_step) in enumerate((("8", "10"), ("15", "16"), ("18", "22"))):
        # 11/30: crAPI 계획처럼 화면 점검 목록(scans)이 없는 계획은 설정 단계만 쓴다(점검 시작은 api_start_wait.py) — 없으면 건너뛴다
        if idx >= len(plan.get("scans") or []):
            continue
        scan = plan["scans"][idx]
        if want(start_step):
            with Step(rec, start_step, f"점검 시작({scan['mode']}) — {scan['name']}",
                      "확정 단계 안내(소유자 전용 종류 1개, A→B), 첫 점검이면 리셋 경고 없음, 제외 경로 두 줄") as st:
                fill_new_scan(page, plan, scan, st)
                text = main_text(page)
                st.note("요약: " + re.sub(r"\s+", " ", page.get_by_role("complementary", name="점검 요약").inner_text())[:500])
                st.check("확정 단계 안내에 A→B", plan["declaration"]["owner"] in text and plan["declaration"]["cross"] in text)
                st.check("요약에 '시험 계정으로 로그인해 점검합니다'", "시험 계정으로 로그인해 점검합니다" in text)
                st.check("제외 경로 2개 표시", "직접 넣은 2개" in text)
                if scan["mode"] == "사용자 승인":
                    st.check("'요청마다 사람이 내용을 확인하고 승인한 뒤 보냅니다'", "요청마다 사람이 내용을 확인하고 승인한 뒤 보냅니다" in text)
                rec.shot(f"{start_step}-before-start")
                rec.snapshot(f"{start_step}-before-start")
                flags = getattr(st, "state_flags", {})
                # 사용자 11/21: 외부 모델 설치는 점검 1번뿐이라, 시험 계정 동의·확정 단계 안내·시험 계정 로그인 셋이 다
                # 확인될 때만 시작한다(놓치면 그 설치의 1번이 그대로 버려진다). 로컬 모델은 동의 칸이 없다.
                ready = all(ok for label, ok in st.checks if label.startswith(("확정 단계 안내", "요약에 '시험 계정"))) and \
                    (not flags.get("external") or flags.get("consented"))
                if flags.get("external"):
                    st.check("외부 모델: 시험 계정 외부 전송 동의 체크됨", bool(flags.get("consented")))
                if not ready:
                    st.fail("시작 전 확인 실패 — 시작하지 않음(외부 설치 1회를 버리지 않게)")
                    started = False
                else:
                    started = consent_and_start(page, st)
                    if started:
                        page.wait_for_timeout(3000)
                        text_after = main_text(page)
                        if "예산이 소진" in text_after or "아직 시작하지 않은 점검" in text_after:
                            started = False
                            st.note("시작 거절: " + ("예산 소진(409)" if "예산이 소진" in text_after else "초안 상태 그대로"))
                st.check("시작됨(초안이 아니라 실행 중)", started)
                state.setdefault("started_ok", {})[start_step] = bool(started)
                state.setdefault("started", {})[start_step] = now().isoformat()
            if not state.get("started_ok", {}).get(start_step, True):
                continue
            if scan["mode"] == "AI 자동" and want(start_step):
                with Step(rec, f"{start_step}w", "끝날 때까지 기다림(화면 레일)", "진행 중 0건이 된다") as st:
                    st.check("끝남", wait_scan_done(page, rec, st, plan["scan_wait_seconds"], f"scan{idx + 1}"))
                with Step(rec, f"{start_step}c", "진행 중 후보 화면", "후보 줄마다 '검토 필요', 확정처럼 보이지 않음", shot=False) as st:
                    cands = state.get("candidates", {}).get(f"scan{idx + 1}", [])
                    st.note(f"본 후보 줄 {len(cands)}개: " + " / ".join(cands[:5]))
                    st.check("모든 후보 줄에 '검토 필요'", all("검토 필요" in c for c in cands))
                    st.check("후보 줄에 '확정' 없음", not any("확정" in c for c in cands))
            if scan["mode"] == "사용자 승인" and want(start_step) and not START_ONLY:
                with Step(rec, "19-21", "범위 확인·쓰기 승인/거부·확정 생성 30초 뒤 승인(화면)",
                          "고른 경로로 진단 시작, 승인한 요청만 나감·거부 문구, 생성 요청은 10초 지나도 만료 없이 승인 기록") as st:
                    log = drive_approval_scan(page, rec, plan, plan["scan_wait_seconds"])
                    state["approval_log"] = log
                    sel = log.get("selection") or {}
                    st.note(f"범위 선택: {sel.get('picked')} 버튼 {'켜짐' if sel.get('button_enabled') else '꺼짐/못 봄'}")
                    for d_ in log["decisions"]:
                        st.note(f"결정 {d_}")
                    st.check("범위 선택을 보냄", bool(sel.get("button_enabled")))
                    st.check("쓰기 요청 승인 1건 이상", any(d_["action"] == "allow" and not d_.get("create") for d_ in log["decisions"]))
                    st.check("쓰기 요청 거부 1건 이상(거부 문구)", any(d_["action"] == "deny" and d_.get("denied_msg") for d_ in log["decisions"]))
                    st.check("생성 요청을 30초 이상 기다린 뒤 승인", any(d_.get("create") and d_["action"] == "allow" and d_.get("waited_s", 0) >= plan["create_wait_seconds"] for d_ in log["decisions"]))
                    st.check("끝남", "ended_after_s" in log)
        if want(report_step):
            with Step(rec, report_step, "끝난 뒤 보고서·지도의 판정", "book 줄이 '확정 · 봉인 확인됨' 또는 서버 사유 문구('판정 없음' 아님)") as st:
                v = verdict_text(page, scan["name"])
                if v.get("reopened"):
                    st.note("끝난 점검 목록에서 다시 엶")
                if "rail_unfollowed_ended" in v:
                    st.check("레일에 '이어 보지 않는 끝난 점검' 안내(F14b)", "이어 보지 않는 끝난 점검" in v["rail_unfollowed_ended"])
                state.setdefault("verdicts", {})[report_step] = v
                st.note("보고서: " + v["report"][:400])
                st.note("지도: " + v["map"][:300])
                st.check("보고서에 판정 구역", bool(v["report"]))
                st.check("book 판정 보임", "book" in v["report"])
                st.check("'판정 없음' 아님", "판정 없음" not in v["report"])
                rec.shot(f"{report_step}-map")

    if want("19"):
        with Step(rec, "19r", "(이어서) 쓰기 승인/거부·확정 생성 30초 뒤 승인(화면)",
                  "남은 승인 요청 처리, 생성 요청은 10초 지나도 만료 없이 승인 기록, 끝까지") as st:
            prev = state.get("approval_log") or {}
            # 브라우저를 다시 띄우면 '이어 보는 점검' 손잡이가 없다(F14). 고친 판은 진행 화면에 '이어 보지 않는 진행 중 점검'
            # 안내와 '이 점검 열기'가 있다 — 그걸로 연다. 없으면(고치기 전 판) 진행 중 목록에서 연다
            goto(page, "#live", 3000)
            note = page.get_by_role("note", name="이어 보지 않는 진행 중 점검")
            st.check("진행 화면에 이어 보지 않는 진행 중 점검 안내(F14)", note.count() > 0)
            if note.count():
                note.get_by_role("button", name="이 점검 열기").first.click()
                page.wait_for_timeout(3000)
            else:
                goto(page, "#running", 3000)
                row = page.get_by_role("button", name=re.compile(re.escape(plan["scans"][2]["name"])))
                st.note(f"진행 목록에서 다시 열기: {row.count()}개")
                if row.count():
                    row.first.click()
                    page.wait_for_timeout(2500)
            rec.shot("19r-reopen")
            rec.snapshot("19r-reopen")
            log = drive_approval_scan(page, rec, plan, plan["scan_wait_seconds"], resume=prev)
            state["approval_log_resume"] = log
            for d_ in log["decisions"]:
                st.note(f"결정 {d_}")
            for h_ in log.get("held_cells", [])[:6]:
                st.note(f"보류 칸 {h_}")
            st.check("생성 요청을 30초 이상 기다린 뒤 승인", any(d_.get("create") and d_["action"] == "allow" and d_.get("waited_s", 0) >= plan["create_wait_seconds"] for d_ in log["decisions"]))
            st.check("다시 연 점검에서 승인 버튼이 켜짐(F16)", not any(d_.get("result") == "버튼 꺼짐" for d_ in log["decisions"]))
            st.check("끝남", "ended_after_s" in log)

    if want("12"):
        with Step(rec, "12", "같은 대상으로 두 번째 점검 시작 시도", "리셋 확인 경고가 보이고 시작이 거절된다") as st:
            fill_new_scan(page, plan, plan["scans"][1], st)
            text = main_text(page)
            st.check("리셋 확인 경고 보임", "리셋" in text)
            panel = page.get_by_role("complementary", name="점검 요약")
            start = panel.get_by_role("button", name="점검 시작")
            st.note(f"점검 시작 버튼 {'켜짐' if start.count() and start.is_enabled() else '꺼짐/없음'}")
            st.check("시작 못 함(버튼 꺼짐 또는 거절)", not (start.count() and start.is_enabled()))

    for reset_step, confirm_step in (("13", "14"), ("17", "17b")):
        if want(reset_step):
            with Step(rec, reset_step, "대상 리셋(셸 reset-vampi.sh)", "recreated, createdb·가입·로그인 200", shot=False) as st:
                out = subprocess.run([str(I / "reset-vampi.sh")], capture_output=True, text=True, timeout=300)
                st.note(out.stdout.strip()[-300:])
                st.check("종료 0", out.returncode == 0)
        if want(confirm_step):
            with Step(rec, confirm_step, "리셋 확인(화면)", "리셋 확인됨으로 바뀌고 경고가 사라진다") as st:
                goto(page, "#new")
                if page.get_by_role("button", name="새로 입력").count():
                    page.get_by_role("button", name="새로 입력").click()
                    page.wait_for_timeout(1500)
                page.get_by_role("textbox", name="사이트 주소").fill(plan["target_url"])
                page.wait_for_timeout(3500)
                box = page.get_by_role("region", name="대상 리셋 확인")
                st.note("리셋 상자: " + re.sub(r"\s+", " ", box.inner_text())[:300])
                if box.get_by_role("checkbox", name="리셋 진술 동의").count() == 0:
                    st.note("리셋 진술 칸 없음(지난 점검이 새 시험 객체를 남기지 않아 리셋이 필요 없는 상태로 보임)")
                else:
                    box.get_by_role("checkbox", name="리셋 진술 동의").check()
                    box.get_by_role("button", name="리셋 확인").click()
                    page.wait_for_timeout(4000)
                after = re.sub(r"\s+", " ", page.get_by_role("region", name="대상 리셋 확인").inner_text())
                st.note("뒤: " + after[:300])
                st.check("리셋 확인됨", "확인됨" in after or "리셋 확인 완료" in after)


def parse_steps(text: str | None) -> set[str]:
    order = ["1", "2", "3", "4", "5", "6", "7", "8", "10", "12", "13", "14", "15", "16", "17", "17b", "18", "19", "22"]
    if not text:
        return set(order)
    out: set[str] = set()
    for part in text.split(","):
        if "-" in part:
            a, b = part.split("-")
            ia, ib = order.index(a), order.index(b)
            out.update(order[ia:ib + 1])
        else:
            out.add(part)
    return out


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--plan", required=True)
    ap.add_argument("--steps")
    ap.add_argument("--shots")
    ap.add_argument("--headed", action="store_true")
    ap.add_argument("--start-only", action="store_true", help="승인 모드 점검을 시작만 하고 끝낸다(브라우저 재시작 뒤 --steps 19로 이어 하기)")
    a = ap.parse_args()
    global START_ONLY
    START_ONLY = a.start_only
    plan = json.loads(Path(a.plan).read_text(encoding="utf-8"))
    shots = Path(a.shots) if a.shots else R / f"shots-{now():%Y%m%dt%H%M%Sz}"
    shots.mkdir(mode=0o700, exist_ok=True)
    state_path = shots / "results.json"
    state = json.loads(state_path.read_text(encoding="utf-8")) if state_path.exists() else {"plan": a.plan}
    values = login_values()
    profile = PRIV / "browser-profile"
    with sync_playwright() as p:
        ctx = p.chromium.launch_persistent_context(str(profile), headless=not a.headed, viewport={"width": 1440, "height": 1000},
                                                   locale="ko-KR", timezone_id="Asia/Seoul")
        page = ctx.pages[0] if ctx.pages else ctx.new_page()
        page.set_default_timeout(20000)
        rec = Recorder(page, shots, state)
        # 프로필이 이미 로그인돼 있지 않으면 먼저 로그인한다(단계 1을 고르지 않은 이어 하기).
        goto(page, "")
        if page.get_by_role("textbox", name="비밀번호").count() and "1" not in parse_steps(a.steps):
            page.get_by_role("textbox", name="비밀번호").fill(values["admin"])
            page.get_by_role("button", name="로그인", exact=True).click()
            page.wait_for_timeout(3000)
        wanted = parse_steps(a.steps)
        # 순서표 순서대로 묶음마다 부른다(run_steps 안의 순서는 점검 셋을 먼저 돌므로, 12~14·17은 그 사이에 와야 한다)
        for group in (["1", "2", "3", "4", "5", "6", "7"], ["8", "10"], ["12", "13", "14"], ["15", "16"], ["17", "17b"], ["18", "19", "22"]):
            if wanted & set(group):
                run_steps(page, rec, plan, values, wanted & set(group))
        ctx.close()
    print(f"결과: {shots}/results.md")
    return 0


BASE = "http://127.0.0.1:" + (os.environ.get("JINDO_PRODUCT_PORT") or os.environ.get("PRODUCT_PORT") or "48787")
START_ONLY = False

if __name__ == "__main__":
    sys.exit(main())

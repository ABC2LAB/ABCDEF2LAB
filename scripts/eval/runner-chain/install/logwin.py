"""리허설 서버 로그에서 사용자가 화면으로 오류를 본 시각 앞뒤를 요약한다(로그 원문을 통째로 보지 않는다).

사용: python3 -I -B logwin.py <시각> [앞뒤 초, 기본 90] [--utc] [--grep 정규식] [--dir 로그 폴더]
- 시각은 화면 시각(한국 시간) 기본: `14:05`, `14:05:30`, `2026-11-21 14:05`. --utc면 UTC로 읽는다.
- 출력: 서비스마다 그 구간의 줄 수, 그중 오류 꼴 줄(error·fail·실패·panic·denied·거부·reason·5xx·unknown 등)만 시각순 최대 40줄.
  --grep을 주면 그 정규식에 맞는 줄만 본다(원인을 좁힐 때).
- 줄은 300자에서 자르고, 토큰처럼 보이는 긴 값(24자 넘는 base64·hex 꼴)과 Authorization·Cookie·password 값은 가린다.
- 로그 폴더 기본값: rehearsal/current.env의 LOGD, 없으면 가장 최근 logs-* 폴더.
"""
from __future__ import annotations

import argparse
import datetime as dt
import glob
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import jindo_paths as jp  # noqa: E402
R = jp.STATE
KST = dt.timezone(dt.timedelta(hours=9))
SERVICES = ("api", "preparation", "e2-host")
ERRORISH = re.compile(r"error|fail|실패|panic|denied|거부|reason|unknown|timeout|만료|\b5\d\d\b|invalid|refused|abort", re.I)
SECRETISH = [
    (re.compile(r"(?i)(authorization|cookie|set-cookie|password|passwd|token|api[_-]?key)(\"?\s*[:=]\s*\"?)[^\s\",}]+"), r"\1\2[가림]"),
    (re.compile(r"(?i)bearer\s+[A-Za-z0-9._~+/=-]+"), "Bearer [가림]"),
    (re.compile(r"[A-Za-z0-9_\-+/=]{24,}"), "[긴 값 가림]"),
]
STAMP = re.compile(r"^(?:\S+\s+\|\s+)?(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z)\s?")


def mask(text: str) -> str:
    for pattern, repl in SECRETISH:
        text = pattern.sub(repl, text)
    return text[:300]


def log_dir(given: str | None) -> str:
    if given:
        return given
    try:
        for line in open(os.path.join(R, "current.env"), encoding="utf-8"):
            if line.startswith("LOGD="):
                return line.strip().split("=", 1)[1]
    except OSError:
        pass
    found = sorted(glob.glob(os.path.join(R, "logs-*")))
    if not found:
        sys.exit("로그 폴더가 없음")
    return found[-1]


def parse_when(text: str, utc: bool) -> dt.datetime:
    zone = dt.timezone.utc if utc else KST
    today = dt.datetime.now(zone).date()
    for fmt in ("%Y-%m-%d %H:%M:%S", "%Y-%m-%d %H:%M", "%H:%M:%S", "%H:%M"):
        try:
            value = dt.datetime.strptime(text, fmt)
        except ValueError:
            continue
        if fmt.startswith("%H"):
            value = dt.datetime.combine(today, value.time())
        return value.replace(tzinfo=zone).astimezone(dt.timezone.utc)
    sys.exit(f"시각 모양을 모름: {text}")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("when")
    ap.add_argument("seconds", nargs="?", type=int, default=90)
    ap.add_argument("--utc", action="store_true")
    ap.add_argument("--grep")
    ap.add_argument("--dir")
    a = ap.parse_args()
    center = parse_when(a.when, a.utc)
    lo, hi = center - dt.timedelta(seconds=a.seconds), center + dt.timedelta(seconds=a.seconds)
    pick = re.compile(a.grep) if a.grep else ERRORISH
    directory = log_dir(a.dir)
    print(f"구간 UTC {lo:%H:%M:%S} ~ {hi:%H:%M:%S} (한국 {lo.astimezone(KST):%H:%M:%S} ~ {hi.astimezone(KST):%H:%M:%S}), 로그 {directory}")
    hits = []
    for service in SERVICES:
        path = os.path.join(directory, service + ".log")
        total = 0
        try:
            lines = open(path, encoding="utf-8", errors="replace").read().splitlines()
        except OSError:
            print(f"- {service}: 로그 없음")
            continue
        for line in lines:
            m = STAMP.match(line)
            if not m:
                continue
            at = dt.datetime.fromisoformat(m.group(1).replace("Z", "+00:00"))
            if lo <= at <= hi:
                total += 1
                body = line[m.end():]
                if pick.search(body):
                    hits.append((at, service, body))
        print(f"- {service}: 구간 안 {total}줄")
    hits.sort()
    shown = hits[:40]
    print(f"골라낸 줄 {len(hits)}개(앞 {len(shown)}개):")
    for at, service, body in shown:
        print(f"  {at.astimezone(KST):%H:%M:%S} {service}: {mask(body)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

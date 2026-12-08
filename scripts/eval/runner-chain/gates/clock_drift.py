#!/usr/bin/env python3
"""벽시계가 단조 시계와 얼마나 어긋나는지 잰다(12/8: WSL2 벽시계가 32초마다 ~1.25초 뒤로 가서 탐색 관찰 검사에 걸림).
사용: clock_drift.py <재는 초> <허용 초>   — 어긋남(절댓값)이 허용보다 크면 종료 코드 1."""
import sys
import time

seconds, allowed = float(sys.argv[1]), float(sys.argv[2])
w0, m0 = time.time(), time.monotonic()
worst = 0.0
while time.monotonic() - m0 < seconds:
    time.sleep(1)
    worst = max(worst, abs((time.time() - w0) - (time.monotonic() - m0)))
drift = (time.time() - w0) - (time.monotonic() - m0)
print(f"clock_drift seconds={seconds:.0f} drift={drift:+.3f}s worst={worst:.3f}s allowed={allowed}")
sys.exit(1 if worst > allowed else 0)

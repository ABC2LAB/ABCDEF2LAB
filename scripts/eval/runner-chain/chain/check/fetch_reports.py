"""보고서 HTML(audience=internal)을 받아 <회차 폴더>/report-check/task<N>.html(0600)에. 사용: fetch_reports.py <폴더> <task...>"""
import os, sys, urllib.error, urllib.request
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import followup_run as F
tok = F.token(); O = sys.argv[1]; os.umask(0o077); os.makedirs(f"{O}/report-check", exist_ok=True)
for t in sys.argv[2:]:
    req = urllib.request.Request(f"{F.BASE}/api/report/diagnostic?task={t}&audience=internal&format=html")
    req.add_header("Authorization", "Bearer " + tok)
    try:
        with urllib.request.urlopen(req, timeout=60) as r: b, st = r.read(), r.status
    except urllib.error.HTTPError as e: b, st = e.read(), e.code
    open(f"{O}/report-check/task{t}.html", "wb").write(b); print(t, st, len(b))

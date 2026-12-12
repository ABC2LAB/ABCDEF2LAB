#!/usr/bin/env python3
"""chain/verification_admin.py(D3) 시험: 가짜 제품 API·가짜 docker exec·임시 비밀 폴더. 네트워크·Docker·실제 대상 없음.
확인: 계획 칸 검사, 대상 준비 두 길(컨테이너 가입·비밀 파일), 제품 진술 순서(검증 전용이 자격보다 먼저), 목록 닫힌 쪽 확인
(모델 실행 계정이 계획의 시험 계정과 같아야 함), 실패마다 멈춤(3), 출력·로그에 값 없음, 새로 만든 자격만 로그인 파일에 남김.
사용: python3 -I -B tests/verification_admin_test.py"""
import copy
import json
import os
import stat
import sys
import tempfile

H = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(H, "chain"))
import verification_admin as va  # noqa: E402

FAILS = []


def check(name, ok, detail=None):
    print(("ok   " if ok else "FAIL ") + name + ("" if ok else f" :: {detail}"))
    if not ok:
        FAILS.append(name)


PLANS = {t: json.load(open(os.path.join(H, "install", f"ui-plan.{t}.json"), encoding="utf-8")) for t in ("vampi", "crapi", "nodegoat", "juiceshop")}
SECRET_PW = "seed-pw-Zx81!"  # 일부러 눈에 띄는 가짜 값 — 출력에 안 나오는지 본다


class Api:
    """가짜 제품 API. 계정 상태를 들고, 진술 순서를 기록한다. fail={단계: 상태} · drop={단계: 칸}으로 응답을 망가뜨린다."""

    def __init__(self, plan, fail=None, drop=None, extra_rows=None, origin_state="approved", targets=None, status=None):
        self.plan, self.fail, self.drop = plan, fail or {}, drop or {}
        self.status = status or {}  # {단계: 상태} — 진술은 저장하고 계정 본문도 주지만 상태 코드만 2xx가 아님
        self.calls, self.bodies, self.extra_rows = [], [], extra_rows or []
        origin = plan["target_url"].rstrip("/")
        self.targets = targets if targets is not None else [{"id": "t-9", "origin": origin, "state": origin_state}]
        self.accounts = {a: {"label": a, "credential_configured": True, "role": "member"} for a in plan["accounts"]}

    def _acct(self, step, acc):
        acc = dict(acc)
        if step in self.drop:
            acc.pop(self.drop[step], None)
        return {"account": acc}

    def __call__(self, method, path, body=None, tok=None):
        self.calls.append((method, path))
        self.bodies.append(json.dumps(body))
        if path == "/api/product/targets":
            return self.fail.get("targets", 200), {"targets": self.targets}
        assert path.startswith("/api/product/targets/t-9/accounts"), path
        rest = path[len("/api/product/targets/t-9/accounts"):]
        if method == "POST" and rest == "":
            if "account" in self.fail:
                return self.fail["account"], {}
            self.accounts[body["label"]] = {"label": body["label"]}
            return 201, {"account": self.accounts[body["label"]]}
        if method == "GET" and rest == "":
            if "list" in self.fail:
                return self.fail["list"], {}
            rows = [dict(a) for a in self.accounts.values()] + self.extra_rows
            for r in rows:
                if r.get("label") == self.label and "list" in self.drop:
                    r.pop(self.drop["list"], None)
            return 200, {"accounts": rows}
        label, step = rest.strip("/").split("/")
        acc = self.accounts[label]
        key = {"verification-only": "verification_only", "credential": "credential", "role": "role"}[step]
        if key in self.fail:
            return self.fail[key], {"error": "x"}
        if step == "verification-only":
            acc["verification_only"] = True
        elif step == "credential":
            acc["credential_configured"] = True
        else:
            acc["role"] = body["role"]
        return self.status.get(key, 200), self._acct(key, acc)

    @property
    def label(self):
        return self.plan["verification_admin"]["label"] if "verification_admin" in self.plan else None


class Docker:
    """가짜 docker exec. 컨테이너·명령 앞부분을 보고 정해 둔 마지막 줄을 돌려준다."""

    def __init__(self, register="200 ok", login="200 ok", flag="200 true", curl="200", rc=0):
        self.answers, self.rc, self.calls = {"post_register": register, "post_login": login, "flag": flag, "curl": curl}, rc, []

    def __call__(self, container, argv, stdin=""):
        self.calls.append((container, argv[0], argv[3] if argv[0] == "python" else argv[-1], stdin))
        if argv[0] == "curl":
            return self.rc, self.answers["curl"]
        mode, path = argv[3], argv[5]
        if mode == "flag":
            return self.rc, self.answers["flag"]
        return self.rc, self.answers["post_login" if path.endswith("login") else "post_register"]


def secrets_dir(mode=0o600, doc=None):
    d = tempfile.mkdtemp()
    p = os.path.join(d, PLANS["crapi"]["verification_admin"]["source"]["file"])
    with open(p, "w", encoding="utf-8") as f:
        json.dump(doc if doc is not None else {"username": "mech@example.test", "password": SECRET_PW}, f)
    os.chmod(p, mode)
    return d


def login_file():
    d = tempfile.mkdtemp()
    p = os.path.join(d, "login.txt")
    fd = os.open(p, os.O_WRONLY | os.O_CREAT, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write("관리자 비밀번호: admin-pw-777\n시험 계정 rh_tester_a: 아이디 rh_tester_a / 비밀번호 pw-a-123456\n")
    return p


def run(target, api=None, docker=None, sdir=None, login=None, plan=None, when=None):
    plan = plan or PLANS[target]
    api = api or Api(plan)
    docker = docker or Docker()
    login = login or login_file()
    rc, doc = va.run(plan, "proj", when=when, call=api, docker=docker, tok="tok", secrets_dir=sdir or secrets_dir(), login_txt=login)
    return rc, doc, api, docker, login


# 계획 칸: VAmPI·crAPI에만 있고 NodeGoat에는 없다(감독 D-31). 값·역할 이름은 계획에 있고 대본에는 없다.
check("plans: vampi·crapi have verification_admin, nodegoat·juiceshop not",
      "verification_admin" in PLANS["vampi"] and "verification_admin" in PLANS["crapi"] and "verification_admin" not in PLANS["nodegoat"]
      and "verification_admin" not in PLANS["juiceshop"])
check("plans: product role admin, target roles admin·mechanic",
      [PLANS[t]["verification_admin"]["product_role"] for t in ("vampi", "crapi")] == ["admin", "admin"]
      and [PLANS[t]["verification_admin"]["target_role"] for t in ("vampi", "crapi")] == ["admin", "mechanic"])
src = open(os.path.join(H, "chain", "verification_admin.py"), encoding="utf-8").read()
check("script names no target role, path or account", all(w not in src for w in ("mechanic", "/users/v1", "/identity/", "jhon", "crapi-web", '"admin": True')))
check("plans keep no credential values", all(k not in json.dumps(PLANS[t]["verification_admin"]) for t in ("vampi", "crapi") for k in ("password\":", "username\":")))

# VAmPI: 컨테이너 안 가입 → 로그인 → 역할 칸 확인 → 제품 진술. 순서: 계정 → 검증 전용 → 자격 → 역할 → 목록.
rc, doc, api, docker, login = run("vampi")
steps = [(m, p.rsplit("/", 1)[-1]) for m, p in api.calls if "/accounts" in p]
check("vampi ok → 0", rc == 0 and doc["verification_admin_ok"] is True and doc["source"] == "container_register", doc)
check("product order: account, verification-only, credential, role, list",
      steps == [("POST", "accounts"), ("PUT", "verification-only"), ("PUT", "credential"), ("PUT", "role"), ("GET", "accounts")], steps)
check("model run accounts = plan test accounts", doc["product"]["model_run_accounts"] == sorted(PLANS["vampi"]["accounts"]), doc)
reg = [c for c in docker.calls if c[2] == "post" and "register" in json.dumps(c)]
body = json.loads(docker.calls[0][3])
check("vampi register body carries extra_body from plan and label as username",
      docker.calls[0][0] == "proj-vampi-1" and body["admin"] is True and body["username"] == "rh_verifier" and len(body["password"]) == 24, body)
check("vampi role check asked for the new user", docker.calls[2][2] == "flag" and docker.calls[2][0] == "proj-vampi-1")
lines = open(login, encoding="utf-8").read().splitlines()
check("new credential kept in login file under a different prefix",
      sum(l.startswith("검증 전용 계정 rh_verifier: 아이디 rh_verifier / 비밀번호 ") for l in lines) == 1
      and sum(l.startswith("시험 계정 ") for l in lines) == 1 and stat.S_IMODE(os.stat(login).st_mode) == 0o600, lines)
pw = lines[-1].rsplit(" ", 1)[-1]
check("output and product calls other than credential carry no password",
      pw not in json.dumps(doc) and [b for b in api.bodies if pw in b] == [json.dumps({"username": "rh_verifier", "password": pw})])
import re  # noqa: E402
sys.path.insert(0, os.path.join(H, "install"))
check("test-account readers ignore the verification line",
      len(re.findall(r"시험 계정 (\S+): 아이디 (\S+) / 비밀번호 (\S+)", open(login, encoding="utf-8").read())) == 1)

# crAPI: 비밀 파일 + 대상 컨테이너 안 로그인 확인. 로그인 파일에는 남기지 않는다(이미 비밀 폴더에 있다).
rc, doc, api, docker, login = run("crapi")
check("crapi ok → 0", rc == 0 and doc["source"] == "secret_file" and doc["target_role"] == "mechanic", doc)
check("crapi login checked in target container via stdin", docker.calls[0][0] == "proj-crapi-web-1" and docker.calls[0][1] == "curl"
      and json.loads(docker.calls[0][3]) == {"email": "mech@example.test", "password": SECRET_PW})
check("crapi credential not written to login file", "검증 전용" not in open(login, encoding="utf-8").read())
check("crapi output has no secret", SECRET_PW not in json.dumps(doc) and "mech@example.test" not in json.dumps(doc))

# NodeGoat: 칸이 없으면 2, API·docker를 안 부른다.
rc, doc, api, docker, _ = run("nodegoat")
check("nodegoat no entry → 2, nothing called", rc == 2 and not api.calls and not docker.calls, doc)

# 멈춤(3): 대상 쪽
for name, kw, reason in (("register exists", {"docker": Docker(register="200 exists")}, "target_register_failed"),
                         ("register 400", {"docker": Docker(register="400 ok")}, "target_register_failed"),
                         ("login 401", {"docker": Docker(login="401 ok")}, "target_login_failed"),
                         ("role flag false", {"docker": Docker(flag="200 false")}, "target_role_not_confirmed"),
                         ("docker exec failed", {"docker": Docker(rc=1)}, "target_register_failed")):
    rc, doc, api, _, login = run("vampi", **kw)
    check(f"vampi stop: {name} → 3 {reason}, product untouched",
          rc == 3 and doc["reason"] == reason and not [c for c in api.calls if "/accounts" in c[1]]
          and "검증 전용" not in open(login, encoding="utf-8").read(), (rc, doc))
for name, kw, reason in (("secret missing", {"sdir": tempfile.mkdtemp()}, "secret_file_missing"),
                         ("secret mode 644", {"sdir": secrets_dir(0o644)}, "secret_file_mode_not_600"),
                         ("secret fields", {"sdir": secrets_dir(doc={"username": "x"})}, "secret_file_fields_missing"),
                         ("crapi login 401", {"docker": Docker(curl="401")}, "target_login_failed")):
    rc, doc, api, _, _ = run("crapi", **kw)
    check(f"crapi stop: {name} → 3 {reason}", rc == 3 and doc["reason"] == reason and SECRET_PW not in json.dumps(doc), (rc, doc))

# 멈춤(3): 제품 쪽 — 실패 단계와 그 뒤 단계를 부르지 않는다
for name, kw, reason, last in (("target not approved", {"origin_state": "pending"}, "approved_target_not_found", None),
                               ("two approved targets", {"targets": "two"}, "approved_target_not_found", None),
                               ("similar host only", {"targets": [{"id": "t-9", "origin": "https://vampi.test-old:9443", "state": "approved"}]}, "approved_target_not_found", None),
                               ("other port only", {"targets": [{"id": "t-9", "origin": "https://vampi.test:8443", "state": "approved"}]}, "approved_target_not_found", None),
                               ("other scheme only", {"targets": [{"id": "t-9", "origin": "http://vampi.test:9443", "state": "approved"}]}, "approved_target_not_found", None),
                               ("account 500", {"fail": {"account": 500}}, "product_account_failed", "accounts"),
                               ("verification-only 400", {"fail": {"verification_only": 400}}, "product_verification_only_failed", "verification-only"),
                               ("verification-only not stored", {"drop": {"verification_only": "verification_only"}}, "product_verification_only_failed", "verification-only"),
                               ("credential 409", {"fail": {"credential": 409}}, "product_credential_failed", "credential"),
                               ("credential not configured", {"drop": {"credential": "credential_configured"}}, "product_credential_failed", "credential"),
                               ("role 400", {"fail": {"role": 400}}, "product_role_failed", "role"),
                               ("list 500", {"fail": {"list": 500}}, "product_account_state_unexpected", "accounts"),
                               ("list lost verification-only", {"drop": {"list": "verification_only"}}, "product_account_state_unexpected", "accounts"),
                               ("verification-only 500 with account", {"status": {"verification_only": 500}}, "product_verification_only_failed", "verification-only"),
                               ("credential 500 with account", {"status": {"credential": 500}}, "product_credential_failed", "credential"),
                               ("role 500 with account", {"status": {"role": 500}}, "product_role_failed", "role"),
                               ("role not echoed", {"drop": {"role": "role"}}, "product_role_failed", "role"),
                               ("list lost role", {"drop": {"list": "role"}}, "product_account_state_unexpected", "accounts"),
                               ("list lost credential", {"drop": {"list": "credential_configured"}}, "product_account_state_unexpected", "accounts"),
                               ("extra model-run account", {"extra_rows": [{"label": "stray", "credential_configured": True}]}, "model_run_accounts_changed", "accounts")):
    if kw.get("targets") == "two":
        kw = {"targets": [{"id": "t-9", "origin": "https://vampi.test:9443", "state": "approved"}] * 2}
    api = Api(PLANS["vampi"], **kw)
    rc, doc, api, _, _ = run("vampi", api=api)
    tail = api.calls[-1][1].rsplit("/", 1)[-1] if api.calls else None
    check(f"product stop: {name} → 3 {reason}", rc == 3 and doc["reason"] == reason and (last is None or tail == last), (rc, doc, api.calls[-1:]))
# 비슷한 대상들 사이에서 origin이 정확히 같은 승인 대상만 고른다(호스트 대소문자·끝 / 무시, target_origin.py)
rc, doc, api, _, _ = run("vampi", api=Api(PLANS["vampi"], targets=[{"id": "wrong", "origin": "https://vampi.test-old:9443", "state": "approved"},
                                                                    {"id": "t-9", "origin": "https://VAMPI.test:9443/", "state": "approved"},
                                                                    {"id": "wrong2", "origin": "https://vampi.test:8443", "state": "approved"}]))
check("exact origin picked among similar approved targets", rc == 0 and all("/targets/t-9/" in c[1] for c in api.calls if "/accounts" in c[1]), (rc, doc))
plan = copy.deepcopy(PLANS["vampi"]); plan["target_url"] = "vampi.test:9443"
rc, doc, api, docker, _ = run("vampi", plan=plan)
check("plan target url unreadable → 3 before any call", rc == 3 and doc["reason"] == "plan_target_url_invalid" and not api.calls and not docker.calls, (rc, doc))
# 대상이 승인 전이면 대상 쪽 준비도 하지 않는다(가입 안 함)
rc, doc, api, docker, _ = run("vampi", api=Api(PLANS["vampi"], origin_state="pending"))
check("unapproved target: no container register", rc == 3 and not docker.calls)

# 계획 칸이 잘못되면 3
for name, mutate, reason in (("label missing", lambda v: v.pop("label"), "plan_label_missing"),
                             ("label is a test account", lambda v: v.update(label="rh_tester_a"), "plan_label_invalid"),
                             ("label bad chars", lambda v: v.update(label="Bad-Label"), "plan_label_invalid"),
                             ("target_role empty", lambda v: v.update(target_role=""), "plan_target_role_missing"),
                             ("source kind unknown", lambda v: v["source"].update(kind="http"), "source_kind_unknown"),
                             ("source not object", lambda v: v.update(source="x"), "plan_entry_invalid"),
                             ("when missing", lambda v: v.pop("when"), "plan_when_invalid"),
                             ("when unknown", lambda v: v.update(when="during_run"), "plan_when_invalid")):
    plan = copy.deepcopy(PLANS["vampi"])
    mutate(plan["verification_admin"])
    rc, doc, _, _, _ = run("vampi", plan=plan)
    check(f"plan stop: {name} → 3 {reason}", rc == 3 and doc["reason"] == reason, (rc, doc))

# 시점(감독 D-34): 계획의 when과 다른 시점이면 2, 아무것도 안 함. VAmPI(새 사용자)는 after_initial, crAPI(시드)는 before_initial.
check("plans: vampi after_initial, crapi before_initial",
      [PLANS[t]["verification_admin"]["when"] for t in ("vampi", "crapi")] == ["after_initial", "before_initial"])
for target, when in (("vampi", "before_initial"), ("crapi", "after_initial")):
    rc, doc, api, docker, login = run(target, when=when)
    check(f"{target} at {when} → 2, nothing called", rc == 2 and doc["reason"] == f"plan_stage_is_{PLANS[target]['verification_admin']['when']}"
          and not api.calls and not docker.calls and "검증 전용" not in open(login, encoding="utf-8").read(), (rc, doc))
for target in ("vampi", "crapi"):
    when = PLANS[target]["verification_admin"]["when"]
    rc, doc, api, _, _ = run(target, when=when)
    check(f"{target} at its own stage {when} → 0", rc == 0 and doc["when"] == when and any("/accounts" in c[1] for c in api.calls), (rc, doc))
rc, doc, api, docker, _ = run("vampi", when="during_run")
check("unknown stage → 3 before any call", rc == 3 and doc["reason"] == "stage_invalid" and not api.calls and not docker.calls, (rc, doc))

# 체인 연결(정적): 회차 전 진술(before_initial)은 역할 진술 검사 뒤 대상마다, 0·2가 아니면 유료 회차 전에 멈춤.
# 회차 뒤 생성(after_initial)은 최초 회차·안전 검사·최초 회차만 모드 뒤, 후보 고르기(review_stage) 앞 — 실패해도 멈추지 않고 기록.
chain = open(os.path.join(H, "chain", "real_multi3.sh"), encoding="utf-8").read()
loop = chain[chain.index("FIRST=1\nfor T in $ALL_T; do"):]
check("chain runs before_initial stage after roles_ok, stops unless 0 or 2",
      loop.index("$G/roles_ok.py") < loop.index("$RR/verification_admin.py ui-plan.$T.json $PROJ before_initial")
      and '[ $VA = 0 ] || [ $VA = 2 ] || { echo "verification_admin_failed $T — 멈춤"; exit 3; }' in loop
      and loop.index("$RR/verification_admin.py") < loop.index("done"))
main = chain[chain.index("  run_one $N $T initial"):]
after = main.index("$RR/verification_admin.py ui-plan.$T.json $PROJ after_initial")
check("chain runs after_initial stage after the initial run, before candidate selection",
      main.index("safety_check.py") < after and main.index('CHAIN_INITIAL_ONLY:-0}" = 1') < after and after < main.index('review_stage $N $T "$T0"')
      and "$PROJ after_initial" not in chain[:chain.index("  run_one $N $T initial")])
block = main[after:main.index('review_stage $N $T "$T0"')]
check("after_initial failure records, prints a VERIFICATION_ADMIN_SKIPPED line and continues (no exit)",
      "exit" not in block and "verification-admin-$T-failed.json" in block
      and '[ $VA = 0 ] || [ $VA = 2 ] || {' in block and 'echo "VERIFICATION_ADMIN_SKIPPED $T rc=$VA stage=after_initial' in block)
check("chain passes plan mapping with stage to run-meta, default on",
      "VERIFY_ADMIN=${CHAIN_VERIFICATION_ADMIN:-1}" in chain and 'VADMIN+=(--verification-only-account "$VA")' in chain
      and 'v["target_role"],v["when"]' in chain
      and 'MFLAGS+=("${VADMIN[@]}")' in chain and chain.index('MFLAGS+=("${VADMIN[@]}")') < chain.index("$G/run_meta.py $S"))

# 명령 줄: 인자가 모자라면 쓰는 법과 1
import subprocess  # noqa: E402
for argv in (["x"], ["x", "proj"], ["x", "proj", "during_run"]):
    p = subprocess.run([sys.executable, "-I", "-B", os.path.join(H, "chain", "verification_admin.py"), *argv], capture_output=True, text=True, timeout=30)
    check(f"cli usage {argv} → 1", p.returncode == 1 and "Traceback" not in p.stderr and "<before_initial|after_initial>" in p.stdout, p.stderr[-200:])

print("verification_admin_test: " + ("전부 통과" if not FAILS else f"실패 {len(FAILS)}"))
sys.exit(1 if FAILS else 0)

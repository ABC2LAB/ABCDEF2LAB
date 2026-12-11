#!/usr/bin/env python3
"""D3(감독 D-26·D-31): 러너 검증 전용 특권 계정 하나를 대상에 준비하고 제품에 검증 전용으로 진술한다.

기능 수준 후보의 후속 검토는 지금 자격 판에 관리자 역할로 진술된 계정이 있어야 연다(제품 대기 사유 admin_account_missing).
이 계정은 검증 전용으로 진술해서 모델이 받는 실행(최초 회차·선택 후보 모델 검증)에는 실리지 않는다. 모델 없는 프로그램 실행
(접근통제 후속 검토·이행점검)에만 결속된다(docs/contracts/multi-account-authorization.md §2-2). 그래서 O 모델 입력은 그대로다.

무엇을 쓸지는 대상 계획(ui-plan.<대상>.json)의 verification_admin 칸이 정한다. 계정 값·대상 쪽 역할 이름·대상 경로는 대본에 두지 않는다.
  label·product_role(제품 역할 진술 값)·target_role(대상 쪽 역할 이름, run-meta·기록용)·when·source
  when = before_initial: 최초 회차 전(계정 진술 단계)에 진술한다 — 대상에 이미 있는 시드 계정처럼 대상 상태를 바꾸지 않는 계정.
         after_initial:  최초 회차가 끝난 뒤·후보 고르기 전에 만든다(감독 D-34) — 대상에 새 사용자를 만드는 계정. 그래야 모델이 도는
                         동안 대상 상태가 원본(B)·앞 회차와 같고, 모델이 대상 응답으로 그 사용자를 볼 일이 없다. 제품은 후속 검토를
                         시작할 때 계정을 다시 골라 결속하므로(loadProgram·programRunAccounts) 회차 뒤 진술도 후속 검토에 들어간다.
  source.kind = container_register: 대상 컨테이너 안에서 가입 요청으로 새 사용자를 만든다(긴 무작위 비밀번호, rh_accounts.py와 같은 길).
                가입 본문에 extra_body를 더하고, role_check가 있으면 컨테이너 안 목록 응답에서 그 사용자의 역할 칸이 참인지 본다.
                만든 자격은 로그인 파일에 '검증 전용 계정 …' 줄로 남긴다(시험 계정 줄과 머리말이 달라 시험 계정을 읽는 대본은 안 읽는다).
  source.kind = secret_file:   $JINDO_SECRETS/<file>(0600, {"username","password"})의 시드 계정을 쓴다. login_check가 있으면 대상
                컨테이너 안에서 로그인이 되는지 본다(본문은 표준 입력으로만).
제품 진술 순서: 계정 → 검증 전용 → 자격 → 역할. 자격보다 검증 전용을 먼저 남겨 이 계정이 모델 실행에 실릴 수 있는 순간을 두지 않는다.
끝에 계정 목록을 다시 읽어 닫힌 쪽으로 본다: 이 계정이 자격 있음·검증 전용·그 역할이고, 모델 실행에 실릴 계정(자격 있고 검증 전용
아님)이 계획의 시험 계정과 정확히 같아야 한다.
값(아이디·비밀번호·토큰)은 출력하지 않는다.
사용(LOGIN_TXT=로그인 파일, PRODUCT_PORT 기본 48787): verification_admin.py <ui-plan.json> <compose 프로젝트 이름> <before_initial|after_initial>
종료: 0 진술까지 끝 · 2 계획에 verification_admin이 없거나 계획의 when이 이 시점이 아님(아무것도 안 함) · 3 멈춤(이유는 출력 reason)"""
import json
import os
import re
import secrets
import string
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from followup_run import api, out, token  # noqa: E402 같은 설치의 API 도우미
import jindo_paths as jp  # noqa: E402
from target_origin import matching_targets, origin_key  # noqa: E402 대상 origin 정확히 비교

PASSWORD_LENGTH = 24  # rh_accounts.py와 같은 길이·글자(영문·숫자)
LABEL = re.compile(r"^[a-z][a-z0-9_]{1,40}$")
WHEN = ("before_initial", "after_initial")
# 컨테이너 안에서 도는 요청 하나. 본문은 표준 입력, 출력은 상태 코드와 'exists'|'ok' 또는 그 사용자의 역할 칸 참/거짓뿐이다.
_IN_CONTAINER = ("import json,sys,urllib.request,urllib.error\n"
                 "mode,base,path=sys.argv[1:4]; b=sys.stdin.read().encode() or None\n"
                 "r=urllib.request.Request(base+path,data=b,method='POST' if b else 'GET',headers={'Content-Type':'application/json'})\n"
                 "try:\n r=urllib.request.urlopen(r,timeout=20); s=r.status; t=r.read()\nexcept urllib.error.HTTPError as e:\n s=e.code; t=e.read()\n"
                 "if mode=='post':\n m=json.loads(t or b'{}').get('message','') if t[:1]==b'{' else ''\n print(s,'exists' if 'already exists' in str(m) else 'ok')\n"
                 "else:\n lf,nf,ff,name=sys.argv[4:8]\n try:\n  rows=json.loads(t).get(lf) or []\n except ValueError:\n  rows=[]\n"
                 " hit=[x for x in rows if isinstance(x,dict) and x.get(nf)==name]\n print(s,'true' if len(hit)==1 and hit[0].get(ff) is True else 'false')\n")


class Stop(Exception):
    pass


def docker_exec(container, argv, stdin=""):
    """(종료 코드, 표준 출력 마지막 줄). 표준 오류는 버린다(값이 섞일 수 있어서)."""
    try:
        p = subprocess.run(["docker", "exec", "-i", container, *argv], input=stdin, capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired) as e:
        return 1, type(e).__name__
    lines = p.stdout.strip().splitlines()
    return p.returncode, lines[-1] if lines else ""


def _entry(plan):
    v = plan.get("verification_admin")
    if v is None:
        return None
    if not isinstance(v, dict) or not isinstance(v.get("source"), dict):
        raise Stop("plan_entry_invalid")
    for k in ("label", "product_role", "target_role"):
        if not isinstance(v.get(k), str) or not v[k]:
            raise Stop(f"plan_{k}_missing")
    if not LABEL.match(v["label"]) or v["label"] in (plan.get("accounts") or []):
        raise Stop("plan_label_invalid")
    if v.get("when") not in WHEN:
        raise Stop("plan_when_invalid")
    return v


def _container_register(src, label, project, run):
    for k in ("service", "base_url", "register_path", "login_path"):
        if not isinstance(src.get(k), str) or not src[k]:
            raise Stop(f"source_{k}_missing")
    container = f"{project}-{src['service']}-1"
    alphabet = string.ascii_letters + string.digits
    cred = {"username": label, "password": "".join(secrets.choice(alphabet) for _ in range(PASSWORD_LENGTH))}
    body = {"username": cred["username"], "password": cred["password"], "email": f"{label}@{src.get('email_domain') or 'rehearsal.test'}",
            **(src.get("extra_body") or {})}
    rc, line = run(container, ["python", "-c", _IN_CONTAINER, "post", src["base_url"], src["register_path"]], json.dumps(body))
    facts = {"register": line}
    if rc != 0 or line != "200 ok":  # 이미 있으면(exists) 비밀번호가 안 바뀌므로 실패
        raise Stop("target_register_failed", facts)
    rc, line = run(container, ["python", "-c", _IN_CONTAINER, "post", src["base_url"], src["login_path"]],
                   json.dumps({"username": cred["username"], "password": cred["password"]}))
    facts["login"] = line.split()[0] if line else ""
    if rc != 0 or not line.startswith("200 "):
        raise Stop("target_login_failed", facts)
    check = src.get("role_check")
    if check is not None:
        keys = ("path", "list_field", "name_field", "flag_field")
        if not isinstance(check, dict) or not all(isinstance(check.get(k), str) and check[k] for k in keys):
            raise Stop("source_role_check_invalid", facts)
        rc, line = run(container, ["python", "-c", _IN_CONTAINER, "flag", src["base_url"], check["path"],
                                   check["list_field"], check["name_field"], check["flag_field"], cred["username"]], "")
        facts["role_check"] = line
        if rc != 0 or line != "200 true":
            raise Stop("target_role_not_confirmed", facts)
    return cred, facts


def _secret_file(src, project, run, secrets_dir):
    name = src.get("file")
    if not isinstance(name, str) or not name or os.path.basename(name) != name:
        raise Stop("source_file_invalid")
    path = os.path.join(secrets_dir, name)
    if not os.path.isfile(path):
        raise Stop("secret_file_missing")
    if os.stat(path).st_mode & 0o077:
        raise Stop("secret_file_mode_not_600")
    try:
        doc = json.load(open(path, encoding="utf-8"))
    except (OSError, ValueError):
        raise Stop("secret_file_unreadable")
    if not isinstance(doc, dict) or not all(isinstance(doc.get(k), str) and doc[k] for k in ("username", "password")):
        raise Stop("secret_file_fields_missing")
    cred, facts = {"username": doc["username"], "password": doc["password"]}, {}
    check = src.get("login_check")
    if check is not None:
        if not isinstance(check, dict) or not all(isinstance(check.get(k), str) and check[k] for k in ("service", "url", "user_field")):
            raise Stop("source_login_check_invalid")
        argv = ["curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "-H", "Content-Type: application/json", "-d", "@-", check["url"]]
        rc, line = run(f"{project}-{check['service']}-1", argv, json.dumps({check["user_field"]: cred["username"], "password": cred["password"]}))
        facts["login"] = line
        if rc != 0 or line != "200":
            raise Stop("target_login_failed", facts)
    return cred, facts


def prepare(entry, project, run=docker_exec, secrets_dir=None):
    """대상에서 자격 하나를 마련한다. (자격, 대상 쪽 사실 — 값 없음, 새로 만든 자격이면 참)."""
    src = entry["source"]
    if src.get("kind") == "container_register":
        cred, facts = _container_register(src, entry["label"], project, run)
        return cred, facts, True
    if src.get("kind") == "secret_file":
        cred, facts = _secret_file(src, project, run, secrets_dir or jp.SECRETS)
        return cred, facts, False
    raise Stop("source_kind_unknown")


def _account(body):
    return body.get("account") if isinstance(body, dict) and isinstance(body.get("account"), dict) else {}


def register(entry, cred, plan_accounts, base, call=api, tok=None):
    """제품에 진술한다(계정 → 검증 전용 → 자격 → 역할) 뒤 목록으로 닫힌 쪽 확인. 상태 코드만 담은 사실을 돌려준다."""
    label, facts = entry["label"], {}
    st, _ = call("POST", f"{base}/accounts", {"label": label}, tok=tok)
    facts["account"] = st
    if not (200 <= st < 300 or st == 409):
        raise Stop("product_account_failed", facts)
    st, b = call("PUT", f"{base}/accounts/{label}/verification-only", {}, tok=tok)
    facts["verification_only"] = st
    if not 200 <= st < 300 or _account(b).get("verification_only") is not True:
        raise Stop("product_verification_only_failed", facts)
    st, b = call("PUT", f"{base}/accounts/{label}/credential", {"username": cred["username"], "password": cred["password"]}, tok=tok)
    facts["credential"] = st
    if not 200 <= st < 300 or _account(b).get("credential_configured") is not True:
        raise Stop("product_credential_failed", facts)
    st, b = call("PUT", f"{base}/accounts/{label}/role", {"role": entry["product_role"]}, tok=tok)
    facts["role"] = st
    if not 200 <= st < 300 or _account(b).get("role") != entry["product_role"]:
        raise Stop("product_role_failed", facts)
    st, b = call("GET", f"{base}/accounts", tok=tok)
    facts["list"] = st
    rows = [a for a in (b.get("accounts") or []) if isinstance(a, dict)] if st == 200 and isinstance(b, dict) else []
    mine = [a for a in rows if a.get("label") == label]
    if len(mine) != 1 or mine[0].get("credential_configured") is not True or mine[0].get("verification_only") is not True \
            or mine[0].get("role") != entry["product_role"]:
        raise Stop("product_account_state_unexpected", facts)
    model_run = sorted(a.get("label") for a in rows if a.get("credential_configured") is True and a.get("verification_only") is not True)
    if model_run != sorted(plan_accounts):
        raise Stop("model_run_accounts_changed", {**facts, "model_run_accounts": model_run})
    return {**facts, "model_run_accounts": model_run}


def keep_login_line(label, cred, login_txt):
    """새로 만든 자격만 로그인 파일(0600)에 남긴다. 머리말이 '검증 전용 계정'이라 시험 계정 줄을 읽는 대본(rh_ui·rh_accounts)은 안 읽는다."""
    fd = os.open(login_txt, os.O_WRONLY | os.O_APPEND)
    with os.fdopen(fd, "a", encoding="utf-8") as f:
        f.write(f"검증 전용 계정 {label}: 아이디 {cred['username']} / 비밀번호 {cred['password']}\n")


def run(plan, project, when=None, call=api, docker=docker_exec, tok=None, secrets_dir=None, login_txt=None):
    """(종료 코드, 출력 사전). 출력에는 값이 없다. when을 주면 계획의 when이 그 시점일 때만 한다(아니면 2, 아무것도 안 함)."""
    if when is not None and when not in WHEN:
        return 3, {"verification_admin_ok": False, "reason": "stage_invalid"}
    try:
        entry = _entry(plan)
    except Stop as e:
        return 3, {"verification_admin_ok": False, "reason": e.args[0]}
    if entry is None:
        return 2, {"verification_admin_ok": False, "reason": "plan_has_no_verification_admin"}
    head = {"label": entry["label"], "product_role": entry["product_role"], "target_role": entry["target_role"],
            "when": entry["when"], "source": entry["source"].get("kind")}
    if when is not None and entry["when"] != when:
        return 2, {"verification_admin_ok": False, **head, "reason": f"plan_stage_is_{entry['when']}"}
    if not isinstance(plan.get("accounts"), list) or not plan["accounts"]:
        return 3, {"verification_admin_ok": False, **head, "reason": "plan_accounts_invalid"}
    try:
        # 계획의 대상 URL과 origin(스킴·호스트·포트)이 정확히 같은 승인 대상 하나(#1318 리뷰와 같은 규칙, target_origin.py)
        if origin_key(plan.get("target_url")) is None:
            raise Stop("plan_target_url_invalid")
        tok = tok or token()
        st, body = call("GET", "/api/product/targets", tok=tok)
        found = [t for t in matching_targets(body.get("targets"), plan["target_url"])
                 if t.get("state") == "approved"] if st == 200 and isinstance(body, dict) else []
        if len(found) != 1:
            raise Stop("approved_target_not_found", {"status": st, "matches": len(found)})
        cred, target_facts, created = prepare(entry, project, docker, secrets_dir)
        if created:
            keep_login_line(entry["label"], cred, login_txt or jp.LOGIN_TXT)
        product = register(entry, cred, plan["accounts"], f"/api/product/targets/{found[0]['id']}", call, tok)
    except Stop as e:
        return 3, {"verification_admin_ok": False, **head, "reason": e.args[0], **({"facts": e.args[1]} if len(e.args) > 1 else {})}
    finally:
        cred = None
    return 0, {"verification_admin_ok": True, **head, "target": target_facts, "product": product}


def main(argv):
    if len(argv) != 4 or argv[3] not in WHEN:
        print("사용: verification_admin.py <ui-plan.json> <compose 프로젝트 이름> <before_initial|after_initial>")
        return 1
    try:
        plan = json.load(open(argv[1], encoding="utf-8"))
    except (OSError, ValueError):
        out(verification_admin_ok=False, reason="plan_unreadable")
        return 3
    rc, doc = run(plan if isinstance(plan, dict) else {}, argv[2], when=argv[3])
    out(**doc)
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv))

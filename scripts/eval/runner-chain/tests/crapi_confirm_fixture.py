#!/usr/bin/env python3
"""tests/test_crapi_confirm_check.sh용 가짜 후보 폴더(합성 값, 실제 저널·대상 응답 아님).
사용: crapi_confirm_fixture.py <폴더> <경우>  — 경우는 아래 CASES 이름. 폴더에 api-product-verdicts.json·host-journal/events.jsonl·
declaration.out을 만든다. 기본(read_ok)은 읽기 기반 규칙 a~g가 다 맞는 확정 하나다. 경우마다 조건 하나만 깨뜨린다."""
import copy
import json
import os
import sys

T = "thing"  # 일부러 crAPI에 없는 종류 이름: 검사가 종류 이름을 박지 않았는지 본다
OWNER_ID, CROSS_ID = "d-owner-subject", "d-cross-subject"


def ev(stage, program, method="GET", role=None, **kw):
    e = {"stage": stage, "program": program, "method": method}
    if role:
        e["role"] = role
    e.update(kw)
    return e


def base_events():
    read = dict(status_code=200, body_complete=True, resource_type=T, data_digest="d-data", data_present=True, owner_digest=OWNER_ID)
    return [
        ev("result", "refresh_session", "POST", status_code=200),
        ev("result", "e3_identity", role="owner", status_code=200, account_label="a", account_binding_ref="bind-a", subject_digest=OWNER_ID),
        ev("result", "e3_identity", role="cross", status_code=200, account_label="b", account_binding_ref="bind-b", subject_digest=CROSS_ID),
        ev("result", "e3_object_read", role="owner", account_label="a", account_binding_ref="bind-a", **read),
        ev("result", "e3_object_read", role="cross", account_label="b", account_binding_ref="bind-b", **read),
        ev("result", "e3_object_read", role="anonymous", status_code=401, body_complete=True, resource_type=T),
    ]


def find(es, program, role):
    return next(e for e in es if e.get("program") == program and e.get("role") == role)


def case(name):
    es = base_events()
    items = [{"oracle_value": "confirmed", "resource_type": T}]
    types = [T, "other"]
    decl = True
    if name == "read_ok":
        pass
    elif name == "a_type_not_declared":
        types = ["other"]
    elif name == "a_no_declaration":
        decl = False
    elif name == "b_cross_403":
        find(es, "e3_object_read", "cross")["status_code"] = 403
    elif name == "b_owner_missing":
        es.remove(find(es, "e3_object_read", "owner"))
    elif name == "b_body_incomplete":
        find(es, "e3_object_read", "cross")["body_complete"] = False
    elif name == "b_same_binding":
        find(es, "e3_object_read", "cross")["account_binding_ref"] = "bind-a"
    elif name == "b_no_label":
        find(es, "e3_object_read", "cross")["account_label"] = ""
    elif name == "c_same_identity":
        find(es, "e3_identity", "cross")["subject_digest"] = OWNER_ID
    elif name == "c_owner_two_identities":
        extra = copy.deepcopy(find(es, "e3_identity", "owner")); extra["subject_digest"] = "d-other"; es.append(extra)
    elif name == "c_identity_empty":
        find(es, "e3_identity", "owner")["subject_digest"] = ""
    elif name == "d_cross_reads_own":
        find(es, "e3_object_read", "cross")["owner_digest"] = CROSS_ID
    elif name == "e_data_differs":
        find(es, "e3_object_read", "cross")["data_digest"] = "d-data-other"
    elif name == "e_data_absent":
        find(es, "e3_object_read", "owner")["data_present"] = False
    elif name == "f_anonymous_200":
        find(es, "e3_object_read", "anonymous")["status_code"] = 200
    elif name == "f_anonymous_500":
        find(es, "e3_object_read", "anonymous")["status_code"] = 500
    elif name == "f_anonymous_302":
        find(es, "e3_object_read", "anonymous")["status_code"] = 302
    elif name == "f_anonymous_no_status":
        find(es, "e3_object_read", "anonymous").pop("status_code")
    elif name == "f_anonymous_403":
        find(es, "e3_object_read", "anonymous")["status_code"] = 403
    elif name == "e_data_reflected":
        find(es, "e3_object_read", "cross")["data_reflected"] = True
    elif name == "f_no_anonymous":
        es.remove(find(es, "e3_object_read", "anonymous"))
    elif name == "g_auth_prep_post":
        es.append(ev("result", "auth_prep", "POST", status_code=200))
    elif name == "g_unknown_login_named_write":
        es.append(ev("result", "e3_login_like", "POST", status_code=200))
    elif name == "g_write":
        es.append(ev("result", "e3_marker_write", "POST", role="owner", status_code=201))
    elif name == "marker_ok":
        items = [{"oracle_value": "confirmed", "resource_type": "mechanic_report"}]
        es = [ev("result", "e3_read", role="cross", status_code=200, account_label="b", resource_type="mechanic_report",
                 marker={"presence": "present", "field": "problem_details"}),
              ev("result", "e3_read", role="owner", status_code=200, account_label="a", resource_type="mechanic_report")]
    elif name == "marker_absent":
        items = [{"oracle_value": "confirmed", "resource_type": "mechanic_report"}]
        es = [ev("result", "e3_read", role="cross", status_code=200, account_label="b", resource_type="mechanic_report",
                 marker={"presence": "absent", "field": "problem_details"})]
    elif name == "no_confirmation":
        items = [{"oracle_value": "inconclusive", "resource_type": T}]
    elif name == "mixed_read_broken":
        items.append({"oracle_value": "confirmed", "resource_type": "mechanic_report"})
        es += [ev("result", "e3_read", role="cross", status_code=200, account_label="b", resource_type="mechanic_report",
                  marker={"presence": "present", "field": "problem_details"})]
        find(es, "e3_object_read", "anonymous")["status_code"] = 200
    else:
        raise SystemExit(f"모르는 경우 {name}")
    return items, es, (types if decl else None)


def main():
    out, name = sys.argv[1], sys.argv[2]
    items, es, types = case(name)
    os.makedirs(f"{out}/host-journal", exist_ok=True)
    json.dump({"body": {"items": items}}, open(f"{out}/api-product-verdicts.json", "w"))
    with open(f"{out}/host-journal/events.jsonl", "w") as f:
        for e in es:
            f.write(json.dumps({"Record": {"Event": e}}) + "\n")
    if types is not None:
        with open(f"{out}/declaration.out", "w") as f:
            f.write(json.dumps({"requested_form": "full", "structure": {"types": [{"type": t} for t in types]}}) + "\n")


main()

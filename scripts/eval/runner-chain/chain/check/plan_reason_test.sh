#!/bin/bash
# real_multi3(.next).sh의 이행점검 계획 거절 사유 읽기(grep·sed 한 줄)를 가짜 run.out 넷으로 본다. 설치·Docker 없음.
# 사용: plan_reason_test.sh
T=$(mktemp -d); ok=0; bad=0
reason() { grep -o '"step": "plan", "status": 409, "error": "[a-z_]*"' "$1" | tail -1 | sed 's/.*"error": "\([a-z_]*\)"/\1/'; }
check() {  # <이름> <기대 사유> <run.out 내용>
  printf '%s\n' "$3" > $T/run.out; local got; got=$(reason $T/run.out)
  local pass=no; [ "$got" = "$2" ] && pass=yes
  local go=stop; { [ "$got" = original_request_unavailable ] || [ "$got" = class_not_supported ] || [ "$got" = object_id_not_supported ]; } && go=continue
  echo "$1 reason='${got}' expected='$2' match=$pass action=$go"; [ $pass = yes ] && ok=$((ok + 1)) || bad=$((bad + 1))
}
REQ='{"step": "request", "status": 201, "error": null, "state": "requested"}'
check original original_request_unavailable "$REQ
{\"step\": \"plan\", \"status\": 409, \"error\": \"original_request_unavailable\", \"state\": null, \"reason\": null, \"max_requests\": null, \"request_timeout_ms\": null}"
check class class_not_supported "$REQ
{\"step\": \"plan\", \"status\": 409, \"error\": \"class_not_supported\", \"state\": null, \"reason\": null, \"max_requests\": null, \"request_timeout_ms\": null}"
check object_id object_id_not_supported "$REQ
{\"step\": \"plan\", \"status\": 409, \"error\": \"object_id_not_supported\", \"state\": null, \"reason\": null, \"max_requests\": null, \"request_timeout_ms\": null}"
check other scope_changed "$REQ
{\"step\": \"plan\", \"status\": 409, \"error\": \"scope_changed\", \"state\": null, \"reason\": null, \"max_requests\": null, \"request_timeout_ms\": null}"
check no_plan_line "" "$REQ"
rm -rf $T
echo "ok=$ok bad=$bad"; [ $bad = 0 ]

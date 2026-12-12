#!/bin/bash
# 비교 회차 DB 덤프(chain/db_dump.py)와 down.sh 연결 회귀 시험 — 가짜 docker(tests/fake_docker_db.py)와 가짜 DB 도구만 쓴다.
# 본다: PG(DB마다·globals)·Mongo가 회차 폴더 db-dump/에 0700·0600으로 남는지, 크기·sha256 기록, 실패·빈 출력·도구 없음·디스크 모자람·
# 이상한 DB 이름·제품 DB 없음이면 종료 1, 반쯤 쓴 파일 없음, 비밀 값이 덤프 밖(manifest·출력·이 기계 명령 줄)에 안 나옴,
# 이미 성공이면 다시 안 뜸, down.sh는 덤프가 실패하면 내리지 않음. 사용: bash tests/test_db_dump.sh
set -u
H=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
FAIL=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; FAIL=1; }
SECRET="S3cr-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
DATA="Dt-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
mkdir -p "$T/bin" "$T/runs/install"
printf '#!/bin/bash\nexec python3 -I %q "$@"\n' "$H/tests/fake_docker_db.py" > "$T/bin/docker"; chmod 755 "$T/bin/docker"
export PATH="$T/bin:$PATH" JINDO_RUNS=$T/runs JINDO_SECRETS=$T/secrets JINDO_PROJECT=jindo-dumptest \
  FAKE_DB_STATE=$T/state.json FAKE_DOCKER_LOG=$T/docker.log FAKE_TOOL_LOG=$T/tools.log
unset JINDO_DOCKER JINDO_DB_DUMP_MARGIN_BYTES
PGT='"tools": ["psql", "pg_dump", "pg_dumpall"]'
state() {  # state <제품 PG env 덧붙임> <crAPI mongo tools> [제품 PG 서비스 이름]
  # CRAPI_STATE: crAPI postgres·mongo 상태(기본 running) · CRAPI_PG_FIELDS·CRAPI_PG_ENV: crAPI postgres 칸·env 덧붙임
  cat > "$T/state.json" <<EOF
{"containers": [
 {"name": "jindo-dumptest-${3:-postgres}-1", "service": "${3:-postgres}", "image": "postgres:16-bookworm@sha256:5264", ${PGTOOLS:-$PGT},
  "env": {"POSTGRES_USER": "postgres", "FAKE_PG_DBS": "abc2lab postgres", "FAKE_DATA_SECRET": "$DATA"$1}},
 {"name": "jindo-dumptest-postgresdb-1", "service": "postgresdb", "image": "postgres@sha256:c0e9", $PGT, "state": "${CRAPI_STATE:-running}"${CRAPI_PG_FIELDS:-},
  "env": {"POSTGRES_USER": "admin", "POSTGRES_PASSWORD": "$SECRET", "FAKE_PG_DBS": "crapi", "FAKE_DATA_SECRET": "$DATA"${CRAPI_PG_ENV:-}}},
 {"name": "jindo-dumptest-mongodb-1", "service": "mongodb", "image": "mongo@sha256:4be7", "tools": $2, "state": "${CRAPI_STATE:-running}",
  "env": {"MONGO_INITDB_ROOT_USERNAME": "admin", "MONGO_INITDB_ROOT_PASSWORD": "$SECRET", "FAKE_DATA_SECRET": "$DATA"}},
 {"name": "jindo-dumptest-nodegoat-mongo-1", "service": "nodegoat-mongo", "image": "mongo@sha256:4be7", "tools": ["mongodump"], "env": {}},
 {"name": "jindo-dumptest-vampi-1", "service": "vampi", "image": "abc2lab-practice-vampi:x", "tools": ["psql"], "state": "exited", "env": {}}${EXTRA_CONTAINERS:-}
]}
EOF
  rm -f "$T/state.json.down" "$T/state.json.running" "$T/docker.log" "$T/tools.log"
}
newrun() { RUN=$T/runs/chain/compare-$1; rm -rf "$RUN"; mkdir -p "$RUN"; }
dump() { python3 -I "$H/chain/db_dump.py" "$RUN" > "$T/out" 2>&1; echo $?; }
M() { python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))' "$RUN/db-dump/manifest.json" "$1"; }

# 1) 정상: 제품 PG 두 DB + globals, crAPI PG, crAPI mongo(자격 있음), NodeGoat mongo(자격 없음). DB 아닌 컨테이너는 안 건드림
state "" '["mongodump"]'; newrun a
[ "$(dump)" = 0 ] && ok "정상 종료 0" || bad "정상 종료 — $(cat $T/out)"
want="manifest.json mongodb.mongo.archive.gz nodegoat-mongo.mongo.archive.gz postgres.pg-abc2lab.dump postgres.pg-globals.sql postgres.pg-postgres.dump postgresdb.pg-crapi.dump postgresdb.pg-globals.sql"
[ "$(ls "$RUN/db-dump" | LC_ALL=C sort | tr '\n' ' ' | sed 's/ $//')" = "$want" ] && ok "파일 8개(서비스·DB별)" || bad "파일 목록 $(ls $RUN/db-dump)"
[ "$(stat -c %a "$RUN/db-dump")" = 700 ] && [ -z "$(find "$RUN/db-dump" -type f ! -perm 600)" ] && ok "폴더 0700·파일 0600" || bad "권한"
python3 -I -c '
import hashlib,json,os,sys
d=json.load(open(sys.argv[1])); base=os.path.dirname(sys.argv[1])
good=d["ok"] is True and len(d["items"])==7 and all(i["bytes"]==os.path.getsize(os.path.join(base,i["file"])) and
  i["sha256"]==hashlib.sha256(open(os.path.join(base,i["file"]),"rb").read()).hexdigest() for i in d["items"]) and d["total_bytes"]==sum(i["bytes"] for i in d["items"])
sys.exit(0 if good else 1)' "$RUN/db-dump/manifest.json" && ok "manifest 크기·sha256·합계가 파일과 같음" || bad "manifest 크기·sha256"
grep -q '^db_dump ok=true .*postgres/abc2lab:' "$T/out" && ok "출력 한 줄에 서비스/DB:크기" || bad "출력 $(cat $T/out)"
! grep -q '"exec", "jindo-dumptest-vampi-1"' "$T/docker.log" && ok "DB 아닌 컨테이너는 exec 안 함" || bad "vampi exec"
grep -q "$DATA" "$RUN/db-dump/postgres.pg-abc2lab.dump" && grep -q "$DATA" "$RUN/db-dump/mongodb.mongo.archive.gz" && ok "(전제) 덤프 안에는 DB 내용 그대로" || bad "전제: 덤프 내용"
if grep -q -e "$SECRET" -e "$DATA" "$RUN/db-dump/manifest.json" "$T/out" "$T/docker.log"; then bad "비밀·DB 값이 manifest·출력·이 기계 명령 줄에 나옴"; else ok "비밀·DB 값이 덤프 밖(manifest·출력·명령 줄)에 안 나옴"; fi
python3 -I -c '
import json,sys
rows=[json.loads(l) for l in open(sys.argv[1])]
m=[r["args"] for r in rows if r["tool"]=="mongodump"]
withauth=[a for a in m if "-u" in a]; noauth=[a for a in m if "-u" not in a]
ok=len(withauth)==1 and withauth[0][withauth[0].index("-u")+1]=="admin" and withauth[0][withauth[0].index("-p")+1]==sys.argv[2] and len(noauth)==1
ok=ok and all("--no-role-passwords" in r["args"] and "--globals-only" in r["args"] for r in rows if r["tool"]=="pg_dumpall")
ok=ok and sorted(r["args"][r["args"].index("-d")+1] for r in rows if r["tool"]=="pg_dump")==["abc2lab","crapi","postgres"]
sys.exit(0 if ok else 1)' "$T/tools.log" "$SECRET" && ok "자격은 컨테이너 env에서(mongo 루트·자격 없는 mongo 각 하나), globals는 비밀번호 빼고, DB마다 pg_dump" || bad "도구 인자"

# 2) 이미 성공이면 다시 안 뜸
rm -f "$T/docker.log"; r=$(dump)
[ "$r" = 0 ] && grep -q '^db_dump_already' "$T/out" && [ ! -s "$T/docker.log" ] && ok "이미 성공 → docker 안 부르고 0" || bad "다시 뜸 $r"

# 3) DB 하나 pg_dump 실패 → 1, 그 파일 없음·반쯤 쓴 파일 없음, 오류 글은 줄 수만
state ', "FAKE_FAIL_PG_DUMP": "3"' '["mongodump"]'; newrun b
r=$(dump); [ "$r" = 1 ] && [ "$(M 'd["ok"]')" = False ] && ok "pg_dump 실패 → 1·ok false" || bad "pg_dump 실패 $r"
[ ! -e "$RUN/db-dump/postgres.pg-abc2lab.dump" ] && [ -z "$(find "$RUN/db-dump" -name '*.partial')" ] && ok "실패한 덤프·반쯤 쓴 파일 안 남음" || bad "남은 파일"
[ "$(M '[(i["rc"],i["stderr_lines"]) for i in d["items"] if i.get("db")=="abc2lab"][0]')" = "(3, 2)" ] && ! grep -q 'fake pg_dump failed' "$RUN/db-dump/manifest.json" && ok "종료 코드·오류 줄 수만 기록(글 없음)" || bad "실패 기록"
# 3b) 고친 뒤 다시 → 앞선 실패 때 남은 파일(이번엔 없는 컨테이너 것 포함)은 지우고 성공
echo old > "$RUN/db-dump/gone-service.mongo.archive.gz"
state "" '["mongodump"]'; r=$(dump); [ "$r" = 0 ] && [ "$(M 'd["ok"]')" = True ] && [ ! -e "$RUN/db-dump/gone-service.mongo.archive.gz" ] && ok "실패 뒤 다시 → 성공·앞선 남은 파일 지움" || bad "재시도 $r"
# 5b) 제품 PG에 pg_dumpall 없음 → 실패(그 PG는 아무것도 안 뜸)
PGTOOLS='"tools": ["psql", "pg_dump"]' state "" '["mongodump"]'; newrun d2
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i.get("tool") for i in d["items"] if i["service"]=="postgres"][0]')" = pg_dumpall ] && [ ! -e "$RUN/db-dump/postgres.pg-abc2lab.dump" ] && ok "PG 도구 없음 → tool_missing·덤프 없음" || bad "PG 도구 없음 $r"

# 4) 출력 없이 0 → 실패
state ', "FAKE_EMPTY_PG_DUMPALL": "1"' '["mongodump"]'; newrun c
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i["rc"] for i in d["items"] if i["kind"]=="pg_globals" and i["service"]=="postgres"][0]')" = empty_output ] && ok "빈 출력 → 실패(empty_output)" || bad "빈 출력 $r"
# 5) mongodump 없음 → 실패
state "" '[]'; newrun d
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i.get("error") for i in d["items"] if i["service"]=="mongodb"][0]')" = tool_missing ] && ok "mongodump 없음 → tool_missing" || bad "도구 없음 $r"
# 6) 제품 DB(서비스 postgres) 없음 → 실패
state "" '["mongodump"]' otherpg; newrun e
r=$(dump); [ "$r" = 1 ] && [ "$(M 'd["error"]')" = product_postgres_missing ] && ok "제품 DB 없음 → product_postgres_missing" || bad "제품 DB 없음 $r"
# 7) 디스크 모자람 → 덤프 안 뜸
state "" '["mongodump"]'; newrun f
r=$(JINDO_DB_DUMP_MARGIN_BYTES=$((1<<60)) python3 -I "$H/chain/db_dump.py" "$RUN" > "$T/out" 2>&1; echo $?)
[ "$r" = 1 ] && [ "$(M '[i.get("error") for i in d["items"] if i["service"]=="postgres"][0]')" = disk_low ] && [ ! -e "$RUN/db-dump/postgres.pg-abc2lab.dump" ] && ok "디스크 모자람 → disk_low·덤프 없음" || bad "디스크 $r"
# 8) 이상한 DB 이름 → 덤프 안 뜸
state ', "FAKE_PG_DBS": "abc2lab x;touch_pwned"' '["mongodump"]'; newrun g
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i.get("error") for i in d["items"] if i["service"]=="postgres"][0]')" = db_name_unexpected ] && ok "이상한 DB 이름 → db_name_unexpected" || bad "DB 이름 $r"

# 9) down.sh: 표시 있고 덤프 성공 → 내림·표시 지움 / 실패 → 안 내림(종료 3)·표시 남김 / 덤프 없이 내리기 / 표시 없음 → 덤프 안 함
R=$T/runs/install
down() {  # 실제 설치처럼 up.sh가 남기는 current.env(작업 트리 경로)를 두고 down.sh를 부른다(down.sh가 지운다)
  printf "WT=%q\n" "$T/wt" > "$R/current.env"; bash "$H/install/down.sh" > "$T/down.out" 2>&1
}
state "" '["mongodump"]'; newrun h; printf '%s\n' "$RUN" > "$R/dump-pending"
down; r=$?
[ "$r" = 0 ] && [ -e "$T/state.json.down" ] && [ ! -e "$R/dump-pending" ] && [ "$(M 'd["ok"]')" = True ] && ok "down.sh: 덤프 성공 → 내림·표시 지움" || bad "down 성공 경로 $r $(cat $T/down.out)"
grep -n '"exec"\|"compose"' "$T/docker.log" | tail -1 | grep -q compose && ok "down.sh: 덤프가 내리기보다 먼저" || bad "순서"
state "" '[]'; newrun i; printf '%s\n' "$RUN" > "$R/dump-pending"
down; r=$?
[ "$r" = 3 ] && [ ! -e "$T/state.json.down" ] && [ -e "$R/dump-pending" ] && grep -q db_dump_failed "$T/down.out" && ok "down.sh: 덤프 실패 → 안 내림(3)·표시 남김" || bad "down 실패 경로 $r"
JINDO_DOWN_WITHOUT_DUMP=1 down; r=$?
[ "$r" = 0 ] && [ -e "$T/state.json.down" ] && [ ! -e "$R/dump-pending" ] && grep -q db_dump_skipped "$T/down.out" && ok "down.sh: JINDO_DOWN_WITHOUT_DUMP=1이면 덤프 없이 내림" || bad "덤프 없이 내리기 $r"
state "" '["mongodump"]'; rm -f "$R/dump-pending"
down; r=$?
[ "$r" = 0 ] && [ -e "$T/state.json.down" ] && ! grep -q '"exec"' "$T/docker.log" && ok "down.sh: 표시 없으면(흐름 확인용) 덤프 안 함" || bad "표시 없음 $r"
state "" '["mongodump"]'; printf '%s\n' "$T/runs/chain/없는-폴더" > "$R/dump-pending"
down; r=$?
[ "$r" = 3 ] && [ ! -e "$T/state.json.down" ] && ok "down.sh: 표시의 회차 폴더가 없으면 안 내림" || bad "없는 폴더 $r"
rm -f "$R/dump-pending"

# 11) 멈춘 DB(체인이 앞 대상을 dc stop): 켜서 준비 뒤 뜨고 다시 멈춤. DB 아닌 멈춘 컨테이너·실행 중 DB는 켜고 끄지 않음
CRAPI_STATE=exited state "" '["mongodump"]'; newrun j
r=$(dump); [ "$r" = 0 ] && [ -e "$RUN/db-dump/postgresdb.pg-crapi.dump" ] && [ -e "$RUN/db-dump/mongodb.mongo.archive.gz" ] && ok "멈춘 crAPI PG·Mongo도 덤프(종료 0)" || bad "멈춘 DB 덤프 $r $(cat $T/out)"
[ "$(M 'sorted({(i["service"],i.get("was_state"),i.get("restopped")) for i in d["items"] if "was_state" in i})')" = "[('mongodb', 'exited', True), ('postgresdb', 'exited', True)]" ] && ok "manifest에 was_state·restopped(멈췄던 것만)" || bad "was_state $(M '[(i["service"],i.get("was_state")) for i in d["items"]]')"
python3 -I -c '
import json,sys
rows=[json.loads(l) for l in open(sys.argv[1])]
def idx(cmd,n): return [i for i,a in enumerate(rows) if a[:2]==[cmd,n]]
ok=True
for n in ("jindo-dumptest-postgresdb-1","jindo-dumptest-mongodb-1"):
    s,t=idx("start",n),idx("stop",n)
    ex=[i for i,a in enumerate(rows) if a[:2]==["exec",n] and "dump" in a[4]]
    ok=ok and len(s)==1 and len(t)==1 and ex and s[0]<min(ex) and max(ex)<t[0]
ok=ok and not any(a[:1] in (["start"],["stop"]) and a[1] in ("jindo-dumptest-postgres-1","jindo-dumptest-nodegoat-mongo-1","jindo-dumptest-vampi-1") for a in rows)
sys.exit(0 if ok else 1)' "$T/docker.log" && ok "켬 → 덤프 → 멈춤 순서, 실행 중 DB·DB 아닌 컨테이너는 start·stop 안 함" || bad "start·stop 순서"
[ "$(python3 -I -c 'import json,sys;print(sorted(k for k,v in json.load(open(sys.argv[1])).items() if v))' "$T/state.json.running")" = "[]" ] && ok "끝나면 켰던 DB가 다시 멈춤" || bad "다시 안 멈춤"
# 11b) 켜기 실패 → 1·start_failed(그 DB 파일 없음)
CRAPI_STATE=exited CRAPI_PG_FIELDS=', "start_fails": true' state "" '["mongodump"]'; newrun k
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i.get("error") for i in d["items"] if i["service"]=="postgresdb"][0]')" = start_failed ] && [ ! -e "$RUN/db-dump/postgresdb.pg-crapi.dump" ] && ok "켜기 실패 → start_failed·종료 1" || bad "켜기 실패 $r"
# 11c) 준비 안 됨(상한 0초) → 1·not_ready, 그래도 다시 멈춤
CRAPI_STATE=exited CRAPI_PG_ENV=', "FAKE_FAIL_PG_ISREADY": "2"' state "" '["mongodump"]'; newrun l
r=$(JINDO_DB_DUMP_START_WAIT=0 python3 -I "$H/chain/db_dump.py" "$RUN" > "$T/out" 2>&1; echo $?)
[ "$r" = 1 ] && [ "$(M '[(i.get("error"),i.get("restopped")) for i in d["items"] if i["service"]=="postgresdb"][0]')" = "('not_ready', True)" ] && ! grep -q '"exec", "jindo-dumptest-postgresdb-1", "sh", "-c", "psql' "$T/docker.log" && ok "준비 안 됨 → not_ready·덤프 안 함·다시 멈춤" || bad "준비 안 됨 $r"
# 11d) 켠 DB의 덤프가 실패해도 다시 멈춤
CRAPI_STATE=exited CRAPI_PG_ENV=', "FAKE_FAIL_PG_DUMP": "3"' state "" '["mongodump"]'; newrun m
r=$(dump); [ "$r" = 1 ] && grep -q '\["stop", "jindo-dumptest-postgresdb-1"\]' "$T/docker.log" && [ "$(M '[i.get("restopped") for i in d["items"] if i["service"]=="postgresdb" and i.get("db")=="crapi"][0]')" = True ] && ok "덤프 실패해도 켠 DB 다시 멈춤" || bad "실패 뒤 멈춤 $r"
# 11e) 다시 멈추지 못하면 경고 줄(덤프 결과는 그대로)
CRAPI_STATE=exited CRAPI_PG_FIELDS=', "stop_fails": true' state "" '["mongodump"]'; newrun n
r=$(dump); [ "$r" = 0 ] && grep -q '^db_dump_warn .*service=postgresdb' "$T/out" && [ "$(M '[i.get("restopped") for i in d["items"] if i.get("db")=="crapi"][0]')" = False ] && ok "다시 멈추기 실패 → 경고·restopped false" || bad "멈추기 실패 $r"

# 12) SQLite 파일 DB(Juice Shop, 감독 D-62): 멈췄든 실행 중이든 켜지 않고 docker cp로 tar만 받음(켜면 Juice Shop이 DB를 새로 채운다)
JS='"image": "bkimminich/juice-shop:v15.0.0@sha256:fe8c", "tools": [], "files": {"/juice-shop/data/juiceshop.sqlite": "SQLite format 3 '"$DATA"'"}'
for st in exited running; do
  EXTRA_CONTAINERS=",
 {\"name\": \"jindo-dumptest-juiceshop-1\", \"service\": \"juiceshop\", $JS, \"state\": \"$st\", \"env\": {}}" state "" '["mongodump"]'; newrun "o-$st"
  r=$(dump)
  [ "$r" = 0 ] && [ "$(M '[(i["kind"],i["ok"]) for i in d["items"] if i["service"]=="juiceshop"]')" = "[('sqlite', True)]" ] &&
    python3 -I -c 'import sys,tarfile; t=tarfile.open(sys.argv[1]); m=t.getmembers(); sys.exit(0 if [x.name for x in m]==["juiceshop.sqlite"] and sys.argv[2].encode() in t.extractfile(m[0]).read() else 1)' "$RUN/db-dump/juiceshop.sqlite.tar" "$DATA" &&
    [ "$(stat -c %a "$RUN/db-dump/juiceshop.sqlite.tar")" = 600 ] && ok "Juice Shop($st): sqlite tar(파일 하나·0600·내용 그대로)" || bad "Juice Shop($st) $r $(cat $T/out)"
  ! grep -q -e '\["start", "jindo-dumptest-juiceshop-1"\]' -e '\["exec", "jindo-dumptest-juiceshop-1"' "$T/docker.log" && ok "Juice Shop($st): start·exec 안 함" || bad "Juice Shop($st) start·exec"
  ! grep -q "$DATA" "$RUN/db-dump/manifest.json" "$T/out" && ok "Juice Shop($st): DB 내용이 manifest·출력에 안 나옴" || bad "Juice Shop($st) 값 나옴"
done
# 12b) 파일이 없으면(경로 다름) → 1·그 항목 실패·반쯤 쓴 파일 없음
EXTRA_CONTAINERS=',
 {"name": "jindo-dumptest-juiceshop-1", "service": "juiceshop", "image": "bkimminich/juice-shop:v15.0.0", "tools": [], "files": {}, "state": "exited", "env": {}}' state "" '["mongodump"]'; newrun p
r=$(dump); [ "$r" = 1 ] && [ "$(M '[i["ok"] for i in d["items"] if i["service"]=="juiceshop"]')" = "[False]" ] && [ -z "$(find "$RUN/db-dump" -name '*.partial' -o -name 'juiceshop*')" ] && ok "Juice Shop DB 파일 없음 → 1·파일 안 남음" || bad "Juice Shop 파일 없음 $r"

# 10) 체인 자리: 비교 회차만 표시, 준비만 하는 실행(SETUP_ONLY) 뒤·회차 앞
python3 -I -c '
import sys
t=open(sys.argv[1],encoding="utf-8").read()
i=t.find("> $R/dump-pending"); s=t.find("if [ \"$SETUP_ONLY\" = 1 ]"); r=t.find("key_check()")
line=t[t.rfind("\n",0,i)+1:t.find("\n",i)]
sys.exit(0 if 0<s<i<r and line.startswith("[ \"$PURPOSE\" = compare ] &&") else 1)' "$H/chain/real_multi3.sh" && ok "체인: 비교 회차만, 준비 확인 뒤·회차 앞에 표시" || bad "체인 자리"

[ $FAIL = 0 ] && echo "test_db_dump: 전부 통과" || echo "test_db_dump: 실패 있음"
exit $FAIL

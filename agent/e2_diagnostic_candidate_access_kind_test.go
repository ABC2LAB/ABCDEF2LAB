package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// kindReasons는 진단 로그를 닫고 candidate_access_kind_checked 줄의 사유 코드를 남은 순서대로 준다.
func (f *claimFixture) kindReasons() []string {
	f.t.Helper()
	if err := f.log.Close(); err != nil || f.log.Err() != nil || f.log.Incomplete() {
		f.t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, f.log.Err(), f.log.Incomplete())
	}
	raw, err := os.ReadFile(f.log.Path())
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			f.t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event != "candidate_access_kind_checked" {
			continue
		}
		if e.Status != "completed" || e.Stage != "candidate_storage" || e.CallRef == "" || e.Tool != "submit_diagnostic_candidate" {
			f.t.Fatalf("candidate_access_kind_checked 줄: %+v", e)
		}
		out = append(out, strings.TrimPrefix(e.ReasonCode, "candidate_access_kind_"))
	}
	return out
}

// 종류 칸(access_kind, 결정안 docs/access-review-followup-decision.md §2): 닫힌 목록 값만 후보에 남긴다. 칸이 없거나 값이 목록
// 밖이어도 후보는 저장한다(칸 없는 후보). 칸 상태는 처음 저장할 때 한 번 진단 로그에 남긴다.
func TestCandidateAccessKindRecordedWithoutLosingCandidate(t *testing.T) {
	f := newClaimFixture(t)
	const invalidNote = "access_kind was not recorded"
	for i, tc := range []struct {
		vulnClass, extra, want string
		note                   bool
	}{
		// 유형 이름이 한국어여도 칸 값으로 종류가 남는다.
		{"다른 사용자 책 열람", `,"access_kind":"object_level"` + claimFilled, db.CandidateAccessKindObject, false},
		// 유형에 IDOR가 적혀 있어도 칸이 기능 수준·그 밖이면 객체 수준 후보가 아니라서 주장 칸 때문에 붙잡지 않는다.
		{"IDOR/BOLA function", `,"access_kind":"function_level"`, db.CandidateAccessKindFunction, false},
		{"IDOR/BOLA none", `,"access_kind":"none"`, db.CandidateAccessKindNone, false},
		{"sql_injection absent", ``, "", false},
		{"sql_injection null", `,"access_kind":null`, "", false},
		// 목록 밖 값·문자열이 아닌 값: 후보는 저장하고 칸만 남기지 않는다.
		{"sql_injection unknown value", `,"access_kind":"OBJECT"`, "", true},
		{"sql_injection number", `,"access_kind":7`, "", true},
	} {
		isErr, text := f.submit(tc.vulnClass, tc.extra)
		if isErr {
			t.Fatalf("%s: 후보를 저장하지 않음: %s", tc.vulnClass, text)
		}
		if c := f.saved(i + 1); c.AccessKind != tc.want || c.VulnClass != tc.vulnClass {
			t.Fatalf("%s: 저장된 종류 칸 %q, 기대 %q", tc.vulnClass, c.AccessKind, tc.want)
		}
		if strings.Contains(text, invalidNote) != tc.note {
			t.Fatalf("%s: 목록 밖 값 안내가 기대와 다름: %s", tc.vulnClass, text)
		}
	}
	if got := strings.Join(f.kindReasons(), ","); got != "object_level,function_level,none,absent,absent,invalid,invalid" {
		t.Fatalf("진단 로그 사유: %s", got)
	}
}

// 칸이 객체 수준이면 유형 낱말이 없어도 객체 수준 후보다: 요청이 여러 건인 호출에서 주장 자원 칸이 없으면 한 번 붙잡는다. 칸 상태는
// 붙잡을 때가 아니라 저장할 때 한 번만 센다. 같은 후보를 다시 내면 다시 세지 않는다.
func TestCandidateAccessKindObjectLevelHeldForClaim(t *testing.T) {
	f := newClaimFixture(t)
	isErr, text := f.submit("다른 사용자 책 열람", `,"access_kind":"object_level"`)
	if !isErr || len(f.store.candidates) != 0 || !strings.Contains(text, "diagnostic_candidate_claim_needed") {
		t.Fatalf("칸이 객체 수준인 후보를 주장 칸 때문에 붙잡지 않음: isErr=%v n=%d text=%s", isErr, len(f.store.candidates), text)
	}
	if isErr, text := f.submit("다른 사용자 책 열람", `,"access_kind":"object_level"`+claimFilled); isErr {
		t.Fatalf("칸을 채워 다시 낸 후보: %s", text)
	}
	if c := f.saved(1); c.AccessKind != db.CandidateAccessKindObject || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("저장된 후보: 종류 %q 주장 %q", c.AccessKind, c.ClaimedPath)
	}
	// 같은 후보를 또 냈다(중복은 저장소가 거른다 — 이 시험 저장소는 그대로 쌓는다). 칸 상태는 다시 세지 않는다.
	if isErr, text := f.submit("다른 사용자 책 열람", `,"access_kind":"object_level"`+claimFilled); isErr {
		t.Fatalf("같은 후보를 다시 낸 것을 받지 않음: %s", text)
	}
	if got := strings.Join(f.kindReasons(), ","); got != "object_level" {
		t.Fatalf("진단 로그 사유: %s", got)
	}
}

// 붙잡아 둔 후보를 Worker 끝에 저장할 때도 종류 칸을 잃지 않고, 붙잡은 제출의 칸 상태로 센다.
func TestCandidateAccessKindHeldSavedAtWorkerEnd(t *testing.T) {
	f := newClaimFixture(t)
	if isErr, _ := f.submit("다른 사용자 책 열람", `,"access_kind":"object_level"`); !isErr {
		t.Fatal("칸이 객체 수준인 후보를 붙잡지 않음")
	}
	// 유형 낱말로 객체 수준인 후보가 목록 밖 값을 냈다: 칸 없는 후보로 붙잡힌다.
	if isErr, _ := f.submit("IDOR/BOLA invalid kind", `,"access_kind":"sideways"`); !isErr || len(f.store.candidates) != 0 {
		t.Fatal("칸 없는 객체 수준 후보를 붙잡지 않음")
	}
	ended, cancel := context.WithCancel(f.ctx)
	cancel()
	f.state.flushHeldCandidates(ended)
	if len(f.store.candidates) != 2 {
		t.Fatalf("끝에 저장한 후보 %d건, 기대 2건", len(f.store.candidates))
	}
	kinds := map[string]string{}
	for _, c := range f.store.candidates {
		if c.Validate() != nil {
			t.Fatalf("저장된 후보가 유효하지 않음: %+v", c)
		}
		kinds[c.VulnClass] = c.AccessKind
	}
	if kinds["다른 사용자 책 열람"] != db.CandidateAccessKindObject || kinds["IDOR/BOLA invalid kind"] != "" {
		t.Fatalf("끝에 저장한 후보의 종류 칸: %v", kinds)
	}
	got := f.kindReasons()
	if len(got) != 2 || !(got[0] == "object_level" && got[1] == "invalid" || got[0] == "invalid" && got[1] == "object_level") {
		t.Fatalf("진단 로그 사유: %v", got)
	}
}

// 종류 칸은 닫힌 목록이다. 저장 기록 검사가 목록 밖 값을 받지 않는다.
func TestValidCandidateAccessKind(t *testing.T) {
	for _, kind := range db.CandidateAccessKinds() {
		if !db.ValidCandidateAccessKind(kind) {
			t.Errorf("목록 값 %q를 받지 않음", kind)
		}
	}
	for _, kind := range []string{"", "object", "OBJECT_LEVEL", "object_level ", "bola", "ambiguous"} {
		if db.ValidCandidateAccessKind(kind) {
			t.Errorf("목록 밖 값 %q를 받음", kind)
		}
	}
	f := newClaimFixture(t)
	if isErr, text := f.submit("IDOR/BOLA stored", `,"access_kind":"object_level"`+claimFilled); isErr {
		t.Fatal(text)
	}
	c := f.saved(1)
	c.AccessKind = "sideways"
	if c.Validate() == nil {
		t.Fatal("목록 밖 종류 칸이 든 저장 기록을 유효하다고 봄")
	}
}

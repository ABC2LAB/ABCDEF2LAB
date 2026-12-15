//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/responseevidence"
	"github.com/Autumn-27/artex/server"
)

// 후보 정책 확인 상태(계약 access-policy-confirmation §2·§6): 접근통제 후보만 묻고, 원본 관찰의 실제 경로·계정 귀속으로 범위를 만들며,
// 정책이 없을 때만 policy_needed다. 같은 범위의 정책은 다른 후보가 재사용하고(reused), '잘 모르겠어요'는 정책이 아니라 policy_unknown이다.
// 관찰·경로가 없으면 범위를 지어내지 않는다. 어느 상태든 확정 검토 준비는 거짓이다(후속 확정 검토 없음).
func TestCandidateAccessPolicyView(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	sha := strings.Repeat("b", 64)
	runsDir, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: sha}}}
	})
	attempt := strings.Repeat("c", 32)
	row, _ := json.Marshal(server.E2AttemptPatternRow{AttemptID: attempt, ObservedPath: "/api/Orders/5", QueryAbsent: true, DisplayVersion: server.E2AttemptObservedDisplayVersion,
		RequestAuthContext: "cookie", RequestAccountRef: server.CandidateAccountRevision("tester-b", sha)})
	writeState(t, filepath.Join(runsDir, liveJob, "state"), server.E2AttemptPatternsFile, append(row, '\n'))
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}, config: urlPreparationInstallation{RunsDir: runsDir}}
	job := &diagnosisprep.Job{ID: liveJob, TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	original := &candidateverify.StoredObservationV2{Source: candidateverify.SourceV2{CallRef: "call-1",
		Observation: e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", StatusCode: 200, RequestAuthContext: "cookie",
			RequestAccountRef: server.CandidateAccountRevision("tester-b", sha)}}}
	candidate := func(id int64, class string) db.DiagnosticCandidate {
		return db.DiagnosticCandidate{ID: id, VulnClass: class, Name: "주문 조회", CallRef: "call-1", EvidenceDigest: strings.Repeat("d", 64)}
	}

	if v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "sql_injection"), Original: original}); v.Status != accessStatusNotAccessControl || scope != nil {
		t.Fatalf("non access-control candidate asked: %+v", v)
	}
	if v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor")}); v.Status != accessStatusObservation || scope != nil {
		t.Fatalf("scope invented without original observation: %+v", v)
	}
	// 원본 관찰이 없는 까닭이 '다른 계정 객체를 가리킨 요청 없음'이면 그 사유로 보인다(사용자 결정 2026-12-09, crAPI 후보 49).
	// 정책을 묻지 않고 검증 경로도 열지 않는다. 기능 수준 후보와 원본 관찰이 있는 후보에는 붙지 않는다.
	if v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), CrossAccountReferenceAbsent: true}); v.Status != accessStatusNoCrossReference ||
		v.Kind != accessPolicyObject || scope != nil || v.Observation != nil || v.VerificationReady || !containsAll(v.Missing, accessMissingPolicy, accessMissingFollowup) {
		t.Fatalf("다른 계정 참조 없음: %+v", v)
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "bfla"), CrossAccountReferenceAbsent: true}); v.Status != accessStatusObservation {
		t.Fatalf("기능 수준 후보에 다른 계정 참조 없음: %+v", v)
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), Original: original, CrossAccountReferenceAbsent: true}); v.Status != accessStatusNeeded {
		t.Fatalf("원본 관찰이 있는데 다른 계정 참조 없음: %+v", v)
	}
	// 기능 수준 후보의 원본 관찰이 없는 까닭이 '주장 요청 없음'·'주장 요청이 성공하지 않음'이면 그 사유로 보인다(12/9 crAPI 후보
	// 47·106 모양). 정책을 묻지 않고 검증 경로도 열지 않는다. 객체 수준 후보, 원본 관찰이 있는 후보, 모르는 값에는 붙지 않는다.
	for reason, want := range map[string]string{candidateverify.FunctionClaimAbsent: accessStatusFunctionClaimAbsent,
		candidateverify.FunctionClaimUnsuccessful: accessStatusFunctionClaimUnsuccessful, "other": accessStatusObservation} {
		v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "bfla"), FunctionClaimUnavailable: reason})
		if v.Status != want || v.Kind != accessPolicyFunction || scope != nil || v.Observation != nil || v.VerificationReady ||
			!containsAll(v.Missing, accessMissingPolicy, accessMissingFollowup) {
			t.Fatalf("주장 요청 까닭 %q: %+v", reason, v)
		}
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), FunctionClaimUnavailable: candidateverify.FunctionClaimAbsent}); v.Status != accessStatusObservation {
		t.Fatalf("객체 수준 후보에 주장 요청 까닭: %+v", v)
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "bfla"), Original: original, FunctionClaimUnavailable: candidateverify.FunctionClaimUnsuccessful}); v.Status != accessStatusNeeded {
		t.Fatalf("원본 관찰이 있는데 주장 요청 까닭: %+v", v)
	}
	// 그 밖 까닭(작업 73 A3)은 상태를 바꾸지 않고 관찰 없음 상태에 observation_gap으로만 붙는다. 객체·기능 수준 모두, 정한 값만.
	for _, class := range []string{"idor", "bfla"} {
		for _, gap := range []string{candidateverify.PreparationGapCallShared, candidateverify.PreparationGapClaimAbsent,
			candidateverify.PreparationGapResponseFailed, candidateverify.PreparationGapAccountUnattributed, "other"} {
			v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, class), PreparationGap: gap})
			want := gap
			if gap == "other" {
				want = ""
			}
			if v.Status != accessStatusObservation || v.ObservationGap != want || scope != nil || v.Observation != nil || v.VerificationReady ||
				!containsAll(v.Missing, accessMissingPolicy, accessMissingFollowup) {
				t.Fatalf("%s 그 밖 까닭 %q: %+v", class, gap, v)
			}
		}
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), Original: original, PreparationGap: candidateverify.PreparationGapCallShared}); v.Status != accessStatusNeeded || v.ObservationGap != "" {
		t.Fatalf("원본 관찰이 있는데 그 밖 까닭: %+v", v)
	}
	// 후보 도구의 종류 칸이 있으면 그 값이 종류다(결정안 access-review-followup-decision §2): 유형에 두 표기가 함께 있어도 모호가
	// 아니고, 유형 이름이 한국어여도 접근통제 후보이며, 유형이 idor여도 칸이 그 밖이면 접근통제 후보가 아니다.
	withKind := func(class, kind string) server.CandidateAccessObservation {
		c := candidate(1, class)
		c.AccessKind = kind
		return server.CandidateAccessObservation{Candidate: c, Original: original}
	}
	if v, _ := b.candidateAccessView(job, withKind("idor bfla", "")); v.Status != accessStatusAmbiguous {
		t.Fatalf("칸 없는 두 표기 후보가 모호가 아님: %+v", v)
	}
	if v, scope := b.candidateAccessView(job, withKind("idor bfla", "object_level")); v.Kind != accessPolicyObject || v.Status != accessStatusNeeded || scope == nil {
		t.Fatalf("칸이 객체 수준인 두 표기 후보: %+v", v)
	}
	if v, _ := b.candidateAccessView(job, withKind("다른 사용자 주문 열람", "function_level")); v.Kind != accessPolicyFunction || v.Status == accessStatusNotAccessControl {
		t.Fatalf("칸이 기능 수준인 한국어 유형 후보: %+v", v)
	}
	if v, scope := b.candidateAccessView(job, withKind("idor", "none")); v.Status != accessStatusNotAccessControl || scope != nil {
		t.Fatalf("칸이 그 밖인 후보에 정책을 물음: %+v", v)
	}
	// 원본 관찰이 조회(GET)가 아니면 객체·기능 수준 모두 조회 한정 범위 밖이다(#1190, 사용자 결정 2026-12-08). 후속 검토가 조회만
	// 비교해 정책을 답해도 열리지 않으므로 묻지 않고(범위 없음 → 저장도 거절) 검증 경로도 열지 않는다. 관찰은 왜 밖인지 보이게 싣는다.
	write := *original
	write.Source.Observation.Method = "POST"
	for _, class := range []string{"idor", "bfla"} {
		read := server.CandidateAccessObservation{Candidate: candidate(1, class), Original: &write}
		v, scope := b.candidateAccessView(job, read)
		if v.Status != accessStatusOutsideReadScope || v.Kind == "" || scope != nil || v.Policy != nil || v.VerificationReady ||
			v.Observation == nil || v.Observation.Method != "POST" || v.Observation.Path != "/api/Orders/5" ||
			strings.Join(v.Missing, ",") != accessMissingReadOnly || len(v.DataPaths) != 0 {
			t.Fatalf("%s 조회 한정 범위 밖: %+v %+v", class, v, scope)
		}
		w := httptest.NewRecorder()
		if !rejectCandidateAccessPolicyPost(w, read.Candidate.EvidenceDigest, "", read, v, scope) || w.Code != http.StatusConflict ||
			!strings.Contains(w.Body.String(), "access_policy_not_applicable") {
			t.Fatalf("%s 조회 한정 범위 밖 정책 저장이 거절되지 않음: %d %s", class, w.Code, w.Body.String())
		}
	}
	v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), Original: original})
	if v.Status != accessStatusNeeded || v.Kind != accessPolicyObject || scope == nil || *scope != (accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/api/Orders/{id}"}) {
		t.Fatalf("policy needed: %+v %+v", v, scope)
	}
	if o := v.Observation; o == nil || o.Path != "/api/Orders/5" || o.AccountLabel != "tester-b" || o.AccountRole != "member" || o.StatusCode != 200 {
		t.Fatalf("observation: %+v", v.Observation)
	}
	// 객체 수준 후보의 남은 것은 후속 검토 대기 사유다(선언 없음 → 검토 명세 대기, selected-access-review §4-3). 정책 질문은 고른
	// 뒤에만 화면에 보인다(§6). 명세 상태는 운영자 답 필요이고 신원·객체 질문을 낸다.
	if v.VerificationReady || !containsAll(v.Missing, accessMissingPolicy, accessWaitReviewSpec) || containsAll(v.Missing, accessMissingFollowup) ||
		v.ReviewSpec == nil || v.ReviewSpec.Status != reviewSpecStatusNeedsAnswer || len(v.ReviewSpec.Questions) != 2 {
		t.Fatalf("readiness: %+v %+v", v, v.ReviewSpec)
	}
	// 모름 → policy_unknown(질문은 그대로, 확정 근거 아님)
	src := accessPolicySource{TaskID: "9", CandidateID: 1, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	unknown, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: *scope, Choice: "unknown", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(1, "idor"), Original: original}); v.Status != accessStatusUnknown || v.Policy == nil || v.Policy.Reused {
		t.Fatalf("unknown answer: %+v", v)
	}
	if _, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: *scope, Choice: "owner_only", Supersedes: unknown.ID, Source: src}); err != nil {
		t.Fatal(err)
	}
	// 같은 범위의 다른 후보는 질문 없이 재사용한다
	v, _ = b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(2, "bola"), Original: original})
	if v.Status != accessStatusAvailable || v.Policy == nil || !v.Policy.Reused || v.Policy.Structured.ExpectedAccess != "owner_only" {
		t.Fatalf("reuse: %+v", v)
	}
	if containsAll(v.Missing, accessMissingPolicy) || !containsAll(v.Missing, accessWaitReviewSpec) || v.VerificationReady {
		t.Fatalf("missing after owner_only: %+v", v.Missing)
	}
	// 기능 수준 후보는 다른 범위라 질문이 따로 뜨고, 수직 비교(D1) 준비 조건을 따로 본다: 가변 조각 경로는 관찰한 구체 경로 그대로
	// 비교할 수 있지만(R4) 관리자 진술 계정이 없으면 준비되지 않는다(객체 수준 정책·선언을 재사용하지 않는다). 응답 구조 근거가 없으면
	// 데이터 위치 후보가 없다(본문 전체 비교만).
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(3, "bfla"), Original: original}); v.Status != accessStatusNeeded || v.Kind != accessPolicyFunction ||
		v.Policy != nil || v.VerificationReady || containsAll(v.Missing, accessMissingFollowup) || containsAll(v.Missing, accessWaitFunctionPath) ||
		!containsAll(v.Missing, accessMissingPolicy, accessWaitAdminMissing) || len(v.DataPaths) != 0 {
		t.Fatalf("function candidate reused object policy: %+v", v)
	}
	// 원본 응답 구조 근거가 있으면 기능 수준 후보에만 데이터 위치 후보를 낸다(값 없음, 배열 원소·bool 제외). 객체 수준 후보에는 없다.
	withEvidence := *original
	withEvidence.ResponseEvidence = &candidateverify.SelectedResponseEvidence{Evidence: responseevidence.Evidence{State: responseevidence.StateComplete,
		JSON: &responseevidence.JSONStructure{Fields: []responseevidence.JSONField{{Path: "orders", Type: "array"}, {Path: "orders[].total", Type: "number"},
			{Path: "success", Type: "bool"}, {Path: "summary", Type: "object"}}}}}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(3, "bfla"), Original: &withEvidence}); strings.Join(v.DataPaths, ",") != "orders,summary" {
		t.Fatalf("function data paths: %+v", v.DataPaths)
	}
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(2, "bola"), Original: &withEvidence}); len(v.DataPaths) != 0 {
		t.Fatalf("object candidate got data paths: %+v", v.DataPaths)
	}
	// 역할 재확인 필요 계정의 관찰은 역할 사유가 붙는다
	runsDir2, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{{Label: "tester-b", RoleReconfirmRequired: true, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: sha}}}
	})
	writeState(t, filepath.Join(runsDir2, liveJob, "state"), server.E2AttemptPatternsFile, append(row, '\n'))
	b.config.RunsDir = runsDir2
	if v, _ := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(2, "bola"), Original: original}); !v.Observation.RoleReconfirmRequired || !containsAll(v.Missing, accessMissingRole) {
		t.Fatalf("reconfirm account: %+v", v)
	}
	// 실제 경로 기록이 없으면 범위를 만들지 않는다
	b.config.RunsDir = t.TempDir()
	if v, scope := b.candidateAccessView(job, server.CandidateAccessObservation{Candidate: candidate(2, "bola"), Original: original}); v.Status != accessStatusObservation || scope != nil {
		t.Fatalf("scope without exact path: %+v", v)
	}
	for path, want := range map[string]int64{
		"/api/tasks/9/candidates/7/access-policy":  7,
		"/api/tasks/9/candidates/07/access-policy": 0,
		"/api/tasks/9/candidates/7/access-policy/": 0,
		"/api/tasks/9/candidates/7":                0,
	} {
		if got, _ := candidateAccessPolicyRoute(path); got != want {
			t.Errorf("route %s → %d", path, got)
		}
	}
}

func TestCandidateAccessPolicyPostRejectsUnobservedDataPath(t *testing.T) {
	read := server.CandidateAccessObservation{Candidate: db.DiagnosticCandidate{EvidenceDigest: strings.Repeat("a", 64)}}
	scope := &accessPolicyScope{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/admin/report"}
	for _, tc := range []struct {
		name, dataPath string
		observation    *candidateAccessObservationView
		wantStatus     int
		wantReason     string
	}{
		{"observed", "report", &candidateAccessObservationView{dataPaths: []string{"report"}}, http.StatusNoContent, ""},
		{"unobserved", "secret", &candidateAccessObservationView{dataPaths: []string{"report"}}, http.StatusBadRequest, "function_data_path_unobserved"},
		{"no_structure", "report", &candidateAccessObservationView{}, http.StatusBadRequest, "function_data_path_unobserved"},
		{"no_observation", "report", nil, http.StatusBadRequest, "function_data_path_unobserved"},
		{"whole_body", "", &candidateAccessObservationView{}, http.StatusNoContent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := candidateAccessPolicyBody{Observation: tc.observation}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("unexpected method: %s", r.Method)
				}
				if !rejectCandidateAccessPolicyPost(w, read.Candidate.EvidenceDigest, tc.dataPath, read, view, scope) {
					w.WriteHeader(http.StatusNoContent)
				}
			})
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/tasks/9/candidates/7/access-policy", nil))
			if w.Code != tc.wantStatus {
				t.Fatalf("POST status: got %d, want %d", w.Code, tc.wantStatus)
			}
			if tc.wantReason != "" {
				var body map[string]string
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["error"] != tc.wantReason {
					t.Fatalf("POST error: %s (%v)", w.Body.String(), err)
				}
			}
		})
	}
}

func containsAll(list []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, v := range list {
			found = found || v == w
		}
		if !found {
			return false
		}
	}
	return true
}

// 결정안 §1: 원본 관찰의 값 주인 기록은 요청 계정과 같은 원래 회차 결속 계정 판으로만 라벨에 대응한다. 풀리지 않는 판은 빈 라벨로
// 남아 방향을 고르지 않게 하고, 화면 응답에는 싣지 않는다.
func TestCandidateAccessObservationValueOwners(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	shaA, shaB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	runsDir, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "a.json", SHA256: shaA}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: shaB}}}
	})
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}, config: urlPreparationInstallation{RunsDir: runsDir}}
	job := &diagnosisprep.Job{ID: liveJob, TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	unbound := strings.Repeat("e", 64)
	original := &candidateverify.StoredObservationV2{Source: candidateverify.SourceV2{CallRef: "call-1",
		Observation: e2proxy.HTTPObservation{AttemptRef: strings.Repeat("c", 32), Method: "GET", StatusCode: 200, RequestAuthContext: "cookie",
			RequestAccountRef:   server.CandidateAccountRevision("tester-a", shaA),
			URLValueAccountRefs: []string{server.CandidateAccountRevision("tester-b", shaB), unbound}}}}
	view := b.candidateAccessObservation(job, server.CandidateAccessObservation{Original: original})
	if view == nil || view.AccountLabel != "tester-a" || len(view.valueOwners) != 2 || view.valueOwners[0] != "tester-b" || view.valueOwners[1] != "" {
		t.Fatalf("값 주인 기록 대응: %+v", view)
	}
	raw, err := json.Marshal(view)
	if err != nil || strings.Contains(string(raw), "tester-b") || strings.Contains(string(raw), "value") {
		t.Fatalf("화면 응답에 값 주인 기록이 실림: %s %v", raw, err)
	}
	// 같은 기록이라도 판이 다른 회차(다른 자격 판)로 만든 것이면 풀리지 않는다.
	original.Source.Observation.URLValueAccountRefs = []string{server.CandidateAccountRevision("tester-b", strings.Repeat("f", 64))}
	if view := b.candidateAccessObservation(job, server.CandidateAccessObservation{Original: original}); len(view.valueOwners) != 1 || view.valueOwners[0] != "" {
		t.Fatalf("다른 판 값 주인 기록을 풀었음: %+v", view)
	}
}

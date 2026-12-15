package report

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

// 보고서 D4(계약 selected-access-review §6): 접근통제 후보 하나는 분류 하나로, 사용자가 고른 후속 검토의 프로그램 판정은 그 원본 후보
// 항목 하나에만 투영돼 한 번만 센다. HTML·DOCX가 같은 분류·상태·적용 정책 문구를 싣는지, 어긋난 투영을 막는지 본다.

func accessEntry(id, vulnClass string, access DiagnosticAccessClass) DiagnosticEntry {
	evidence := "stored observation " + id
	sum := sha256.Sum256([]byte(evidence))
	return DiagnosticEntry{ID: id, Kind: "candidate", Title: "접근통제 후보 " + id, VulnClass: vulnClass, Outcome: "review",
		Verification: "manual_review_required", Status: "completed", AssessmentStatus: "insufficient",
		AssessmentReason: "selected_verification_required", EvidenceVersion: 1, Evidence: evidence, Digest: hex.EncodeToString(sum[:]),
		Severity: "high", Access: &access}
}

func accessReportFixture() DiagnosticReport {
	now := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	stated := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	confirmed := accessEntry("candidate-1", "idor", DiagnosticAccessClass{Class: AccessClassBOLA, DirectObjectReference: true, Source: AccessClassFromProgram})
	confirmed.Outcome, confirmed.Verification, confirmed.Severity = "confirmed", AccessReviewVerification, "미평가"
	confirmed.AssessmentStatus, confirmed.AssessmentReason = "confirmed", "e3_confirmed"
	confirmed.AccessReview = &DiagnosticAccessReview{FollowupTaskID: 43, PolicyChoice: "owner_only", PolicyOrigin: AccessPolicyOriginOperator,
		PolicyStatedBy: "ARTEX", PolicyStatedAt: stated, Recorded: true,
		ReadDirection: AccessReadDirectionObservation, OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a"}
	confirmed.LatestVerification = &DiagnosticLatestVerification{State: "completed", Verdict: "confirmed", Reason: "e3_confirmed", Method: "e3/v1",
		EvidenceDigest: confirmed.Digest, RequestedAt: now, InitialVerdict: "insufficient", InitialReason: "selected_verification_required"}
	unselected := accessEntry("candidate-2", "bfla", DiagnosticAccessClass{Class: AccessClassBFLA, Source: AccessClassFromCandidate})
	denied := accessEntry("candidate-3", "bfla", DiagnosticAccessClass{Class: AccessClassBFLA, Source: AccessClassFromProgram})
	denied.AssessmentReason = "e3_access_denied"
	denied.AccessReview = &DiagnosticAccessReview{FollowupTaskID: 44, PolicyChoice: "admin_only", PolicyOrigin: AccessPolicyOriginOperator,
		PolicyReadOnly: true, PolicyReused: true, PolicyStatedBy: "ARTEX", PolicyStatedAt: stated, Recorded: true}
	denied.LatestVerification = &DiagnosticLatestVerification{State: "completed", Verdict: "insufficient", Reason: "e3_access_denied", Method: "e3/v1",
		EvidenceDigest: denied.Digest, RequestedAt: now, InitialVerdict: "insufficient", InitialReason: "selected_verification_required"}
	return DiagnosticReport{TaskID: 42, GeneratedAt: now, Run: &DiagnosticRun{VerificationVersion: "selected/llm-v1"},
		Entries: []DiagnosticEntry{confirmed, unselected, denied}}
}

func TestAccessReviewProjectedOnceAndRendered(t *testing.T) {
	in := accessReportFixture()
	prepared, err := PrepareDiagnostic(in)
	if err != nil {
		t.Fatal(err)
	}
	bola := DiagnosticAccessClass{Class: AccessClassBOLA, DirectObjectReference: true}.Label()
	bfla := DiagnosticAccessClass{Class: AccessClassBFLA}.Label()
	if prepared.Confirmed != 1 || prepared.Suspected != 1 || prepared.Inconclusive != 1 || prepared.BySeverity["미평가"] != 1 ||
		len(prepared.AccessClassCounts) != 2 ||
		prepared.AccessClassCounts[0] != (DiagnosticAccessClassCount{Label: bfla, Total: 2}) ||
		prepared.AccessClassCounts[1] != (DiagnosticAccessClassCount{Label: bola, Total: 1, Confirmed: 1}) {
		t.Fatalf("한 발견을 한 번만 세지 않음: confirmed=%d suspected=%d inconclusive=%d counts=%+v", prepared.Confirmed, prepared.Suspected, prepared.Inconclusive, prepared.AccessClassCounts)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"BOLA(객체 수준 권한 위반) · 세부 IDOR(직접 객체 참조) — 재현 검증이 실제로 비교한 종류",
		"확정 · 프로그램(E③)",
		"소유자만 볼 수 있음 · 확인 ARTEX 2026-12-01T09:00:00Z",
		"후속 작업 #43에서 새 실행으로 다시 확인",
		"BFLA(기능 수준 권한 위반 의심) — 최초 후보 표기(미검증)",
		"취약 의심 · 미재현(재현 검증을 고르지 않음)",
		"새 재현 요청 없음(최초 진단의 저장 관찰만 있음)",
		"판단 불가 · 근거 부족",
		"관리자만 사용할 수 있음 · 조회 전용 기능으로 확인 · 이전에 확인한 같은 범위의 정책을 다시 씀",
		"비교한 계정 방향",
		"원본 관찰 방향 · 소유 계정 tester-b(원본 요청 URL 값의 주인) · 교차 계정 tester-a(원본 요청 계정) · 값 주인 기록은 역할 선택에만 쓰고 소유는 대상 응답의 소유자 칸으로 확인",
		"일반 회원 접근이 거부로 관찰됨(취약점 없음 확정은 아님) (e3_access_denied)",
		"접근통제 분류별 집계",
		"의심(재현 검증 전)",
	}
	word := string(readWord(t, doc)["word/document.xml"])
	for _, text := range want {
		if !strings.Contains(string(html), NoMiddleDot(text)) {
			t.Errorf("HTML에 %q 없음", text)
		}
		if !strings.Contains(word, NoMiddleDot(text)) && text != "의심(재현 검증 전)" {
			t.Errorf("DOCX에 %q 없음", text)
		}
	}
	if !strings.Contains(string(html), NoMiddleDot("후보 1건 · 프로그램 확정 1건")) || !strings.Contains(string(html), NoMiddleDot("후보 2건 · 프로그램 확정 0건")) {
		t.Error("HTML 분류 집계 줄이 다름")
	}
}

func TestAccessReviewNegativeRemainsOneCandidate(t *testing.T) {
	in := accessReportFixture()
	e := &in.Entries[0]
	e.Outcome, e.Verification = "negative", "manual_review_required"
	e.AssessmentStatus, e.AssessmentReason = "negative", "e3_allowed"
	e.LatestVerification.Verdict, e.LatestVerification.Reason = "negative", "e3_allowed"
	prepared, err := PrepareDiagnostic(in)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Negative != 1 || prepared.Confirmed != 0 || prepared.AccessClassCounts[1].Confirmed != 0 {
		t.Fatalf("정상 허용 판정이 확정에 섞임: negative=%d confirmed=%d classes=%+v", prepared.Negative, prepared.Confirmed, prepared.AccessClassCounts)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{string(html), string(readWord(t, doc)["word/document.xml"])} {
		if !strings.Contains(output, NoMiddleDot("정책상 허용 · 프로그램(E③)")) || !strings.Contains(output, "최초 자동 검증") {
			t.Fatal("현재·최초 판정 문구 누락")
		}
	}
}

// 원본 근거는 digest 검증 뒤 그대로 보인다. 정확 요청 경로도 가리지 않는다(2026-12-04 팀 지시: 보고서 경로 가림 해제, #1132).
func TestAccessReviewEvidenceShownAfterDigestValidation(t *testing.T) {
	in := accessReportFixture()
	e := &in.Entries[0]
	e.Evidence = `{"tool_output":"saved observation","trusted":{"call":{"observations":[{"endpoint":"/orders/{id}","request_path":"/orders/12","request_path_digest":"synthetic-digest"}]}}}`
	sum := sha256.Sum256([]byte(e.Evidence))
	e.Digest = hex.EncodeToString(sum[:])
	e.LatestVerification.EvidenceDigest = e.Digest
	if _, err := PrepareDiagnostic(in); err != nil {
		t.Fatalf("원본 근거 digest 검증 실패: %v", err)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{string(html), string(readWord(t, doc)["word/document.xml"])} {
		if !strings.Contains(output, "/orders/12") || !strings.Contains(output, "saved observation") {
			t.Fatal("검증된 원본 근거의 정확 경로나 다른 근거가 출력에서 빠짐")
		}
	}
}

func TestAccessReviewProjectionRejectsMismatch(t *testing.T) {
	for name, change := range map[string]func(*DiagnosticReport){
		"확정 투영인데 실행 결속 없음":     func(r *DiagnosticReport) { r.Entries[0].AccessReview = nil },
		"프로그램 분류인데 적용 칸 기록 없음": func(r *DiagnosticReport) { r.Entries[0].AccessReview.Recorded = false },
		"선택 없는 후보에 실행 결속":      func(r *DiagnosticReport) { r.Entries[1].AccessReview = &DiagnosticAccessReview{FollowupTaskID: 9} },
		"BFLA에 IDOR 세부 표시":     func(r *DiagnosticReport) { r.Entries[1].Access.DirectObjectReference = true },
		"모르는 분류":               func(r *DiagnosticReport) { r.Entries[1].Access.Class = "idor" },
		"완료 판정인데 투영 안 함": func(r *DiagnosticReport) {
			e := &r.Entries[0]
			e.Outcome, e.Verification, e.AssessmentStatus, e.AssessmentReason = "review", "manual_review_required", "insufficient", "selected_verification_required"
		},
		"부정 판정을 확정으로 투영": func(r *DiagnosticReport) { r.Entries[0].LatestVerification.Verdict = "negative" },
		"최초 판정 없이 투영":    func(r *DiagnosticReport) { r.Entries[0].LatestVerification.InitialVerdict = "" },
		"사유가 선택 이력과 다름":  func(r *DiagnosticReport) { r.Entries[0].AssessmentReason = "e3_allowed" },
		"실행 중인데 실행 결속 없음": func(r *DiagnosticReport) {
			r.Entries[2].LatestVerification.State, r.Entries[2].AccessReview = "running", nil
		},
		"선택 대기인데 실행 결속 있음": func(r *DiagnosticReport) {
			e := &r.Entries[2]
			e.LatestVerification.State, e.LatestVerification.Verdict, e.LatestVerification.InitialVerdict, e.LatestVerification.InitialReason = "requested", "", "", ""
			e.AssessmentReason = "selected_verification_required"
		},
		"접근통제 분류 없는 e3/v1":   func(r *DiagnosticReport) { r.Entries[2].Access = nil },
		"선언 출처인데 관리자 전용":     func(r *DiagnosticReport) { r.Entries[2].AccessReview.PolicyOrigin = AccessPolicyOriginDeclaration },
		"객체 수준에 조회 전용 진술":    func(r *DiagnosticReport) { r.Entries[0].AccessReview.PolicyReadOnly = true },
		"기능 수준에 조회 전용 진술 없음": func(r *DiagnosticReport) { r.Entries[2].AccessReview.PolicyReadOnly = false },
		"모르는 정책 선택지":         func(r *DiagnosticReport) { r.Entries[0].AccessReview.PolicyChoice = "unknown" },
		"분류와 다른 정책 선택지":      func(r *DiagnosticReport) { r.Entries[0].AccessReview.PolicyChoice = "admin_only" },
		"후속 작업이 자기 자신":       func(r *DiagnosticReport) { r.FollowupOf = &DiagnosticFollowupOrigin{TaskID: r.TaskID, CandidateID: 1} },
		"확정 근거 digest 불일치":   func(r *DiagnosticReport) { r.Entries[0].Evidence = "changed" },
		"프로그램 확정 위험도 과장":     func(r *DiagnosticReport) { r.Entries[0].Severity = "high" },
		"선택형 아닌 회차에 분류":      func(r *DiagnosticReport) { r.Run.VerificationVersion = "passive/v2" },
		// 결정안 §1 비교 방향: 닫힌 값·서로 다른 두 시험 계정 라벨·객체 수준·적용 칸 기록이 있는 실행만.
		"모르는 비교 방향": func(r *DiagnosticReport) { r.Entries[0].AccessReview.ReadDirection = "guess" },
		"방향 라벨 같음":  func(r *DiagnosticReport) { r.Entries[0].AccessReview.CrossAccountLabel = "tester-b" },
		"방향 라벨 빠짐":  func(r *DiagnosticReport) { r.Entries[0].AccessReview.OwnerAccountLabel = "" },
		"방향 라벨 모양":  func(r *DiagnosticReport) { r.Entries[0].AccessReview.OwnerAccountLabel = "Tester<b>" },
		"방향 없이 라벨만": func(r *DiagnosticReport) { r.Entries[0].AccessReview.ReadDirection = "" },
		"기능 수준에 비교 방향": func(r *DiagnosticReport) {
			r.Entries[2].AccessReview.ReadDirection, r.Entries[2].AccessReview.OwnerAccountLabel, r.Entries[2].AccessReview.CrossAccountLabel =
				AccessReadDirectionDeclaration, "tester-a", "tester-b"
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := accessReportFixture()
			change(&in)
			if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
				t.Fatalf("어긋난 접근통제 투영을 받음: %v", err)
			}
		})
	}
}

func TestAccessReviewFollowupReportPointsAtOriginal(t *testing.T) {
	in := DiagnosticReport{TaskID: 43, GeneratedAt: time.Now().UTC(), FollowupOf: &DiagnosticFollowupOrigin{TaskID: 42, CandidateID: 1},
		ProductConfirmed: []DiagnosticProductConfirmation{{VerdictID: "7", ResourceType: ProductFunctionResourceType, EvidenceCalls: 6}}}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	text := "이 작업은 원본 작업 #42 candidate-1의 사용자가 고른 재현 검증입니다."
	if !strings.Contains(string(html), text) || !strings.Contains(string(readWord(t, doc)["word/document.xml"]), text) {
		t.Fatal("후속 작업 보고서가 원본 후보를 가리키지 않음")
	}
	prepared, err := PrepareDiagnostic(in)
	if err != nil || prepared.ByType["제품 접근통제 BFLA(기능 수준 권한 위반)"] != 1 {
		t.Fatalf("기능 수준 판정 행 분류: %+v %v", prepared.ByType, err)
	}
}

// 팀 결정 2026-12-02(B): 현재 판정 근거 시도에 붙는 '그 뒤 재현 검증'(관찰 없는 최근 시도)과 '이전 재현 검증 판정'(앞 결정 시도)을
// HTML·DOCX가 같이 싣고, 결정 규칙과 어긋난 조합은 막는다.
func accessAttemptFixture() DiagnosticReport {
	in := accessReportFixture()
	now := in.Entries[0].LatestVerification.RequestedAt
	in.Entries[0].LatestVerification.AccessRetry = &DiagnosticAccessAttempt{State: "failed", Reason: "reset_confirmation_missing", RequestedAt: now.Add(time.Hour)}
	in.Entries[2].LatestVerification.AccessPrevious = &DiagnosticAccessAttempt{State: "completed", Verdict: "confirmed", Reason: "e3_confirmed",
		RequestedAt: now.Add(-time.Hour), FollowupTaskID: 41}
	return in
}

func TestAccessReviewAttemptsRendered(t *testing.T) {
	in := accessAttemptFixture()
	prepared, err := PrepareDiagnostic(in)
	if err != nil || prepared.Confirmed != 1 {
		t.Fatalf("confirmed=%d err=%v", prepared.Confirmed, err)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	word := string(readWord(t, doc)["word/document.xml"])
	for _, text := range []string{
		"현재 판정 근거 시도",
		"그 뒤 재현 검증 (현재 판정 안 바꿈)",
		"판정 없이 끝남 · reset_confirmation_missing · 요청 2026-12-02 04:00:00 UTC — 비교 조회까지 관찰한 결과가 아니라 현재 판정을 바꾸지 않음",
		"이전 재현 검증 판정",
		"확정 · 프로그램(E③) · 프로그램 확정 단계가 정책상 허용되지 않은 계정의 실제 접근을 확인함 (e3_confirmed) · 요청 2026-12-02 02:00:00 UTC · 후속 작업 #41 — 이후 재현 검증으로 현재 집계에서 제외",
	} {
		if !strings.Contains(string(html), NoMiddleDot(text)) {
			t.Errorf("HTML에 %q 없음", text)
		}
		if !strings.Contains(word, NoMiddleDot(text)) {
			t.Errorf("DOCX에 %q 없음", text)
		}
	}
}

// B 거부 뒤 신원 재확인 실패로 끝난 시도는 관찰 없는 완료로 '그 뒤 재현 검증' 줄에 이유와 함께 실리고 현재 판정을 바꾸지 않는다
// (#1103 리뷰 2026-12-05).
func TestAccessReviewRecheckFailureKeepsVerdict(t *testing.T) {
	for reason, text := range map[string]string{
		"e3_recheck_session_expired": "비교 계정 접근이 거부된 뒤 신원 재확인이 세션 만료로 실패해 거부 원인을 가리지 못함",
		"e3_recheck_unverified":      "비교 계정 접근이 거부된 뒤 신원을 다시 확인하지 못해 거부 원인을 가리지 못함",
	} {
		in := accessAttemptFixture()
		v := in.Entries[0].LatestVerification
		*v.AccessRetry = DiagnosticAccessAttempt{State: "completed", Verdict: "insufficient", Reason: reason,
			RequestedAt: v.RequestedAt.Add(time.Hour), FollowupTaskID: 46}
		prepared, err := PrepareDiagnostic(in)
		if err != nil || prepared.Confirmed != 1 {
			t.Fatalf("%s: confirmed=%d err=%v", reason, prepared.Confirmed, err)
		}
		html, err := DiagnosticHTML(in)
		if err != nil {
			t.Fatal(err)
		}
		want := "끝났지만 대상을 다시 보지 못함 · " + text + " (" + reason + ") · 요청 2026-12-02 04:00:00 UTC · 후속 작업 #46 — 비교 조회까지 관찰한 결과가 아니라 현재 판정을 바꾸지 않음"
		if !strings.Contains(string(html), NoMiddleDot(want)) {
			t.Errorf("%s: HTML에 %q 없음", reason, want)
		}
		// 결정 시도로 이전 칸에 오면 받지 않는다.
		in.Entries[2].LatestVerification.AccessPrevious.Verdict, in.Entries[2].LatestVerification.AccessPrevious.Reason = "insufficient", reason
		if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
			t.Errorf("%s: 비결정 완료를 이전 결정 시도로 받음: %v", reason, err)
		}
	}
}

func TestAccessReviewAttemptsRejectMismatch(t *testing.T) {
	for name, change := range map[string]func(*DiagnosticReport){
		"최근 시도가 결정 시도": func(r *DiagnosticReport) {
			*r.Entries[0].LatestVerification.AccessRetry = DiagnosticAccessAttempt{State: "completed", Verdict: "insufficient", Reason: "e3_access_denied",
				RequestedAt: r.Entries[0].LatestVerification.RequestedAt.Add(time.Hour), FollowupTaskID: 45}
		},
		"최근 시도에 결정 사유만 붙음": func(r *DiagnosticReport) {
			r.Entries[0].LatestVerification.AccessRetry.Reason = "e3_confirmed"
		},
		"현재 판정과 결정 사유가 어긋남": func(r *DiagnosticReport) {
			r.Entries[0].LatestVerification.Reason = "e3_allowed"
			r.Entries[0].AssessmentReason = "e3_allowed"
		},
		"최근 시도가 근거보다 앞섬": func(r *DiagnosticReport) {
			r.Entries[0].LatestVerification.AccessRetry.RequestedAt = r.Entries[0].LatestVerification.RequestedAt.Add(-time.Minute)
		},
		"대기 시도에 후속 작업": func(r *DiagnosticReport) {
			*r.Entries[0].LatestVerification.AccessRetry = DiagnosticAccessAttempt{State: "requested", Reason: "selected_by_user", RequestedAt: r.Entries[0].LatestVerification.RequestedAt, FollowupTaskID: 9}
		},
		"실행 중 시도에 후속 작업 없음": func(r *DiagnosticReport) { r.Entries[0].LatestVerification.AccessRetry.State = "running" },
		"실패 시도에 판정":         func(r *DiagnosticReport) { r.Entries[0].LatestVerification.AccessRetry.Verdict = "insufficient" },
		"이전 시도가 관찰 없음":      func(r *DiagnosticReport) { r.Entries[2].LatestVerification.AccessPrevious.Reason = "e3_not_run" },
		"이전 시도 판정·사유 짝 틀림":  func(r *DiagnosticReport) { r.Entries[2].LatestVerification.AccessPrevious.Verdict = "negative" },
		"이전 시도가 근거보다 뒤": func(r *DiagnosticReport) {
			r.Entries[2].LatestVerification.AccessPrevious.RequestedAt = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		},
		"근거가 결정 시도가 아님": func(r *DiagnosticReport) {
			e := &r.Entries[2]
			e.LatestVerification.State, e.LatestVerification.Verdict, e.LatestVerification.Reason = "failed", "", "execution_failed"
			e.LatestVerification.InitialVerdict, e.LatestVerification.InitialReason = "", ""
			e.AssessmentReason = "selected_verification_required"
		},
		"e3/v1 아닌 검증에 시도 줄": func(r *DiagnosticReport) {
			r.Entries[1].LatestVerification = &DiagnosticLatestVerification{State: "requested", Reason: "selected_by_user", Method: "llm/v1",
				EvidenceDigest: r.Entries[1].Digest, RequestedAt: r.GeneratedAt, AccessRetry: &DiagnosticAccessAttempt{State: "failed", Reason: "x", RequestedAt: r.GeneratedAt}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := accessAttemptFixture()
			change(&in)
			if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
				t.Fatalf("결정 규칙과 어긋난 시도 줄을 받음: %v", err)
			}
		})
	}
}

// 역할을 바꾼 읽기 기반 비교(후보 162): '비교한 계정 방향' 줄은 바꾼 뒤 짝과 바꾼 까닭을 적고, 원본 관찰 방향의 역할 고른 까닭
// (값 주인·요청 계정)은 거꾸로 되므로 적지 않는다. 방향 기록 없이 바꿨다는 값만 있으면 받지 않는다. 문구는 #1249 재상님 확정.
func TestAccessReviewRolesSwappedDirection(t *testing.T) {
	const tail = " · 역할 바꿈(처음 소유로 본 tester-a 응답의 소유자가 tester-b)"
	for direction, start := range map[string]string{AccessReadDirectionDeclaration: "선언 방향", AccessReadDirectionObservation: "원본 관찰 방향"} {
		r := DiagnosticAccessReview{FollowupTaskID: 1, Recorded: true, ReadDirection: direction, OwnerAccountLabel: "tester-b",
			CrossAccountLabel: "tester-a", RolesSwapped: true}
		if got := r.DirectionText(); got != start+" · 소유 계정 tester-b · 교차 계정 tester-a"+tail {
			t.Errorf("%s: %q", direction, got)
		}
		if !r.directionValid(AccessClassBOLA) {
			t.Errorf("%s: 바꾼 기록을 거절", direction)
		}
	}
	if (DiagnosticAccessReview{FollowupTaskID: 1, Recorded: true, RolesSwapped: true}).directionValid(AccessClassBOLA) {
		t.Error("방향 기록 없는 바꿈을 받음")
	}
	if got := (DiagnosticAccessReview{ReadDirection: "guess", OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a", RolesSwapped: true}).DirectionText(); got != "" {
		t.Errorf("모르는 방향인데 문구: %q", got)
	}
	in := accessReportFixture()
	for i := range in.Entries {
		if r := in.Entries[i].AccessReview; r != nil && r.ReadDirection != "" {
			r.RolesSwapped = true
		}
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), NoMiddleDot("원본 관찰 방향 · 소유 계정 tester-b · 교차 계정 tester-a"+tail)) ||
		strings.Contains(string(html), "원본 요청 URL 값의 주인") {
		t.Error("보고서가 바꾼 방향을 그리지 않음")
	}
}

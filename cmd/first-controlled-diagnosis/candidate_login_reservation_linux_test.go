package main

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

// reservationFixture는 두 계정(tester-a·tester-b)이 같은 방법을 verified로 가진 대상이다.
type reservationFixture struct {
	// actions는 고정 준비(검증 줄) 뒤에 쓴 계정 저널 action이다.
	actions    *[]string
	r          *productTargetRegistry
	root       string
	rec        productTargetRecord
	method     learnedlogin.Method
	since      time.Time
	generation uint64
}

func newReservationFixture(t *testing.T) reservationFixture {
	t.Helper()
	r, root, rec := learnedAccountTarget(t)
	f := reservationFixture{r: r, root: root, rec: rec, method: learnedMethod("/login"), since: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC), generation: 1}
	for _, label := range []string{"tester-a", "tester-b"} {
		storeLearned(t, r, rec, label, learnedlogin.Learned{Method: f.method, Source: learnedlogin.Source{RunRef: "run-learned", AttemptRef: "diagnosis-1", At: f.since}})
		verifyStored(t, r, rec, label, f.method, "confirmation-1", f.since.Add(time.Hour))
	}
	f.actions = &[]string{}
	r.accountJournal = recordingJournal{productContactJournal: r.accountJournal, actions: f.actions}
	return f
}

func (f reservationFixture) gate(label, holder string) (string, string) {
	return f.r.candidateLoginGate(f.rec.Target.ID, label, f.method.Digest(), f.rec.Target.Revision, credentialOf(f.r, f.rec.Target.ID, label), f.since, f.generation, holder)
}

func (f reservationFixture) reserve(t *testing.T, label, ref string) string {
	t.Helper()
	verified, reason := f.gate(label, "")
	if reason != "" {
		return reason
	}
	return f.r.reserveCandidateLogin(f.rec.Target.ID, label, f.method.Digest(), f.rec.Target.Revision, credentialOf(f.r, f.rec.Target.ID, label), f.since, f.generation,
		verified, ref)
}

// recordingJournal은 계정 저널에 쓴 줄의 action을 모은다(쓰기는 그대로 보호 저널로 간다).
type recordingJournal struct {
	productContactJournal
	actions *[]string
}

func (j recordingJournal) Append(raw json.RawMessage) error {
	if err := j.productContactJournal.Append(raw); err != nil {
		return err
	}
	var e struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &e) == nil {
		*j.actions = append(*j.actions, e.Action)
	}
	return nil
}

func countAction(actions []string, action string) int {
	n := 0
	for _, a := range actions {
		if a == action {
			n++
		}
	}
	return n
}

// ST09·ST14·G08: 같은 대상·계정의 선택 로그인은 한 번에 하나다. 다른 계정은 따로 돈다. 예약을 잡은 실행만 송신 직전 확인을 통과한다.
func TestCandidateLoginReservationOnePerAccount(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatalf("첫 예약: %s", reason)
	}
	if reason := f.reserve(t, "tester-a", "candidate-2"); reason != candidateReasonInProgress {
		t.Fatalf("같은 계정 두 번째 예약: %q", reason)
	}
	if _, reason := f.gate("tester-a", ""); reason != candidateReasonInProgress {
		t.Fatalf("진행 중 계획·실행 전 확인: %q", reason)
	}
	if _, reason := f.gate("tester-a", "candidate-2"); reason != candidateReasonInProgress {
		t.Fatalf("다른 실행의 송신 직전 확인: %q", reason)
	}
	if ref, reason := f.gate("tester-a", "candidate-1"); reason != "" || len(ref) != 64 {
		t.Fatalf("예약한 실행의 송신 직전 확인: %q", reason)
	}
	if reason := f.reserve(t, "tester-b", "candidate-3"); reason != "" {
		t.Fatalf("다른 계정 예약: %s", reason)
	}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", candidateLoginFinishedAuthenticated, ""); err != nil {
		t.Fatal(err)
	}
	if _, reason := f.gate("tester-a", "candidate-1"); reason != candidateReasonUnverified {
		t.Fatalf("닫은 예약으로 계속 송신: %q", reason)
	}
	if reason := f.reserve(t, "tester-a", "candidate-4"); reason != "" {
		t.Fatalf("앞 실행이 끝난 뒤 예약: %s", reason)
	}
}

// ST04~ST06·G04·G05: 미전송이면 verified를 유지하고, 실패·결과 불명이면 현재 유효성만 해제한다(과거 verified 줄은 남김). 같은
// 해제는 두 번 쓰지 않는다. 선택 로그인 성공이 verified를 새로 쓰지 않는다. 해제 뒤 E③ 다시 검증은 다시 verified를 만든다.
func TestCandidateLoginClearLifecycle(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatal(reason)
	}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", candidateLoginFinishedNotSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, reason := f.gate("tester-a", ""); reason != "" {
		t.Fatalf("미전송 뒤 verified가 사라짐: %q", reason)
	}
	if reason := f.reserve(t, "tester-a", "candidate-2"); reason != "" {
		t.Fatal(reason)
	}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-2", candidateLoginFinishedAuthenticated, ""); err != nil {
		t.Fatal(err)
	}
	before := countAction(*f.actions, accountLoginMethodVerified)
	for i, cleared := range []string{candidateLoginClearedFailed, candidateLoginClearedUnknown} {
		ref := "candidate-" + string(rune('5'+i))
		if reason := f.reserve(t, "tester-a", ref); reason != "" {
			t.Fatalf("%s 예약: %s", cleared, reason)
		}
		for range 2 { // 같은 해제를 두 번 불러도 한 번만 쓴다.
			if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", ref, "", cleared); err != nil {
				t.Fatal(err)
			}
		}
		if _, reason := f.gate("tester-a", ""); reason != candidateReasonUnverified {
			t.Fatalf("%s 뒤 verified 유지: %q", cleared, reason)
		}
		if _, reason := f.gate("tester-b", ""); reason != "" {
			t.Fatalf("다른 계정 verified가 해제됨: %q", reason)
		}
		verifyStored(t, f.r, f.rec, "tester-a", f.method, "confirmation-"+string(rune('2'+i)), f.since.Add(time.Duration(2+i)*time.Hour))
		if _, reason := f.gate("tester-a", ""); reason != "" {
			t.Fatalf("해제 뒤 E③ 다시 검증이 반영되지 않음: %q", reason)
		}
	}
	actions := *f.actions
	if countAction(actions, accountLoginVerifiedCleared) != 2 || countAction(actions, accountLoginMethodVerified) != before+2 ||
		countAction(actions, accountCandidateLoginReserved) != 4 || countAction(actions, accountCandidateLoginFinished) != 2 {
		t.Fatalf("저널 사건 수: %v", actions)
	}
	st := f.r.accounts[f.rec.Target.ID]["tester-a"]
	if view := loginMethodVerifiedFor(f.rec, st, f.method.Digest(), f.since); view == nil || view.attemptRef != "confirmation-3" {
		t.Fatalf("마지막 검증: %+v", view)
	}
}

// ST19: 예약 뒤 같은 계정의 검증 사건이 바뀌면(자격 변경 뒤 새 E③ 검증) 늦게 온 실패는 새 검증을 해제하지 않고 superseded로 닫는다.
func TestCandidateLoginLateFailureKeepsNewerVerified(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatal(reason)
	}
	if _, err := f.r.setAccountCredential("ARTEX", f.rec.Target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "learned-user-a", Password: "rotated-pass-a"}); err != nil {
		t.Fatal(err)
	}
	if _, reason := f.gate("tester-a", "candidate-1"); reason != candidateReasonUnverified {
		t.Fatalf("실행 중 자격 변경 뒤 송신 직전 확인 통과: %q", reason)
	}
	// 새 자격으로는 학습 방법부터 다시 배운 뒤(#996: 자격이 바뀌면 옛 방법은 지금 방법이 아님) E③가 새로 검증한다.
	f.since = f.since.Add(90 * time.Minute)
	storeLearned(t, f.r, f.rec, "tester-a", learnedlogin.Learned{Method: f.method, Source: learnedlogin.Source{RunRef: "run-relearned", AttemptRef: "diagnosis-2", At: f.since}})
	f.generation++
	verifyStored(t, f.r, f.rec, "tester-a", f.method, "confirmation-2", f.since.Add(30*time.Minute))
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", "", candidateLoginClearedFailed); err != nil {
		t.Fatal(err)
	}
	if _, reason := f.gate("tester-a", ""); reason != "" {
		t.Fatalf("늦은 실패가 새 검증을 해제함: %q", reason)
	}
	if actions := *f.actions; countAction(actions, accountLoginVerifiedCleared) != 0 || countAction(actions, accountCandidateLoginFinished) != 1 {
		t.Fatalf("저널: %v", actions)
	}
}

// failingAppendJournal은 쓰기만 실패하는 계정 저널이다(확인은 통과: 일시 저장 장애).
type failingAppendJournal struct{ productContactJournal }

func (failingAppendJournal) Append(json.RawMessage) error { return errors.New("disk full") }

// 보호 저널은 실제 append가 실패하면 poisoned 상태를 유지한다. 쓰기 전 실패만 흉내 내는
// failingAppendJournal과 달리 Check도 실패시켜 레지스트리 전체가 닫히는 경계를 확인한다.
type poisonedAppendJournal struct {
	productContactJournal
	poisoned bool
}

func (j *poisonedAppendJournal) Append(json.RawMessage) error {
	j.poisoned = true
	return errors.New("disk full")
}
func (j *poisonedAppendJournal) Check() error {
	if j.poisoned {
		return errors.New("journal poisoned")
	}
	return j.productContactJournal.Check()
}

func TestCandidateLoginJournalPoisonBlocksOtherAccounts(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatal(reason)
	}
	f.r.accountJournal = &poisonedAppendJournal{productContactJournal: f.r.accountJournal}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", "", candidateLoginClearedFailed); err == nil {
		t.Fatal("보호 저널 장애에서 예약 종료를 성공으로 처리함")
	}
	if _, reason := f.gate("tester-b", ""); reason != candidateReasonUnresolved {
		t.Fatalf("보호 저널 장애에서 다른 계정의 선택 로그인을 허용함: %q", reason)
	}
	if reason := f.reserve(t, "tester-b", "candidate-2"); reason != candidateReasonUnresolved {
		t.Fatalf("보호 저널 장애에서 다른 계정의 예약을 허용함: %q", reason)
	}
}

// ST10·ST11·G06·G07: 해제 기록을 남기지 못하면 그 계정의 다음 계획·실행을 막고(다른 계정은 그대로), 재시작 뒤에도 막힌다. 열린
// 예약은 재시작만으로 풀리지 않고 결과 불명 해제(candidate_login_interrupted)를 남긴 뒤에만 닫힌다. 그 기록도 못 남기면 계속 막는다.
func TestCandidateLoginClearFailureFailsClosedAcrossRestart(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatal(reason)
	}
	good := f.r.accountJournal
	f.r.accountJournal = failingAppendJournal{good}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", "", candidateLoginClearedFailed); err == nil {
		t.Fatal("해제 기록 실패를 성공으로 봄")
	}
	if _, reason := f.gate("tester-a", ""); reason != candidateReasonUnresolved {
		t.Fatalf("해제 기록 실패 뒤 계획 허용: %q", reason)
	}
	if reason := f.reserve(t, "tester-a", "candidate-2"); reason != candidateReasonUnresolved {
		t.Fatalf("해제 기록 실패 뒤 실행 허용: %q", reason)
	}
	if _, reason := f.gate("tester-b", ""); reason != "" {
		t.Fatalf("다른 계정까지 막힘: %q", reason)
	}
	f.r.accountJournal = good
	if err := f.r.Close(); err != nil {
		t.Fatal(err)
	}
	// 재시작: 저장된 예약이 열린 채 남아 있다. 복구 기록을 못 남기면 계속 막는다.
	reopened, err := newProductTargetRegistry(f.root, f.r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	f.r = reopened
	defer func() { _ = f.r.Close() }()
	if st := f.r.accounts[f.rec.Target.ID]["tester-a"]; st.candidateLogin == nil || st.candidateLogin.ref != "candidate-1" {
		t.Fatal("재시작 뒤 열린 예약이 사라짐")
	}
	good = f.r.accountJournal
	f.r.accountJournal = failingAppendJournal{good}
	if _, reason := f.gate("tester-a", ""); reason != candidateReasonUnresolved {
		t.Fatalf("재시작 뒤 복구 기록 실패에도 허용: %q", reason)
	}
	f.r.accountJournal = recordingJournal{productContactJournal: good, actions: f.actions}
	if _, reason := f.gate("tester-a", ""); reason != candidateReasonUnverified {
		t.Fatalf("결과 불명 예약을 안전하게 닫지 않음: %q", reason)
	}
	actions := *f.actions
	if countAction(actions, accountLoginVerifiedCleared) != 1 || countAction(actions, accountCandidateLoginFinished) != 0 {
		t.Fatalf("복구 사건: %v", actions)
	}
	if _, reason := f.gate("tester-b", ""); reason != "" {
		t.Fatalf("다른 계정 verified가 해제됨: %q", reason)
	}
}

// 재시작(실행 중 프로세스 종료)도 같은 경로다: 예약을 잡은 프로세스가 사라지면 새 프로세스는 결과 불명으로 보고 해제한다.
func TestCandidateLoginCrashedReservationClearsOnRestart(t *testing.T) {
	f := newReservationFixture(t)
	if reason := f.reserve(t, "tester-a", "candidate-1"); reason != "" {
		t.Fatal(reason)
	}
	if err := f.r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(f.root, f.r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	f.r = reopened
	defer func() { _ = f.r.Close() }()
	if reason := f.reserve(t, "tester-a", "candidate-2"); reason != candidateReasonUnverified {
		t.Fatalf("재시작 뒤 결과 불명 예약 위에 새 실행: %q", reason)
	}
	if err := f.r.finishCandidateLogin(f.rec.Target.ID, "tester-a", "candidate-1", candidateLoginFinishedAuthenticated, ""); err != nil {
		t.Fatal(err)
	}
	if _, reason := f.gate("tester-a", ""); reason != candidateReasonUnverified {
		t.Fatalf("이미 닫은 예약의 늦은 결과가 verified를 되살림: %q", reason)
	}
}

// 쓰는 쪽이 만들지 않는 예약·해제 줄은 저널 손상이다(다시 읽지 않음).
func TestCandidateLoginJournalRejectsUnpairedEvents(t *testing.T) {
	for _, e := range []productAccountEvent{
		{Action: accountCandidateLoginFinished, Evidence: candidateLoginFinishedNotSent, ReservationRef: "candidate-1"},
		{Action: accountLoginVerifiedCleared, Evidence: candidateLoginClearedFailed, ReservationRef: "candidate-1", RunRef: "run-e3",
			AttemptRef: "confirmation-1", Stage: productLoginVerifiedStage},
		{Action: accountLoginMethodVerified, ReservationRef: "candidate-1"},
	} {
		f := newReservationFixture(t)
		e.TargetID, e.Label, e.Actor, e.At, e.TargetRevision = f.rec.Target.ID, "tester-a", f.rec.Principal, time.Now().UTC(), f.rec.Target.Revision
		e.MethodSHA256 = f.method.Digest()
		if e.Action == accountLoginVerifiedCleared {
			e.CredentialSHA256 = credentialOf(f.r, f.rec.Target.ID, "tester-a")
		}
		if f.r.appendAccount(e) == nil {
			t.Fatalf("짝 없는 %s 줄을 받음", e.Action)
		}
		if err := f.r.Close(); err != nil {
			t.Fatal(err)
		}
		if reopened, err := newProductTargetRegistry(f.root, f.r.policy, func() error { return nil }); err == nil {
			reopened.Close()
			t.Fatalf("짝 없는 %s 줄이 있는 저널을 다시 읽음", e.Action)
		}
	}
}

// ST04~ST08·G11, G13 3·4(2026-12-04): 예약을 닫을 결과(계약 §5-1 표). 훅이 POST 미전송을 확인했을 때만 미전송 유지, 훅
// 누락은 보류. 로그인 POST 실패 신호(로그인 화면·401)는 해제, 5xx·408·429는 유지, 다른 4xx·세션 없음은 보류, 결과 불명은
// 보류. 세션을 받은 로그인은 대조가 서면 유지, 대조 전 로그인 경로 리다이렉트는 해제, 로그인 화면·대조 미성립은 유지,
// 첫 읽기 확인 불가·실행 중단은 해제다. 기록 칸이 not_sent여도 전달을 시작했으면 보낸 것으로 본다.
func TestCandidateSelectedLoginClassify(t *testing.T) {
	sent := server.E2HTTPSelectedLoginOutcome{Result: server.E2HTTPAuthAuthenticated, Transport: learnedlogin.TransportSent, LoginForwardAttempted: true, Status: 200}
	failed := func(result string, status int, form bool) server.E2HTTPSelectedLoginOutcome {
		return server.E2HTTPSelectedLoginOutcome{Result: result, Transport: learnedlogin.TransportSent, LoginForwardAttempted: true, Status: status, LoginFormReturned: form}
	}
	contrast := server.CandidateAuthCheck{Contrast: true, ContrastRequests: 1}
	for _, tc := range []struct {
		name              string
		reported          bool
		outcome           server.E2HTTPSelectedLoginOutcome
		check             server.CandidateAuthCheck
		firstRead         string
		finished, cleared string
	}{
		{name: "login result hook missing", cleared: candidateLoginClearedUnknown},
		{name: "not sent (approval, budget, revoked)", reported: true, outcome: server.E2HTTPSelectedLoginOutcome{Result: server.E2HTTPAuthNotSent,
			Transport: learnedlogin.TransportNotSent}, finished: candidateLoginFinishedNotSent},
		{name: "not_sent record but forwarded", reported: true, outcome: server.E2HTTPSelectedLoginOutcome{Result: server.E2HTTPAuthNotSent,
			Transport: learnedlogin.TransportNotSent, LoginForwardAttempted: true}, cleared: candidateLoginClearedUnknown},
		{name: "login form returned", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 200, true), cleared: candidateLoginClearedFailed},
		{name: "redirect to login path", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 302, true), cleared: candidateLoginClearedFailed},
		{name: "login 401", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 401, false), cleared: candidateLoginClearedFailed},
		{name: "login 503 form wins", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 503, true), cleared: candidateLoginClearedFailed},
		{name: "login 400 validity unknown", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 400, false), cleared: candidateLoginClearedValidityUnknown},
		{name: "login 403 validity unknown", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 403, false), cleared: candidateLoginClearedValidityUnknown},
		{name: "2xx without session", reported: true, outcome: failed(server.E2HTTPAuthSessionNotFound, 200, false), cleared: candidateLoginClearedValidityUnknown},
		{name: "login 500 keeps", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 500, false), finished: candidateLoginFinishedRequestFailed},
		{name: "login 408 keeps", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 408, false), finished: candidateLoginFinishedRequestFailed},
		{name: "login 429 keeps", reported: true, outcome: failed(server.E2HTTPAuthLoginFailed, 429, false), finished: candidateLoginFinishedRequestFailed},
		{name: "result unknown", reported: true, outcome: server.E2HTTPSelectedLoginOutcome{Result: server.E2HTTPAuthResultUnknown,
			Transport: learnedlogin.TransportUnknown, LoginForwardAttempted: true}, cleared: candidateLoginClearedUnknown},
		{name: "contrast established", reported: true, outcome: sent, check: contrast, finished: candidateLoginFinishedAuthenticated},
		{name: "contrast established then session ended", reported: true, outcome: sent,
			check: server.CandidateAuthCheck{Contrast: true, ContrastRequests: 1, SessionEnded: true}, finished: candidateLoginFinishedAuthenticated},
		{name: "contrast established then run stopped", reported: true, outcome: sent, check: contrast, finished: candidateLoginFinishedAuthenticated},
		{name: "contrast missing keeps", reported: true, outcome: sent, check: server.CandidateAuthCheck{ContrastRequests: 3},
			firstRead: server.CandidateAuthContrastMissing, finished: candidateLoginFinishedUnconfirmed},
		{name: "first read login page keeps", reported: true, outcome: sent, firstRead: server.CandidateFirstReadLoginPage, finished: candidateLoginFinishedUnconfirmed},
		{name: "first read login redirect clears", reported: true, outcome: sent, firstRead: server.CandidateFirstReadLoginRedirect, cleared: candidateLoginClearedFailed},
		{name: "first read unconfirmed clears", reported: true, outcome: sent, firstRead: server.CandidateFirstReadUnconfirmed, cleared: candidateLoginClearedUnconfirmed},
		{name: "run stopped before contrast clears", reported: true, outcome: sent, cleared: candidateLoginClearedUnconfirmed},
		{name: "first read refused but login not sent", reported: true, outcome: server.E2HTTPSelectedLoginOutcome{Result: server.E2HTTPAuthNotSent,
			Transport: learnedlogin.TransportNotSent}, firstRead: server.CandidateFirstReadUnconfirmed, finished: candidateLoginFinishedNotSent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c candidateSelectedLoginCapture
			if tc.reported {
				c.record(tc.outcome)
			}
			c.checked(tc.check)
			c.refused(tc.firstRead)
			finished, cleared := c.classify()
			if finished != tc.finished || cleared != tc.cleared {
				t.Fatalf("got %q/%q, want %q/%q", finished, cleared, tc.finished, tc.cleared)
			}
			if finished != "" && !validCandidateLoginEvidence(accountCandidateLoginFinished, finished) ||
				cleared != "" && !validCandidateLoginEvidence(accountLoginVerifiedCleared, cleared) {
				t.Fatalf("저널이 받지 않는 종료 값 %q/%q", finished, cleared)
			}
		})
	}
	var twice candidateSelectedLoginCapture
	twice.record(sent)
	twice.record(sent)
	twice.checked(contrast)
	if _, cleared := twice.classify(); cleared != candidateLoginClearedUnknown {
		t.Fatalf("학습 로그인 두 번 보고를 확신함: %q", cleared)
	}
}

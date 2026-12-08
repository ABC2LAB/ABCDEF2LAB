package diagnosisflow

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 흐름 경계 거부는 E② 감사의 세부 사유를 붙인다. 오류 판정(ErrDenied)과 허용 결과는 그대로다.
func TestBeforeTagsDenialDetail(t *testing.T) {
	get := func(path string) e2proxy.RequestView {
		return e2proxy.RequestView{Method: "GET", URL: "https://owned.test" + path}
	}
	post := func(path string) e2proxy.RequestView {
		return e2proxy.RequestView{Method: "POST", URL: "https://owned.test" + path, BodyPresent: true, BodyBytes: 2}
	}
	denied := func(t *testing.T, c *Controller, view e2proxy.RequestView, want e2proxy.Denial) {
		t.Helper()
		err := c.Before(t.Context(), view)
		if !errors.Is(err, ErrDenied) || e2proxy.DenialOf(err) != want {
			t.Fatalf("%s %s: err=%v 세부 사유 %q, 기대 %q", view.Method, view.URL, err, e2proxy.DenialOf(err), want)
		}
	}
	c := diagnosingFlow(t)
	for _, tc := range []struct {
		view e2proxy.RequestView
		want e2proxy.Denial
	}{
		{get("/read?action=delete"), e2proxy.DenialRiskyRequest},
		{get("/read/logout"), e2proxy.DenialRiskyRequest},
		{get("/read/excluded"), e2proxy.DenialExcludedPath},
		{get("/read/excluded/7"), e2proxy.DenialExcludedPath},
		{get("/other"), e2proxy.DenialFlowOutOfScope},
		{e2proxy.RequestView{Method: "POST", URL: "https://owned.test/read/item", BodyPresent: true, BodyBytes: 65537}, e2proxy.DenialBodyTooLarge},
	} {
		denied(t, c, tc.view, tc.want)
	}
	if err := c.Before(t.Context(), post("/read/new-write")); err != nil {
		t.Fatal("범위 안 쓰기가 막힘", err)
	}
	if err := c.After(t.Context(), post("/read/new-write"), e2proxy.Receipt{AttemptID: "unknown-write", CallRef: "call-0", Decision: "allowed", ForwardAttempted: true, RequestWritten: true, Reason: e2proxy.Unknown}); err != nil {
		t.Fatal(err)
	}
	denied(t, c, post("/read/new-write"), e2proxy.DenialUncertainWriteRepeat)
	c.mu.Lock()
	c.binding.ReversibleWrites = false
	c.mu.Unlock()
	denied(t, c, post("/read/other-write"), e2proxy.DenialWriteNotApproved)

	manual, _ := flowFixture(t, Manual)
	manual.mu.Lock()
	manual.record.Snapshot.Stage = "diagnosing"
	manual.mu.Unlock()
	denied(t, manual, get("/read/unselected"), e2proxy.DenialFlowOutOfScope)
	manual.mu.Lock()
	manual.record.Snapshot.Stage = "awaiting_selection"
	manual.mu.Unlock()
	denied(t, manual, get("/read/item"), e2proxy.DenialFlowStage)
	manual.mu.Lock()
	manual.record.Snapshot.Stage = "completed"
	manual.mu.Unlock()
	denied(t, manual, get("/read/item"), e2proxy.DenialFlowStage)
}

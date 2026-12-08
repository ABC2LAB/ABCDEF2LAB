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

// 운영자가 범위 밖으로 표시했거나 변경을 막은 끝점은 되돌릴 수 있는 쓰기 승인이 있어도 보내지 않는다. 수동 모드의 고른 끝점은
// 그 끝점의 변경 분류를 그대로 쓰고 자동 모드의 고르지 않은 끝점은 접두 범위로 판정하므로, 뒤의 검사는 이 경우를 막지 않는다.
// 끝점 표시를 보는 검사 하나만 막는다(#1199 최민준 변이 A5·B2).
func TestBeforeRefusesBlockedEndpointWithReversibleWrites(t *testing.T) {
	view := e2proxy.RequestView{Method: "GET", URL: "https://owned.test/read/fenced"}
	for _, mode := range []string{Manual, Auto} {
		for _, mark := range []string{"out_of_scope", "change_blocked"} {
			t.Run(mode+"/"+mark, func(t *testing.T) {
				c, _ := flowFixture(t, mode)
				c.mu.Lock()
				c.record.Snapshot.Stage = "diagnosing"
				e := c.addLocked("GET", "/read/fenced", "page", "html_link", "/read")
				if e == nil || !e.InScope || e.Change != "attested_read" || !c.binding.ReversibleWrites {
					c.mu.Unlock()
					t.Fatalf("fixture endpoint %+v, 되돌릴 수 있는 쓰기 승인 %v", e, c.binding.ReversibleWrites)
				}
				e.Selected = mode == Manual
				c.mu.Unlock()
				// 표시가 없으면 같은 요청을 보낸다(아래 거부가 끝점 표시 때문인지 가린다).
				if err := c.Before(t.Context(), view); err != nil {
					t.Fatalf("표시 없는 끝점이 막힘: %v", err)
				}
				c.mu.Lock()
				e = c.endpointLocked("GET", "/read/fenced")
				if mark == "out_of_scope" {
					e.InScope = false
				} else {
					e.Change = "blocked"
				}
				c.mu.Unlock()
				err := c.Before(t.Context(), view)
				if !errors.Is(err, ErrDenied) || e2proxy.DenialOf(err) != e2proxy.DenialEndpointBlocked {
					t.Fatalf("막은 끝점: err=%v 세부 사유 %q, 기대 %q", err, e2proxy.DenialOf(err), e2proxy.DenialEndpointBlocked)
				}
			})
		}
	}
}

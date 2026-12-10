package e2host

import (
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 세션 없는 후속 조회(followup_anonymous_read) 결과도 계획에 결속한 후속 실행에서만 후속 근거로 확인된다. 일반 확인으로는 받지 않고,
// 다른 후속 종류로 묻는 확인도 받지 않는다.
func TestHostFollowupObservedAtAnonymousRead(t *testing.T) {
	host, _, scope := fixture(t)
	scope.CaseRef = "followup-" + strings.Repeat("a", 64)
	session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
	if err != nil {
		t.Fatal(err)
	}
	intent, result := hostSentEvents(scope)
	intent.IntentID, result.IntentID = 0, 0
	intent.Program, result.Program = e2proxy.ProgramFollowupAnonymousRead, e2proxy.ProgramFollowupAnonymousRead
	if err := session.Record(t.Context(), intent); err != nil {
		t.Fatal(err)
	}
	if err := session.Record(t.Context(), result); err != nil {
		t.Fatal(err)
	}
	ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence, Program: e2proxy.ProgramFollowupAnonymousRead}
	if _, err := session.ObservedAt(t.Context(), ref); !errors.Is(err, ErrBindingMismatch) {
		t.Fatalf("일반 확인이 세션 없는 후속 조회를 받음: %v", err)
	}
	wrong := ref
	wrong.Program = e2proxy.ProgramFollowupRead
	if _, err := session.FollowupObservedAt(t.Context(), wrong); !errors.Is(err, ErrBindingMismatch) {
		t.Fatalf("다른 후속 종류로 확인됨: %v", err)
	}
	verified, err := session.FollowupObservedAt(t.Context(), ref)
	if err != nil || verified.Event.Program != e2proxy.ProgramFollowupAnonymousRead || verified.Checkpoint.Scope != scope {
		t.Fatalf("세션 없는 후속 조회 결과를 확인 못 함: %v", err)
	}
}

// 계획에 결속한 후속 실행(case followup-<소문자 hex 64자>)이 아닌 기록에서는 그 종류를 단 결과를 기록하더라도 후속 근거로 확인하지
// 않는다. 접두사 검사와 digest 검사가 서로를 덮지 않게, 하나만 어긋나는 case 이름도 본다.
func TestHostFollowupObservedAtAnonymousReadOnlyInFollowupScope(t *testing.T) {
	for name, caseRef := range map[string]string{
		"ordinary case":       "",
		"digest no prefix":    strings.Repeat("a", 64),
		"prefix not hex":      "followup-" + strings.Repeat("z", 64),
		"prefix upper hex":    "followup-" + strings.Repeat("A", 64),
		"prefix short digest": "followup-" + strings.Repeat("a", 62),
	} {
		t.Run(name, func(t *testing.T) {
			host, _, scope := fixture(t)
			if caseRef != "" {
				scope.CaseRef = caseRef
			}
			session, err := host.Open(t.Context(), scope, "revision-host", testProofLimit)
			if err != nil {
				t.Fatal(err)
			}
			intent, result := hostSentEvents(scope)
			intent.IntentID, result.IntentID = 0, 0
			intent.Program, result.Program = e2proxy.ProgramFollowupAnonymousRead, e2proxy.ProgramFollowupAnonymousRead
			if err := session.Record(t.Context(), intent); err != nil {
				t.Fatal(err)
			}
			if err := session.Record(t.Context(), result); err != nil {
				t.Fatal(err)
			}
			ref := ObservationRef{CallRef: result.CallRef, AttemptID: result.AttemptID, Sequence: result.Sequence, Program: e2proxy.ProgramFollowupAnonymousRead}
			if _, err := session.FollowupObservedAt(t.Context(), ref); !errors.Is(err, ErrBindingMismatch) {
				t.Fatalf("후속 실행이 아닌 기록(case %q)의 세션 없는 후속 조회를 후속 근거로 확인함: %v", scope.CaseRef, err)
			}
		})
	}
}

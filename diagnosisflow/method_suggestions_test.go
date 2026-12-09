package diagnosisflow

import (
	"slices"
	"strings"
	"testing"
)

func suggestionFlow(t *testing.T, mode string, reversible bool, prefixes, readonly, excluded []string) *Controller {
	t.Helper()
	flow, err := New(t.Context(), Binding{JobID: "prep-owned", TaskID: "1", RunRef: "run-owned", SourceDigest: strings.Repeat("a", 64), Owner: "ARTEX",
		Mode: mode, TargetURL: "https://target.test/api", PathPrefixes: prefixes, ReadonlyPrefixes: readonly,
		Methods: []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, Excluded: excluded, ReversibleWrites: reversible,
		Limits:  Limits{Format: Version, MaxPages: 2, MaxEndpoints: 32, MaxResponseBytes: 4096, AllowReversibleWrites: reversible},
		Current: func() error { return nil }}, &memoryStore{records: map[string]Record{}})
	if err != nil {
		t.Fatal(err)
	}
	flow.mu.Lock()
	flow.record.Snapshot.Stage = "diagnosing"
	flow.mu.Unlock()
	return flow
}

// 다른 메서드 제안(B 12번)은 자동 모드에서 E② 진단 단계 범위 규칙을 그대로 따른다. 읽기 회차는 GET만, 되돌릴 수 있는 쓰기를
// 승인한 회차는 GET과 승인된 쓰기 메서드다. HEAD·DELETE·OPTIONS, 위험 단어·제외 경로·접두 밖 경로, 사용자 승인 모드는 없다.
func TestSuggestedMethods(t *testing.T) {
	read := suggestionFlow(t, Auto, false, []string{"/api"}, []string{"/api"}, []string{"/api/internal"})
	writes := suggestionFlow(t, Auto, true, []string{"/api"}, []string{"/api"}, []string{"/api/internal"})
	form := suggestionFlow(t, Auto, false, []string{"/api"}, []string{"/api"}, nil)
	form.mu.Lock()
	form.addLocked("GET", "/api/forms/7", "form", "form", "")
	form.mu.Unlock()
	narrow := suggestionFlow(t, Auto, false, []string{"/api"}, []string{"/api/public"}, nil)
	manual := suggestionFlow(t, Manual, true, []string{"/api"}, []string{"/api"}, nil)
	for _, tc := range []struct {
		name string
		flow *Controller
		path string
		want []string
	}{
		{"읽기 회차", read, "/api/orders/7", []string{"GET"}},
		{"부작용 근거가 있는 GET 폼", form, "/api/forms/7", nil},
		{"쓰기 승인 회차", writes, "/api/orders/7", []string{"GET", "PATCH", "POST", "PUT"}},
		{"파괴 단어는 모든 메서드", writes, "/api/users/7/delete", nil},
		{"거래 단어는 쓰기만", writes, "/api/checkout", []string{"GET"}},
		{"계정 해지 단어는 쓰기만", writes, "/api/account/deactivate", []string{"GET"}},
		{"제외 경로", writes, "/api/internal/report", nil},
		{"접두 밖", writes, "/other/7", nil},
		{"읽기 확인 접두 밖 읽기 회차", narrow, "/api/private", nil},
		{"읽기 확인 접두 안 읽기 회차", narrow, "/api/public/7", []string{"GET"}},
		{"사용자 승인 모드", manual, "/api/orders/7", nil},
		{"빈 경로", writes, "", nil},
	} {
		if got := tc.flow.SuggestedMethods(tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: %v, 기대 %v", tc.name, tc.path, got, tc.want)
		}
	}
	var none *Controller
	if got := none.SuggestedMethods("/api/orders/7"); got != nil {
		t.Errorf("nil 통제: %v", got)
	}
}

// 쓰기 승인만으로 이미 막힌 실제 끝점을 제안해서는 안 된다.
func TestSuggestedMethodsExcludeBlockedEndpointWithReversibleWrites(t *testing.T) {
	flow := suggestionFlow(t, Auto, true, []string{"/api"}, []string{"/api"}, nil)
	flow.mu.Lock()
	endpoint := flow.addLocked("POST", "/api/orders/7", "form", "form", "")
	if endpoint == nil {
		flow.mu.Unlock()
		t.Fatal("시험 끝점을 만들지 못함")
	}
	endpoint.Change = "blocked"
	flow.mu.Unlock()

	if got := flow.SuggestedMethods("/api/orders/7"); slices.Contains(got, "POST") {
		t.Fatalf("막힌 실제 끝점에 POST를 제안함: %v", got)
	}
	flow.mu.Lock()
	endpoint.InScope, endpoint.Change = false, "possible"
	flow.mu.Unlock()
	if got := flow.SuggestedMethods("/api/orders/7"); slices.Contains(got, "POST") {
		t.Fatalf("범위 밖 실제 끝점에 POST를 제안함: %v", got)
	}
}

// 제안한 (메서드, 경로)는 E② 진단 단계 판정(diagnosisChangeLocked + 쓰기 승인)이 보내는 짝과 같다. 제안 규칙이 E² 판정과
// 갈라지면(제안했는데 E②가 막음, 또는 E②가 보내는데 빠짐) 이 시험이 잡는다. HEAD·DELETE·OPTIONS는 일부러 제안하지 않는다.
func TestSuggestedMethodsMatchDiagnosisDecision(t *testing.T) {
	paths := []string{"/api/orders/7", "/api/forms/7", "/api/users/7/delete", "/api/checkout", "/api/account/deactivate", "/api/internal/report", "/other/7",
		"/api/private", "/api/public/7", "/api/%3Cdelete", "/api/files/report.pdf"}
	flows := []*Controller{
		suggestionFlow(t, Auto, false, []string{"/api"}, []string{"/api"}, []string{"/api/internal"}),
		suggestionFlow(t, Auto, true, []string{"/api"}, []string{"/api"}, []string{"/api/internal"}),
		suggestionFlow(t, Auto, false, []string{"/api"}, []string{"/api/public"}, nil),
		suggestionFlow(t, Auto, true, []string{"/api"}, []string{"/api/public"}, nil),
	}
	for _, flow := range flows[:2] {
		flow.mu.Lock()
		flow.addLocked("GET", "/api/forms/7", "form", "form", "")
		flow.mu.Unlock()
	}
	for _, flow := range flows {
		for _, path := range paths {
			suggested := flow.SuggestedMethods(path)
			for _, method := range flow.binding.Methods {
				if method == "HEAD" || method == "DELETE" || method == "OPTIONS" {
					if slices.Contains(suggested, method) {
						t.Errorf("%s %s 제안됨", method, path)
					}
					continue
				}
				flow.mu.Lock()
				change, ok := flow.diagnosisChangeLocked(method, path)
				flow.mu.Unlock()
				sends := ok && (change == "attested_read" || flow.binding.ReversibleWrites)
				if sends != slices.Contains(suggested, method) {
					t.Errorf("쓰기 승인=%v 읽기 접두=%v %s %s: E② 판정 %v(%q), 제안 %v", flow.binding.ReversibleWrites, flow.binding.ReadonlyPrefixes,
						method, path, sends, change, suggested)
				}
			}
		}
	}
}

func TestPathTemplateExported(t *testing.T) {
	if got := PathTemplate("/api/users/12/orders/0b6c4f5e-3f1a-4d8c-9f3e-1a2b3c4d5e6f/items"); got != "/api/users/{number}/orders/{uuid}/items" {
		t.Errorf("틀: %q", got)
	}
	if got := PathTemplate("/api/books/quartz-atlas"); got != "/api/books/quartz-atlas" {
		t.Errorf("ID 아닌 조각: %q", got)
	}
}

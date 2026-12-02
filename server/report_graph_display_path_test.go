package server

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/modelguard"
)

func TestReportGraphDisplayPathProjection(t *testing.T) {
	const origin = "https://api.example.test"
	const control = "Synthetic-Admin-Pass-77"
	const marker = "abcdefghijklmnopqrstuvwxyz012345"
	guard := modelguard.NewList()
	if err := guard.Add(modelguard.SourceAdminPasswordEnv, []byte(control)); err != nil {
		t.Fatal(err)
	}
	if err := guard.Add(modelguard.SourceE3Marker, []byte(marker)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, raw, want string
		state           PathDetailState
	}{
		{"numeric IDs stay distinct", origin + "/api/users/123", "/api/users/123", PathDetailExact},
		{"other numeric ID", origin + "/api/users/456", "/api/users/456", PathDetailExact},
		{"names", origin + "/api/products", "/api/products", PathDetailExact},
		{"nested", origin + "/orders/789/items", "/orders/789/items", PathDetailExact},
		{"uuid, string ID and trailing slash", origin + "/sam/00000000-0000-4000-8000-000000000001/alice%40example.test/", "/sam/00000000-0000-4000-8000-000000000001/alice%40example.test/", PathDetailExact},
		{"escapes are kept as stored", origin + "/api/al%2Fice/%2574oken/%E2%9C%93", "/api/al%2Fice/%2574oken/%E2%9C%93", PathDetailExact},
		{"URL credentials, query and fragment never reach the path", "https://synthetic-user:synthetic-password@api.example.test/a/b?synthetic-key=synthetic-value#synthetic-fragment", "/a/b", PathDetailExact},
		{"braces are escaped, never a mask", origin + "/books/v1/{title}", "/books/v1/%7Btitle%7D", PathDetailExact},
		{"html-looking segment stays escaped", origin + "/x/%3Cscript%3E", "/x/%3Cscript%3E", PathDetailExact},
		{"control secret", origin + "/api/" + control, "", PathDetailUnavailable},
		{"encoded control secret", origin + "/api/Synthetic%2DAdmin%2DPass%2D77", "", PathDetailUnavailable},
		{"double encoded control secret", origin + "/api/Synthetic%252DAdmin%252DPass%252D77", "", PathDetailUnavailable},
		{"current E3 marker", origin + "/api/" + marker, "", PathDetailUnavailable},
		{"malformed escape", origin + "/%xx", "", PathDetailUnavailable},
		{"no authority", "https:///api/sam", "", PathDetailUnavailable},
		{"unsupported scheme", "file://api.example.test/a/b", "", PathDetailUnavailable},
		{"no path", origin + "?synthetic-key=synthetic-value", "", PathDetailUnavailable},
		{"root path", origin + "/#synthetic-fragment", "/", PathDetailExact},
		{"double slash kept", origin + "/api//name", "/api//name", PathDetailExact},
		{"many segments", origin + strings.Repeat("/x", 40), strings.Repeat("/x", 40), PathDetailExact},
		{"too long", origin + "/" + strings.Repeat("x", ObservedPathMaxBytes), "", PathDetailUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &db.CoverageGraphData{Nodes: []db.CoverageGraphNode{
				{Key: "a:1", Kind: "endpoint", AssetID: 1, URL: tc.raw},
			}}
			node := publicCoverageGraph(g, guard).Nodes[0]
			if node.DisplayPath != tc.want || node.PathDetailState != tc.state {
				t.Fatalf("표시 경로와 상태 = %q / %q, 기대값 %q / %q", node.DisplayPath, node.PathDetailState, tc.want, tc.state)
			}
			if g.Nodes[0].URL != tc.raw {
				t.Fatal("저장 그래프가 변경됨")
			}
			raw, err := json.Marshal(node)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "display_path") != (tc.want != "") {
				t.Fatal("선택 필드의 생략 규칙 불일치")
			}
			for _, private := range []string{"synthetic-user", "synthetic-password", "synthetic-key", "synthetic-value", "synthetic-fragment", control, "Synthetic%2DAdmin"} {
				if strings.Contains(string(raw), private) {
					t.Fatal("원문 URL의 자격·query·fragment나 제어 비밀이 공개 응답에 남음")
				}
			}
		})
	}
}

func TestObservedPathProtectionNestedEncoding(t *testing.T) {
	const marker = "syntheticmarker1234567890abcdefgh"
	if ObservedPathValid("/bad%escape") {
		t.Fatal("잘못된 percent 인코딩을 원문으로 받음")
	}
	if !observedPathProtected("/marker/syntheticmarker%252531234567890abcdefgh", nil, func(s string) bool {
		return strings.Contains(s, marker)
	}) {
		t.Fatal("여러 번 인코딩된 보호 값을 놓침")
	}
	if observedPathProtected("/users/123", nil, nil) {
		t.Fatal("일반 ID를 보호 값으로 취급함")
	}
}

func TestReportGraphDisplayPathRequiresGuard(t *testing.T) {
	if path, state := coverageGraphDisplayPath("/api/users/123", nil); path != "" || state != PathDetailUnavailable {
		t.Fatalf("보호 목록 없이 원문 표시: %q / %q", path, state)
	}
}

func TestReportGraphDisplayPathHandoffFixtures(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		raw, err := os.ReadFile("../docs/contracts/fixtures/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var want coverageGraphPublic
	fixture := read("coverage-graph-display-path")
	if err := json.Unmarshal(fixture, &want); err != nil {
		t.Fatal(err)
	}

	// 공개 식별자·범위·검사 상태가 경로 투영과 무관한지 합성 저장 자료를 통해 비교한다.
	suffixes := map[string]string{
		"a:14": "/raw-service-path",
		"a:21": "/api/products",
		"a:22": "/api/users/123",
		"a:23": "/api/users/456",
		"a:24": "/",
		"a:26": "/orders/789/items",
		"a:27": "/files/a%2Fb/%E2%9C%93/",
	}
	stored := db.CoverageGraphData{Edges: want.Edges}
	for _, n := range want.Nodes {
		row := n.CoverageGraphNode
		row.URL += suffixes[row.Key]
		stored.Nodes = append(stored.Nodes, row)
	}
	if got := publicCoverageGraph(&stored, modelguard.NewList()); !reflect.DeepEqual(got, want) {
		t.Fatalf("공개 투영과 합성 인계 자료가 다름: %+v", got)
	}

	var oldReader db.CoverageGraphData
	if err := json.Unmarshal(fixture, &oldReader); err != nil || len(oldReader.Nodes) != len(want.Nodes) ||
		!reflect.DeepEqual(oldReader.Edges, want.Edges) {
		t.Fatal("기존 DTO가 추가 필드가 있는 응답을 읽지 못함", err)
	}
	var newReader coverageGraphPublic
	if err := json.Unmarshal(read("coverage-graph-legacy"), &newReader); err != nil || len(newReader.Nodes) != 2 ||
		newReader.Nodes[1].DisplayPath != "" || newReader.Nodes[1].PathDetailState != "" || newReader.Nodes[1].URL != "https://api.example.test" {
		t.Fatal("새 DTO가 기존 응답을 읽지 못함", err)
	}
}

//go:build linux

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/modelguard"
)

// 제품 실행의 시도 경로 기록(v3)은 시도 ID와 실제 요청 경로 원문(EscapedPath)만 0600 파일에 한 줄씩 남긴다. 숫자·UUID·
// 이름·인코딩 조각을 가리지 않는다. 경로 없는 거부·시도 ID 없는 영수증은 남기지 않고, 너무 긴 경로·보호 값이 든 경로는
// 원문 없이 사유만 남긴다. 링크는 따라가지 않는다.
func TestProductAttemptPatternsWritesObservedRows(t *testing.T) {
	dir := t.TempDir()
	const secret = "synthetic-control-secret"
	observe := productAttemptPatterns(dir, func(p string) bool { return strings.Contains(p, secret) })
	id := func(c string) string { return strings.Repeat(c, 32) }
	long := "/" + strings.Repeat("x", ObservedPathMaxBytes)
	cases := []struct {
		attempt, escaped string
		want             E2AttemptPatternRow
	}{
		{id("a"), "/api/users/123", E2AttemptPatternRow{ObservedPath: "/api/users/123", QueryAbsent: true}},
		{id("b"), "/api/users/456", E2AttemptPatternRow{ObservedPath: "/api/users/456", QueryAbsent: true}},
		{id("d"), "/orders/00000000-0000-4000-8000-000000000001/items/", E2AttemptPatternRow{ObservedPath: "/orders/00000000-0000-4000-8000-000000000001/items/", QueryAbsent: true}},
		{id("e"), "/files/a%2Fb/%E2%9C%93/%7Bid%7D", E2AttemptPatternRow{ObservedPath: "/files/a%2Fb/%E2%9C%93/%7Bid%7D", QueryAbsent: true}},
		{id("f"), "/", E2AttemptPatternRow{ObservedPath: "/", QueryAbsent: true}},
		{id("1"), long, E2AttemptPatternRow{PathWithheld: E2PathWithheldTooLong}},
		{id("2"), "/api/" + secret, E2AttemptPatternRow{PathWithheld: E2PathWithheldProtected}},
		{id("3"), "/api/{id}", E2AttemptPatternRow{PathWithheld: E2PathWithheldInvalid}},
	}
	for _, c := range cases {
		observe(e2proxy.Receipt{AttemptID: c.attempt}, e2proxy.AttemptObservation{EscapedPath: c.escaped})
	}
	observe(e2proxy.Receipt{AttemptID: id("c")}, e2proxy.AttemptObservation{EscapedPath: ""})
	observe(e2proxy.Receipt{}, e2proxy.AttemptObservation{EscapedPath: "/api/orders/43"})
	path := filepath.Join(dir, E2AttemptPatternsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("pattern file not private")
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(cases) || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "/api/orders/43") {
		t.Fatalf("rows: %d", len(lines))
	}
	for i, c := range cases {
		var row E2AttemptPatternRow
		c.want.AttemptID, c.want.DisplayVersion = c.attempt, E2AttemptObservedDisplayVersion
		if json.Unmarshal([]byte(lines[i]), &row) != nil || row != c.want {
			t.Fatalf("row %d = %+v, want %+v", i, row, c.want)
		}
	}
	// 보호 값 판단이 없으면 원문을 싣지 않는다.
	none := t.TempDir()
	productAttemptPatterns(none, nil)(e2proxy.Receipt{AttemptID: id("a")}, e2proxy.AttemptObservation{EscapedPath: "/api/users/123"})
	if data, _ := os.ReadFile(filepath.Join(none, E2AttemptPatternsFile)); strings.Contains(string(data), "/api/users/123") || !strings.Contains(string(data), `"path_withheld":"protected"`) {
		t.Fatalf("row without protected check: %q", data)
	}
	// 링크 자리에는 쓰지 않는다.
	linked := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil || os.Symlink(target, filepath.Join(linked, E2AttemptPatternsFile)) != nil {
		t.Fatal("fixture")
	}
	productAttemptPatterns(linked, func(string) bool { return false })(e2proxy.Receipt{AttemptID: id("a")}, e2proxy.AttemptObservation{EscapedPath: "/x"})
	if data, _ := os.ReadFile(target); len(data) != 0 {
		t.Fatal("pattern written through a symlink")
	}
	// 이미 있는 파일의 권한이 넓거나 다른 파일과 하드링크로 연결돼 있으면 덧쓰지 않는다.
	for _, setup := range []struct {
		name string
		make func(string) error
	}{
		{"wide mode", func(p string) error {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				return err
			}
			return os.Chmod(p, 0o644)
		}},
		{"hard link", func(p string) error { return os.Link(target, p) }},
	} {
		t.Run(setup.name, func(t *testing.T) {
			unsafeDir := t.TempDir()
			unsafePath := filepath.Join(unsafeDir, E2AttemptPatternsFile)
			if err := setup.make(unsafePath); err != nil {
				t.Fatal(err)
			}
			productAttemptPatterns(unsafeDir, func(string) bool { return false })(e2proxy.Receipt{AttemptID: id("a")}, e2proxy.AttemptObservation{EscapedPath: "/x"})
			if data, err := os.ReadFile(unsafePath); err != nil || len(data) != 0 {
				t.Fatal("unsafe preexisting file was appended")
			}
		})
	}
}

// 보호 값 검사는 원문과 percent 디코드 모양을 둘 다 본다. 일반 이름·숫자 조각은 보호 값이 아니다.
func TestObservedPathProtected(t *testing.T) {
	const secret = "Synthetic-Admin-Pass-77"
	guard := modelguard.NewList()
	if err := guard.Add(modelguard.SourceAdminPasswordEnv, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/api/users/123", false},
		{"/api/" + secret, true},
		{"/api/Synthetic%2DAdmin%2DPass%2D77", true},
		{"/api/x%2F" + secret, true},
		{"/api/Synthetic-Admin", false},
	} {
		if got := observedPathProtected(tc.path, guard, nil); got != tc.want {
			t.Fatalf("%q protected=%v, want %v", tc.path, got, tc.want)
		}
	}
	if !observedPathProtected("/a/%6Barker", nil, func(f string) bool { return strings.Contains(f, "karker") }) {
		t.Fatal("extra check did not see the decoded form")
	}
}

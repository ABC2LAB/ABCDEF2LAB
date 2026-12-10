package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 역할 진술 경로(계약 multi-account-authorization §2): PUT은 member·admin 값 하나만, DELETE는 본문 없이 넘긴다. 다른 칸·값은
// 준비 프로세스에 닿지 않는다.
func TestProductAccountRoleHTTP(t *testing.T) {
	p := &productControlRecorder{}
	id := "target-" + strings.Repeat("c", 32)
	base := "/api/product/targets/" + id + "/accounts/"
	invoke := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		productTargetsHTTP(w, r, "ARTEX", p)
		return w
	}
	last := func() *diagnosisprep.ProductRequest { return p.requests[len(p.requests)-1].Product }
	if w := invoke("PUT", base+"svc-admin/role", `{"role":"admin"}`); w.Code != 200 || last().Operation != "account_role_set" ||
		last().Account.Label != "svc-admin" || last().Account.Role != diagnosisprep.AccountRoleAdmin {
		t.Fatalf("admin role not forwarded: %d", w.Code)
	}
	if w := invoke("PUT", base+"member-a/role", `{"role":"member"}`); w.Code != 200 || last().Account.Role != diagnosisprep.AccountRoleMember {
		t.Fatalf("member role not forwarded: %d", w.Code)
	}
	if w := invoke("DELETE", base+"member-a/role", ""); w.Code != 200 || last().Operation != "account_role_clear" || last().Account.Role != "" {
		t.Fatalf("role clear not forwarded: %d", w.Code)
	}
	before := len(p.requests)
	for name, c := range map[string][3]string{
		"empty role":       {"PUT", base + "member-a/role", `{"role":""}`},
		"unknown role":     {"PUT", base + "member-a/role", `{"role":"owner"}`},
		"label inferred":   {"PUT", base + "member-a/role", `{}`},
		"extra field":      {"PUT", base + "member-a/role", `{"role":"admin","same_privilege":true}`},
		"post verb":        {"POST", base + "member-a/role", `{"role":"admin"}`},
		"bad label":        {"PUT", base + "Admin/role", `{"role":"admin"}`},
		"delete with body": {"DELETE", base + "member-a/role", `{"role":"admin"}`},
	} {
		if w := invoke(c[0], c[1], c[2]); w.Code < 400 || len(p.requests) != before {
			t.Errorf("%s reached preparation (code %d)", name, w.Code)
		}
	}
}

// 검증 전용 진술 경로(계약 multi-account-authorization §2-2): PUT·DELETE 모두 본문 없이(또는 {}) 라벨만 넘긴다. 다른 칸·값·동사는
// 준비 프로세스에 닿지 않는다.
func TestProductAccountVerificationOnlyHTTP(t *testing.T) {
	p := &productControlRecorder{}
	id := "target-" + strings.Repeat("c", 32)
	base := "/api/product/targets/" + id + "/accounts/"
	invoke := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		productTargetsHTTP(w, r, "ARTEX", p)
		return w
	}
	last := func() *diagnosisprep.ProductRequest { return p.requests[len(p.requests)-1].Product }
	for _, body := range []string{"", "{}"} {
		if w := invoke("PUT", base+"svc-admin/verification-only", body); w.Code != 200 || last().Operation != "account_verification_only_set" ||
			last().Account.Label != "svc-admin" || last().Account.Role != "" {
			t.Fatalf("statement not forwarded (body %q): %d", body, w.Code)
		}
		if w := invoke("DELETE", base+"svc-admin/verification-only", body); w.Code != 200 || last().Operation != "account_verification_only_clear" ||
			last().Account.Label != "svc-admin" {
			t.Fatalf("clear not forwarded (body %q): %d", body, w.Code)
		}
	}
	before := len(p.requests)
	for name, c := range map[string][3]string{
		"value body":   {"PUT", base + "svc-admin/verification-only", `{"verification_only":true}`},
		"role body":    {"PUT", base + "svc-admin/verification-only", `{"role":"admin"}`},
		"post verb":    {"POST", base + "svc-admin/verification-only", ""},
		"bad label":    {"PUT", base + "Admin/verification-only", ""},
		"delete value": {"DELETE", base + "svc-admin/verification-only", `{"verification_only":false}`},
	} {
		if w := invoke(c[0], c[1], c[2]); w.Code < 400 || len(p.requests) != before {
			t.Errorf("%s reached preparation (code %d)", name, w.Code)
		}
	}
}

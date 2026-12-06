package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSelectedVampiFront(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me" && r.Header.Get("Authorization") == "Bearer good" {
			_, _ = io.WriteString(w, `{"data":{"username":"a"}}`)
			return
		}
		if r.URL.Path == "/books/v1" {
			_, _ = io.WriteString(w, "upstream")
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer upstream.Close()
	f, err := newSelectedVampiFront(upstream.URL, "/rest/products/search", "/me", "/users/v1/login")
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(f)
	defer front.Close()
	control := httptest.NewServer(f.control())
	defer control.Close()
	read := func(auth string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, front.URL+"/rest/products/search", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 && resp.Header.Get("X-Content-Type-Options") != "" {
			t.Fatal("candidate page must lack nosniff")
		}
		return resp.StatusCode, string(body)
	}
	next := func(v string) {
		resp, err := http.Post(control.URL+"/next", "application/json", bytes.NewBufferString(`{"next":"`+v+`"}`))
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("control %s: %v", v, err)
		}
	}
	if code, _ := read(""); code != 401 {
		t.Fatalf("anonymous %d", code)
	}
	if code, _ := read("Bearer bad"); code != 401 {
		t.Fatalf("bad session %d", code)
	}
	if code, body := read("Bearer good"); code != 200 || !strings.Contains(body, "Owned product list") {
		t.Fatalf("authenticated %d", code)
	}
	for _, tc := range []struct {
		next string
		code int
		page bool
	}{{"deny401", 401, false}, {"deny403", 403, false}, {"login_page", 200, true}} {
		next(tc.next)
		code, body := read("Bearer good")
		if code != tc.code || tc.page != strings.Contains(body, `action="/users/v1/login"`) {
			t.Fatalf("%s: %d", tc.next, code)
		}
		if code, _ := read("Bearer good"); code != 200 {
			t.Fatalf("%s not one-shot", tc.next)
		}
	}
	resp, err := http.Get(front.URL + "/books/v1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "upstream" {
		t.Fatal("other paths not proxied")
	}
}

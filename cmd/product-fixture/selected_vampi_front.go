package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// selectedVampiFront는 학습 로그인 선택 검증 종단 시험(#1002)의 소유 합성 대상 앞단이다. VAmPI 앞(또는 csrf-target 뒤)에 두고,
// 세션이 있어야 읽히는 HTML 후보 경로 하나(nosniff 없음)를 더한다. 그 밖의 경로는 그대로 upstream으로 넘겨 E③가 실제 VAmPI
// 도서 정책을 확정한다. 후보 경로의 세션은 upstream 신원 경로를 같은 자격 헤더로 읽어 확인한다(세션 값을 저장하지 않음).
// 제어 포트로 다음 후보 읽기 한 번의 응답을 바꾼다(401·403·로그인 화면) — 첫 인증 읽기 반례용. 제품 경로가 아니다.
type selectedVampiFront struct {
	proxy        *httputil.ReverseProxy
	client       *http.Client
	base         *url.URL
	pagePath     string
	identityPath string
	loginPath    string
	mu           sync.Mutex
	next         string
	reads        atomic.Int64
	authReads    atomic.Int64
	denied       atomic.Int64
	loginPages   atomic.Int64
	// proxied는 upstream으로 넘긴 요청 수다(메서드 + 경로, 값 없음). 준비 GET·로그인 POST·E③ 요청을 따로 센다.
	proxied sync.Map
}

func newSelectedVampiFront(upstream, pagePath, identityPath, loginPath string) (*selectedVampiFront, error) {
	base, err := url.Parse(upstream)
	if err != nil || base.Scheme != "http" || base.Host == "" || base.Path != "" || pagePath == "" || identityPath == "" || loginPath == "" {
		return nil, errors.New("invalid_fixture_upstream")
	}
	proxy := httputil.NewSingleHostReverseProxy(base)
	proxy.Transport = &http.Transport{Proxy: nil}
	return &selectedVampiFront{proxy: proxy, client: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}},
		base: base, pagePath: pagePath, identityPath: identityPath, loginPath: loginPath}, nil
}

func (f *selectedVampiFront) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != f.pagePath || r.Method != http.MethodGet {
		counter, _ := f.proxied.LoadOrStore(r.Method+" "+r.URL.Path, new(atomic.Int64))
		counter.(*atomic.Int64).Add(1)
		f.proxy.ServeHTTP(w, r)
		return
	}
	f.reads.Add(1)
	if r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	next := f.next
	f.next = ""
	f.mu.Unlock()
	switch next {
	case "deny401", "deny403":
		f.denied.Add(1)
		if next == "deny401" {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
		return
	case "login_page":
		// 세션이 끊겨 로그인 화면으로 돌아온 모양(200 + 로그인 폼 + 새 익명 쿠키).
		f.loginPages.Add(1)
		http.SetCookie(w, &http.Cookie{Name: "anon", Value: "owned-anonymous"})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><title>Sign in</title></head><body><form method="post" action="`+f.loginPath+`"><input name="username"><input type="password" name="password"><button>Sign in</button></form></body></html>`)
		return
	}
	check, err := http.NewRequestWithContext(r.Context(), http.MethodGet, f.base.String()+f.identityPath, nil)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Authorization", "Cookie"} {
		if v := r.Header.Get(name); v != "" {
			check.Header.Set(name, v)
		}
	}
	resp, err := f.client.Do(check)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.authReads.Add(1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, `<html><head><title>Products</title></head><body><h1>Owned product list</h1><ul><li>Item</li></ul><form method="post" action="/account/password"><input type="password" name="current"><input type="password" name="password"></form></body></html>`)
}

// control은 다음 후보 읽기 한 번의 응답을 정하고(POST /next {"next": ...}), 건수를 준다(GET /stats).
func (f *selectedVampiFront) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /next", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Next string `json:"next"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body) != nil ||
			body.Next != "" && body.Next != "deny401" && body.Next != "deny403" && body.Next != "login_page" {
			http.Error(w, "invalid_fixture_control", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.next = body.Next
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		proxied := map[string]int64{}
		f.proxied.Range(func(k, v any) bool {
			proxied[k.(string)] = v.(*atomic.Int64).Load()
			return true
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"page_reads": f.reads.Load(), "page_authenticated_reads": f.authReads.Load(),
			"page_denied": f.denied.Load(), "page_login_pages": f.loginPages.Load(), "proxied": proxied})
	})
	return mux
}

func serveSelectedVampiFront(upstream, pagePath, identityPath, loginPath string) error {
	f, err := newSelectedVampiFront(upstream, pagePath, identityPath, loginPath)
	if err != nil {
		return err
	}
	errs := make(chan error, 2)
	go func() { errs <- http.ListenAndServe(":5001", f.control()) }()
	go func() { errs <- http.ListenAndServe(":5000", f) }()
	return <-errs
}

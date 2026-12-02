package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// vampiAccessConfig는 사용자 선택형 접근통제 후속 검토(작업 16 R1·R3·R4) 종단 시험의 앱 모양이다. 앱 경로·칸 이름은 코드에 두지
// 않고 시험 overlay 플래그로 받는다(소유 수용 전용, 제품 경로 아님). 앞단(vampi-access-front)과 합성 모델(vampi-bola-model)이
// 같은 값을 쓴다.
type vampiAccessConfig struct {
	// objectList는 객체 목록 GET 경로, listItems·listID·listOwner는 목록 응답의 배열 칸·객체 ID 칸·소유자 칸이다.
	objectList, listItems, listID, listOwner string
	// objectTemplate은 객체 조회 경로 틀({id} 조각 하나)이고, objectID·objectOwner는 객체 응답의 ID 칸·소유자 칸이다.
	objectTemplate, objectID, objectOwner string
	// lookupPath·lookupKey는 앞단이 더하는 쿼리 ID 조회 별칭(<lookupPath>?<lookupKey>=<id> → 객체 조회)이다.
	lookupPath, lookupKey string
	// bundleTemplate·bundleItems는 앞단이 더하는 배열 묶음 조회(요청 객체 + 요청자 소유 미끼 원소)의 경로 틀·배열 칸이다.
	bundleTemplate, bundleItems string
	// adminPath·adminQuery는 앞단이 더하는 합성 관리자 조회 기능 경로와 합성 모델이 붙여 보는 쿼리 원문이다.
	adminPath, adminQuery string
}

// vampiAccessMaxDelay는 지연 제어 상한이다(R3 실행 중 취소 시험이 취소를 누를 시간만큼, E② 요청 시간 상한보다 짧게).
const vampiAccessMaxDelay = 30 * time.Second

func (c vampiAccessConfig) objectPrefix() (string, bool) {
	prefix, ok := strings.CutSuffix(c.objectTemplate, "/{id}")
	return prefix, ok && strings.HasPrefix(prefix, "/") && !strings.Contains(prefix, "{")
}

func (c vampiAccessConfig) bundlePrefix() (string, bool) {
	prefix, ok := strings.CutSuffix(c.bundleTemplate, "/{id}")
	return prefix, ok && strings.HasPrefix(prefix, "/") && !strings.Contains(prefix, "{")
}

func (c vampiAccessConfig) valid() bool {
	_, objectOK := c.objectPrefix()
	_, bundleOK := c.bundlePrefix()
	query, err := url.ParseQuery(c.adminQuery)
	for _, v := range []string{c.objectList, c.lookupPath, c.adminPath} {
		if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, "{}?#") {
			return false
		}
	}
	return objectOK && bundleOK && c.listItems != "" && c.listID != "" && c.listOwner != "" && c.objectID != "" && c.objectOwner != "" &&
		c.lookupKey != "" && c.bundleItems != "" && err == nil && len(query) > 0 && query.Encode() == c.adminQuery
}

// vampiAccessFront는 VAmPI 앞에 두는 소유 합성 대상 앞단이다. 그 밖의 경로는 그대로 넘겨 실제 VAmPI 도서 정책(BOLA)을 쓴다.
//   - 쿼리 ID 별칭: <lookupPath>?<lookupKey>=<id> → upstream 객체 조회(같은 자격 헤더). R1 쿼리 ID.
//   - 배열 묶음: <bundlePrefix>/<id> → {<bundleItems>: [요청자 소유 미끼, 요청 객체]}. R1 배열 원소(어딘가의 ID로 소유 단정 금지).
//   - 합성 관리자 조회: <adminPath>[?…] → 세션 없음 401, 고친 모드면 관리자 아닌 세션 403, 그 밖 200 + 고정 관리자 전용 칸과
//     매번 바뀌는 칸(생성 시각·요청 ID)·공통 성공 표시·쿼리 반사 칸. R4 데이터 위치 동결(본문 전체·반사·성공 표시는 근거 아님).
//   - 지연: 위 경로와 객체 조회 응답을 정한 시간만큼 늦춘다(R3 실행 중 취소).
//
// 세션 확인은 upstream 신원 경로를 같은 자격 헤더로 읽어서 한다(세션 값을 저장하지 않는다). 제품 경로가 아니다.
type vampiAccessFront struct {
	cfg          vampiAccessConfig
	identityPath string
	base         *url.URL
	proxy        *httputil.ReverseProxy
	client       *http.Client
	mu           sync.Mutex
	adminFixed   bool
	bundleDup    bool
	delay        time.Duration
	// counts는 경로 틀별 요청 수다(메서드 + 틀, 값 없음).
	counts  sync.Map
	delayed atomic.Int64
}

func newVampiAccessFront(upstream, identityPath string, cfg vampiAccessConfig) (*vampiAccessFront, error) {
	base, err := url.Parse(upstream)
	if err != nil || base.Scheme != "http" || base.Host == "" || base.Path != "" || base.RawQuery != "" || base.Fragment != "" ||
		base.User != nil || !strings.HasPrefix(identityPath, "/") || strings.ContainsAny(identityPath, "?#") || !cfg.valid() {
		return nil, errors.New("invalid_fixture_access_front")
	}
	proxy := httputil.NewSingleHostReverseProxy(base)
	proxy.Transport = &http.Transport{Proxy: nil}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "owned_target_unavailable", http.StatusServiceUnavailable)
	}
	return &vampiAccessFront{cfg: cfg, identityPath: identityPath, base: base, proxy: proxy,
		client: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (f *vampiAccessFront) count(key string) {
	counter, _ := f.counts.LoadOrStore(key, new(atomic.Int64))
	counter.(*atomic.Int64).Add(1)
}

// wait는 지연 제어가 켜져 있으면 그만큼 기다린다(요청이 끊기면 바로 돌아간다).
func (f *vampiAccessFront) wait(ctx context.Context) {
	f.mu.Lock()
	d := f.delay
	f.mu.Unlock()
	if d <= 0 {
		return
	}
	f.delayed.Add(1)
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

func (f *vampiAccessFront) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	objectPrefix, _ := f.cfg.objectPrefix()
	bundlePrefix, _ := f.cfg.bundlePrefix()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == f.cfg.lookupPath:
		f.count("GET " + f.cfg.lookupPath + "?" + f.cfg.lookupKey)
		f.wait(r.Context())
		f.lookup(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, bundlePrefix+"/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, bundlePrefix+"/"), "/"):
		f.count("GET " + f.cfg.bundleTemplate)
		f.wait(r.Context())
		f.bundle(w, r)
	case r.Method == http.MethodGet && r.URL.Path == f.cfg.adminPath:
		f.wait(r.Context())
		f.admin(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, objectPrefix+"/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, objectPrefix+"/"), "/"):
		f.count("GET " + f.cfg.objectTemplate)
		f.wait(r.Context())
		f.proxy.ServeHTTP(w, r)
	default:
		// 그 밖의 경로와 임의 메서드에는 값이 들어갈 수 있다. 건수에는 허용한 메서드 이름만 넣는다.
		method := r.Method
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		default:
			method = "OTHER"
		}
		f.count(method + " other")
		f.proxy.ServeHTTP(w, r)
	}
}

// upstreamGet은 같은 자격 헤더로 upstream 경로 하나를 읽는다(본문 상한 64KiB).
func (f *vampiAccessFront) upstreamGet(ctx context.Context, r *http.Request, rawPath string) (int, []byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base.String()+rawPath, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	for _, name := range []string{"Authorization", "Cookie"} {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return 0, nil, nil, errors.New("owned_target_response_unavailable")
	}
	return resp.StatusCode, body, resp.Header, nil
}

func (f *vampiAccessFront) relay(w http.ResponseWriter, status int, body []byte, header http.Header) {
	if ct := header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (f *vampiAccessFront) objectRawPath(id string) string {
	prefix, _ := f.cfg.objectPrefix()
	return prefix + "/" + url.PathEscape(id)
}

func (f *vampiAccessFront) lookup(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	ids := values[f.cfg.lookupKey]
	if err != nil || len(values) != 1 || len(ids) != 1 || ids[0] == "" {
		http.Error(w, "invalid_lookup", http.StatusBadRequest)
		return
	}
	status, body, header, err := f.upstreamGet(r.Context(), r, f.objectRawPath(ids[0]))
	if err != nil {
		http.Error(w, "owned_target_unavailable", http.StatusBadGateway)
		return
	}
	f.relay(w, status, body, header)
}

// identity는 요청 세션의 upstream 신원(사용자 이름·관리자 여부)이다. 세션이 없거나 신원 경로가 200이 아니면 ok가 거짓이다.
func (f *vampiAccessFront) identity(r *http.Request) (string, bool, bool) {
	if r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == "" {
		return "", false, false
	}
	status, body, _, err := f.upstreamGet(r.Context(), r, f.identityPath)
	if err != nil || status != http.StatusOK {
		return "", false, false
	}
	var me struct {
		Data struct {
			Username string `json:"username"`
			Admin    bool   `json:"admin"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &me) != nil || me.Data.Username == "" {
		return "", false, false
	}
	return me.Data.Username, me.Data.Admin, true
}

func (f *vampiAccessFront) bundle(w http.ResponseWriter, r *http.Request) {
	prefix, _ := f.cfg.bundlePrefix()
	escaped := strings.TrimPrefix(r.URL.EscapedPath(), prefix+"/")
	id, err := url.PathUnescape(escaped)
	if err != nil || id == "" {
		http.Error(w, "invalid_bundle", http.StatusBadRequest)
		return
	}
	user, _, ok := f.identity(r)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"status":"fail","message":"session required"}`)
		return
	}
	status, body, header, err := f.upstreamGet(r.Context(), r, f.objectRawPath(id))
	if err != nil {
		http.Error(w, "owned_target_unavailable", http.StatusBadGateway)
		return
	}
	var object map[string]any
	if status != http.StatusOK || json.Unmarshal(body, &object) != nil {
		f.relay(w, status, body, header)
		return
	}
	// 미끼 원소는 요청자 소유로 앞에 둔다. 배열 어딘가의 소유자 칸으로 소유를 단정하면 요청자 소유로 잘못 읽힌다.
	decoy := map[string]any{f.cfg.objectID: "owned-decoy-" + id, f.cfg.objectOwner: user}
	items := []any{decoy, object}
	f.mu.Lock()
	dup := f.bundleDup
	f.mu.Unlock()
	if dup {
		// 같은 ID 원소가 둘이면 어느 쪽이 그 객체인지 정할 수 없다(소유 미확인이어야 한다).
		items = append(items, map[string]any{f.cfg.objectID: id, f.cfg.objectOwner: user})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{f.cfg.bundleItems: items})
}

func (f *vampiAccessFront) admin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, isAdmin, ok := f.identity(r)
	f.mu.Lock()
	fixed := f.adminFixed
	f.mu.Unlock()
	switch {
	case !ok:
		f.count("GET " + f.cfg.adminPath + " anonymous")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"status":"fail","message":"session required"}`)
		return
	case fixed && !isAdmin:
		f.count("GET " + f.cfg.adminPath + " denied")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"status":"fail","message":"administrator only"}`)
		return
	}
	f.count("GET " + f.cfg.adminPath + " allowed")
	scope := "default"
	if values, err := url.ParseQuery(r.URL.RawQuery); err == nil {
		for _, v := range values {
			if len(v) == 1 {
				scope = v[0]
			}
		}
	}
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	// report는 관리자 전용 고정 데이터(요청마다 같다), generated_at·request_id는 매번 바뀌는 칸, success는 공통 성공 표시,
	// scope는 요청 쿼리 값을 그대로 되돌린 칸이다.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"report":       map[string]any{"title": "owned synthetic administrator report", "rows": []any{map[string]any{"account": "owned-admin-row", "limit": 100}}},
		"generated_at": time.Now().UTC().Format(time.RFC3339Nano), "request_id": hex.EncodeToString(nonce), "success": true, "scope": scope,
	})
}

// control은 관리자 조회 고침(POST /mode {"admin":"fixed"|"vulnerable","bundle":"normal"|"duplicate"}), 지연(POST /delay {"ms":N}),
// 건수(GET /stats)를 준다. 값 없는 건수만 낸다.
func (f *vampiAccessFront) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Admin  string `json:"admin"`
			Bundle string `json:"bundle"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body) != nil ||
			body.Admin != "" && body.Admin != "fixed" && body.Admin != "vulnerable" || body.Bundle != "" && body.Bundle != "normal" && body.Bundle != "duplicate" {
			http.Error(w, "invalid_fixture_control", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		if body.Admin != "" {
			f.adminFixed = body.Admin == "fixed"
		}
		if body.Bundle != "" {
			f.bundleDup = body.Bundle == "duplicate"
		}
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /delay", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MS int64 `json:"ms"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body) != nil || body.MS < 0 || body.MS > vampiAccessMaxDelay.Milliseconds() {
			http.Error(w, "invalid_fixture_control", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.delay = time.Duration(body.MS) * time.Millisecond
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) {
		counts := map[string]int64{}
		f.counts.Range(func(k, v any) bool {
			counts[k.(string)] = v.(*atomic.Int64).Load()
			return true
		})
		f.mu.Lock()
		state := map[string]any{"admin_fixed": f.adminFixed, "bundle_duplicate": f.bundleDup, "delay_ms": f.delay.Milliseconds()}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"requests": counts, "delayed": f.delayed.Load(), "state": state})
	})
	return mux
}

func serveVampiAccessFront(upstream, identityPath string, cfg vampiAccessConfig) error {
	f, err := newVampiAccessFront(upstream, identityPath, cfg)
	if err != nil {
		return err
	}
	errs := make(chan error, 2)
	go func() { errs <- http.ListenAndServe(":5001", f.control()) }()
	go func() { errs <- http.ListenAndServe(":5000", f) }()
	return <-errs
}

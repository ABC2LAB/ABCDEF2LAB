package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
)

// 보고서 내보내기는 기록 프록시가 남긴 요청·응답 원문을 그대로 싣는다(md-zip의 .http·.bin, DLP 폐기 ⑥-2a). 그 자료에 우리
// 제어 비밀이 들어갈 자리가 없는지 실제 기록 프록시로 끝에서 끝까지 본다(사용자 2026-11-30).
//   - 엔진 도구의 요청은 기록 프록시 → 설정된 전역 상위 프록시 → 대상으로 간다. 상위 프록시 자격(user:pass)은 net/http가
//     보낼 때 붙여 기록되는 요청 머리에는 없다.
//   - 평가 엔진의 원격 E② 권한 토큰은 환경 프록시가 기록 프록시를 가리켜도 그 프록시를 타지 않는 전용 클라이언트로만 간다.
//   - 관리 API 토큰의 서명 키(jwt.key)는 요청에 실리지 않는다.
//
// 대조로, 대상에 실제로 보낸 시험 계정 세션과 대상 응답은 .http·.bin에 그대로 남는다(가리지 않음).
func TestReportExportCarriesNoControlSecrets(t *testing.T) {
	s, finding, req := trafficEvidenceServer(t)
	const (
		proxyUser   = "egress-user"
		proxySecret = "egress-proxy-secret-5d21"
		e2Token     = "e2-remote-authority-token-9b3f-0123456789abcdef"
		session     = "test-account-session-7c40"
	)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "target body for "+r.Header.Get("Authorization"))
	}))
	t.Cleanup(target.Close)

	// 전역 상위 프록시(자격 필요). 기록 프록시(go-mitmproxy)는 평문 HTTP도 상위 프록시에 CONNECT 터널을 열어 보낸다
	// (helper.GetProxyConn이 URL의 user:pass로 Proxy-Authorization을 그 CONNECT에 싣는다). 받은 자격을 남기고 대상까지 잇는다.
	var mu sync.Mutex
	var upstreamAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamAuth = append(upstreamAuth, r.Header.Get("Proxy-Authorization"))
		mu.Unlock()
		if r.Method != http.MethodConnect {
			http.Error(w, "upstream fixture expects CONNECT", http.StatusMethodNotAllowed)
			return
		}
		dst, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
		if err != nil {
			http.Error(w, "upstream dial failed", http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = dst.Close()
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		src, buffered, err := hijacker.Hijack()
		if err != nil {
			_ = dst.Close()
			return
		}
		_, _ = src.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(dst, buffered)
			_ = dst.Close()
		}()
		_, _ = io.Copy(src, dst)
		_ = src.Close()
	}))
	t.Cleanup(upstream.Close)

	// 실제 기록 프록시를 빈 루프백 포트에 띄운다(픽스처의 기록기는 듣지 않는다).
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	recorder, err := traffic.Open(filepath.Join(t.TempDir(), "traffic"), addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = recorder.Start() }() // Traffic에는 듣기를 멈추는 메서드가 없다: 시험 프로세스가 끝날 때 닫힌다.
	for deadline := time.Now().Add(5 * time.Second); ; {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("capture proxy did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = s.m.traffic.Close()
	s.m.traffic = recorder
	if err := recorder.SetUpstreamProxy("http://" + proxyUser + ":" + proxySecret + "@" + upstream.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}

	// 엔진 도구처럼 기록 프록시를 거쳐 대상에 보낸다(시험 계정 세션을 실음).
	proxyURL, err := url.Parse(recorder.ProxyAddr())
	if err != nil {
		t.Fatal(err)
	}
	tool := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}, Timeout: 10 * time.Second}
	toolReq, err := http.NewRequest(http.MethodGet, target.URL+"/orders/7?view=full", nil)
	if err != nil {
		t.Fatal(err)
	}
	toolReq.Header.Set("Authorization", "Bearer "+session)
	toolResp, err := tool.Do(toolReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, toolResp.Body)
	_ = toolResp.Body.Close()
	wantProxyAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(proxyUser+":"+proxySecret))
	mu.Lock()
	sawProxyAuth := len(upstreamAuth) > 0 && upstreamAuth[0] == wantProxyAuth
	mu.Unlock()
	if toolResp.StatusCode != http.StatusOK || !sawProxyAuth {
		t.Fatalf("request did not reach the target through the authenticated upstream proxy: status=%d", toolResp.StatusCode)
	}

	// 원격 E② 호출: 환경 프록시가 기록 프록시를 가리켜도 그 프록시를 타지 않는다.
	var e2Auth string
	e2Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e2Auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(e2Server.Close)
	t.Setenv("HTTP_PROXY", recorder.ProxyAddr())
	t.Setenv("http_proxy", recorder.ProxyAddr())
	tokenFile := filepath.Join(t.TempDir(), "e2-token")
	if err := os.WriteFile(tokenFile, []byte(e2Token), 0o600); err != nil {
		t.Fatal(err)
	}
	e2Client, err := newE2RemoteClient(e2Server.URL, tokenFile, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e2Client.call(context.Background(), e2RemoteRequest{Op: "describe"})
	if e2Auth != "Bearer "+e2Token {
		t.Fatal("remote E2 call did not reach its server directly")
	}

	var trafficID string
	var recorded, e2Recorded int
	if err := recorder.DB().QueryRow(`SELECT count(*), COALESCE(MAX(id),'') FROM exchanges WHERE url LIKE ?`, "%/orders/7%").Scan(&recorded, &trafficID); err != nil {
		t.Fatal(err)
	}
	if err := recorder.DB().QueryRow(`SELECT count(*) FROM exchanges WHERE url LIKE ?`, "%"+e2RemotePath+"%").Scan(&e2Recorded); err != nil {
		t.Fatal(err)
	}
	if recorded != 1 || e2Recorded != 0 {
		t.Fatalf("capture proxy recorded target=%d remote-e2=%d, want 1 and 0", recorded, e2Recorded)
	}
	if _, err := s.evidenceStore().Bind(context.Background(), finding.FindingID, []db.TrafficRef{{TrafficID: trafficID, Role: "proof", Note: "captured through the recording proxy"}}); err != nil {
		t.Fatal(err)
	}

	controlSecrets := map[string][]byte{
		"upstream proxy password":    []byte(proxySecret),
		"upstream proxy credentials": []byte(wantProxyAuth[len("Basic "):]),
		"remote E2 authority token":  []byte(e2Token),
		"admin API signing key":      bytes.TrimSpace(s.jwtKey),
	}
	if len(controlSecrets["admin API signing key"]) < 16 {
		t.Fatal("fixture signing key missing")
	}
	exported := map[string][]byte{}
	for _, format := range []string{"md-zip", "json", "md-single"} {
		w := req("GET", fmt.Sprintf("/api/exploration/findings/export?scope=selected&ids=%d&format=%s", finding.FindingID, format), "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s export status=%d", format, w.Code)
		}
		if format != "md-zip" {
			exported[format] = w.Body.Bytes()
			continue
		}
		archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range archive.File {
			r, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				t.Fatal(err)
			}
			exported["md-zip/"+entry.Name] = data
		}
	}
	for name, data := range exported {
		for label, secret := range controlSecrets {
			if bytes.Contains(data, secret) {
				t.Fatalf("%s carries the %s", name, label)
			}
		}
	}
	// 대조: 대상에 보낸 시험 계정 세션과 대상 응답은 원문 그대로다.
	var requestHTTP, responseBin []byte
	for name, data := range exported {
		switch {
		case strings.HasSuffix(name, "/request.http"):
			requestHTTP = data
		case strings.HasSuffix(name, "/response.bin"):
			responseBin = data
		}
	}
	if !bytes.Contains(requestHTTP, []byte("Authorization: Bearer "+session)) || !bytes.Equal(responseBin, []byte("target body for Bearer "+session)) {
		t.Fatalf("export lost the raw exchange: request=%q response=%q", requestHTTP, responseBin)
	}
	if bytes.Contains(bytes.ToLower(requestHTTP), []byte("proxy-authorization")) {
		t.Fatal("recorded request carries a proxy credential header")
	}
}

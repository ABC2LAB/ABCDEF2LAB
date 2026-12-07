package e2proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/loginattempt"
)

// 12/7 체인(d15dae17) VAmPI 책 BOLA 후보 19의 모양(합성): A의 앞선 성공은 토큰을 `Authorization: <토큰>`(접두 없음)으로 실어
// 확인됐고, A가 다시 로그인해 받은 미확인 토큰은 `Authorization: Bearer <토큰>`으로 실어 책을 만들고 조회했다. 표기만 달라 그 두
// 요청이 귀속 없이 기록됐고 B 조회에 교차 계정 짝 표시가 안 실렸다.
//
// 대상이 그 요청의 자격을 거부하지 않았을 때만(응답이 401·403·로그인 화면이 아님) 표기만 다른 다시 로그인 세션을 귀속한다. 대상이
// 그 표기를 거부한 요청은 귀속하지 않고, 그 요청에서 처음 나온 값은 계정 값이 되지 않는다(#1154 이동찬 리뷰).
func TestReloginTokenNotationAttribution(t *testing.T) {
	for _, tc := range []struct {
		name         string
		acceptBearer bool // 대상이 `Bearer <토큰>` 표기도 받아들이는지
		accepted     bool // 관찰 귀속에 응답 근거(ResolveAcceptedAccount)를 쓰는지
		wantPair     bool
	}{
		{"대상이 두 표기를 다 받음", true, true, true},
		{"대상이 Bearer 표기를 거부", false, true, false},
		{"응답 근거를 쓰지 않는 설정", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			tokens := map[string]string{} // 토큰 → 사용자
			books := map[string]string{}  // 제목 → 만든 사용자
			n := 0
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				mu.Lock()
				defer mu.Unlock()
				auth := r.Header.Get("Authorization")
				user := tokens[auth]
				if bare, ok := strings.CutPrefix(auth, "Bearer "); ok && tc.acceptBearer {
					user = tokens[bare]
				}
				switch {
				case r.URL.Path == "/allowed/users/v1/login":
					var in struct{ Username, Password string }
					_ = json.Unmarshal(body, &in)
					n++
					tok := "eyJhbGciOiJIUzI1NiJ9." + strings.Repeat(string(rune('a'+n)), 24) + ".c2lnbmF0dXJl"
					tokens[tok] = in.Username
					_, _ = io.WriteString(w, `{"auth_token":"`+tok+`","status":"success"}`)
				case r.URL.Path == "/allowed/forbidden" && user != "":
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, `{"status":"forbidden"}`)
				case user == "":
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(w, `{"status":"fail"}`)
				case r.URL.Path == "/allowed/me":
					_, _ = io.WriteString(w, `{"data":{"username":"`+user+`"}}`)
				case r.URL.Path == "/allowed/books/v1" && r.Method == http.MethodPost:
					var in struct {
						Title string `json:"book_title"`
					}
					_ = json.Unmarshal(body, &in)
					books[in.Title] = user
					_, _ = io.WriteString(w, `{"status":"success"}`)
				case strings.HasPrefix(r.URL.Path, "/allowed/books/v1/"):
					title, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/allowed/books/v1/"))
					out, _ := json.Marshal(map[string]string{"book_title": title, "owner": books[title]})
					_, _ = w.Write(out)
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer target.Close()
			origin, _ := url.Parse(target.URL)
			tracker, err := loginattempt.New(loginattempt.Config{RunRef: "run", Stage: loginattempt.StageDiagnosis, Origin: origin, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16,
				Accounts: []loginattempt.Account{{Label: "rh-a", Username: "tester_a", Password: "pass-a-1234"}, {Label: "rh-b", Username: "tester_b", Password: "pass-b-1234"}},
				Now:      time.Now, Sink: func(loginattempt.Row) {}})
			if err != nil {
				t.Fatal(err)
			}
			refs := map[string]string{"rh-a": strings.Repeat("a", 64), "rh-b": strings.Repeat("b", 64)}
			refA, refB := refs["rh-a"], refs["rh-b"]
			cfg := coreConfig(t, target.URL, &coreRecorder{}, 60)
			cfg.HeaderMode = HeaderTestAccountPassthrough
			cfg.Rules[0].Methods = []string{"GET", "POST"}
			cfg.ResolveSentAccount = func(h http.Header) string { return refs[tracker.AccountOf(h)] }
			if tc.accepted {
				cfg.ResolveAcceptedAccount = func(h http.Header) string {
					if use := tracker.SessionOfAccepted(h); use.Confirmed && !use.Mixed {
						return refs[use.Label]
					}
					return ""
				}
			}
			e, call := coreOpen(t, cfg)
			e.AttachLoginAttempts(tracker)
			send := func(method, path, auth, body string) (HTTPObservation, []byte) {
				t.Helper()
				var reader io.Reader
				if body != "" {
					reader = strings.NewReader(body)
				}
				req, _ := http.NewRequest(method, target.URL+path, reader)
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				if auth != "" {
					req.Header.Set("Authorization", auth)
				}
				resp, r, err := call.Do(context.Background(), req)
				if err != nil || r.Reason != Complete {
					t.Fatalf("%s %s: %v %+v", method, path, err, r)
				}
				out, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				observations := call.Result().Observations
				return observations[len(observations)-1], out
			}
			obs := func(method, path, auth, body string) HTTPObservation {
				t.Helper()
				o, _ := send(method, path, auth, body)
				return o
			}
			login := func(user, pass string) string {
				t.Helper()
				_, out := send("POST", "/allowed/users/v1/login", "", `{"username":"`+user+`","password":"`+pass+`"}`)
				var tok struct {
					Token string `json:"auth_token"`
				}
				if json.Unmarshal(out, &tok) != nil || tok.Token == "" {
					t.Fatal("no token")
				}
				return tok.Token
			}
			// 처음 로그인은 접두 없는 표기로 대조가 선다(세션 없는 /me 401, 세션 /me 200).
			obs("GET", "/allowed/me", "", "")
			a1 := login("tester_a", "pass-a-1234")
			if o := obs("GET", "/allowed/me", a1, ""); o.RequestAccountRef != refA {
				t.Fatalf("A 확인 세션 귀속: %+v", o)
			}
			b1 := login("tester_b", "pass-b-1234")
			if o := obs("GET", "/allowed/me", b1, ""); o.RequestAccountRef != refB {
				t.Fatalf("B 확인 세션 귀속: %+v", o)
			}
			// A가 다시 로그인하고(미확인) 새 토큰을 Bearer 표기로 실어 책을 만들고 조회한다.
			a2 := login("tester_a", "pass-a-1234")
			created := obs("POST", "/allowed/books/v1", "Bearer "+a2, `{"book_title":"Quartz Atlas","secret":"s1"}`)
			own := obs("GET", "/allowed/books/v1/Quartz%20Atlas", "Bearer "+a2, "")
			wantOwner := ""
			if tc.wantPair {
				wantOwner = refA
			}
			wantStatus := http.StatusOK
			if !tc.acceptBearer {
				wantStatus = http.StatusUnauthorized
			}
			if created.StatusCode != wantStatus || created.RequestAccountRef != wantOwner || own.RequestAccountRef != wantOwner {
				t.Fatalf("A 다시 로그인 요청 귀속: 생성 %d %q, 조회 %q, 기대 %d %q", created.StatusCode, created.RequestAccountRef, own.RequestAccountRef, wantStatus, wantOwner)
			}
			// B가 확인된 표기로 같은 책을 조회한다. A의 생성이 귀속됐을 때만 교차 계정 짝 표시가 실린다.
			read := obs("GET", "/allowed/books/v1/Quartz%20Atlas", b1, "")
			if read.RequestAccountRef != refB || (strings.Join(read.URLValueAccountRefs, ",") == refA) != tc.wantPair {
				t.Fatalf("B 조회: account=%q owners=%v, 짝 기대=%v", read.RequestAccountRef, read.URLValueAccountRefs, tc.wantPair)
			}
			if !tc.acceptBearer || !tc.accepted {
				return
			}
			// 대상이 자격을 거부한 응답(403)의 요청은 같은 세션·같은 표기여도 귀속하지 않는다.
			if o := obs("GET", "/allowed/forbidden", "Bearer "+a2, ""); o.StatusCode != http.StatusForbidden || o.RequestAccountRef != "" {
				t.Fatalf("거부된 요청을 귀속함: %+v", o)
			}
			// 다른 방식 표기(Token)는 응답이 열려도 귀속하지 않는다(대상은 그 토큰을 모르니 401이다).
			if o := obs("GET", "/allowed/me", "Token "+a2, ""); o.RequestAccountRef != "" {
				t.Fatalf("다른 방식 표기를 귀속함: %+v", o)
			}
			// 확인된 표기 그대로(접두 없음)면 응답과 상관없이 지금처럼 귀속한다.
			if o := obs("GET", "/allowed/forbidden", a2, ""); o.StatusCode != http.StatusForbidden || o.RequestAccountRef != refA {
				t.Fatalf("확인된 표기의 다시 로그인 세션: %+v", o)
			}
		})
	}
}

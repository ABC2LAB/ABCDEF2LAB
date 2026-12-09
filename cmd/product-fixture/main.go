// 소유 Docker 수용 전용 합성 모델·HTTPS 프런트다. 제품 엔진을 대체하지 않는다.
package main

import (
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var calls, goals, planner, worker, allowed, denied, authLogins, authenticatedReads, objectReads, structuredReads, exploreTurns, exploreBash atomic.Int64

// anonymousReads는 인증 후보 대상이 세션 없이 받은 상품 읽기 수(401), loginPages는 공개 로그인 화면 GET 수다.
var anonymousReads, loginPages atomic.Int64
var holdNextTargetRead, heldTargetReads, holdNextFinalModel, heldFinalModels atomic.Int64

// exploreBashSeen은 탐색 직접 Bash 결과에서 모델이 본 상태 코드 줄이다(예: "approved=200 outside=403"). 값은 소유 fixture의 상태 코드뿐이다.
var exploreBashSeen atomic.Value

func main() {
	mode := flag.String("mode", "model", "acceptance role")
	target := flag.String("target", "https://juice.test:9443", "owned target")
	upstream := flag.String("upstream", "http://juice-shop:3000", "owned target upstream")
	pidsForks := flag.Int("pids-forks", -1, "owned PID fixture children; -1 fills the namespace limit")
	// 인증서 이름과 DNS 응답은 대상 이름 목록에서 만든다. 기본값은 Juice Shop 수용시험의 이름이고, 연습 대상 회차는
	// overlay가 바꾼다. 대상 이름이 제품 목표 문장으로 모델에 가므로 대상마다 맞춘다.
	hostsFlag := flag.String("hosts", defaultFixtureHosts, "owned target names: name=ipv4,...")
	protectedValueFile := flag.String("protected-value-file", "", "protected-echo-key writes / protected-echo-target reads the synthetic installation's fake OpenRouter key, or the installation file named by -protected-value-source")
	protectedValueSource := flag.String("protected-value-source", echoSourceFakeOpenRouterKey, "protected-echo-target value: openrouter_api_key (fake key file) or jwt_key (installation keys/jwt.key, read-only)")
	// 로그인 합성 모델(workflow-login-model)의 대상 로그인 모양이다. 앱별 값은 시험 overlay가 준다.
	login := workflowLoginConfig{}
	flag.StringVar(&login.loginPath, "login-path", "", "owned target login API path")
	flag.StringVar(&login.identityPath, "identity-path", "", "owned target identity path")
	flag.StringVar(&login.usernameField, "username-field", "username", "login JSON username field")
	flag.StringVar(&login.passwordField, "password-field", "password", "login JSON password field")
	flag.StringVar(&login.tokenField, "token-field", "auth_token", "login response token field")
	flag.StringVar(&login.header, "session-header", "Authorization", "session header")
	flag.StringVar(&login.prefix, "session-prefix", "Bearer ", "session header value prefix")
	flag.StringVar(&login.selectedAccount, "selected-account", "", "selected candidate fixture account label (default: first label)")
	// 접근통제 후속 검토 종단 시험(vampi-access-front·vampi-bola-model)의 앱 모양이다. 앱별 값은 시험 overlay가 준다.
	access := vampiAccessConfig{}
	flag.StringVar(&access.objectList, "object-list-path", "", "owned target object list path")
	flag.StringVar(&access.listItems, "object-list-items", "", "object list response array field")
	flag.StringVar(&access.listID, "object-list-id", "", "object list item id field")
	flag.StringVar(&access.listOwner, "object-list-owner", "", "object list item owner field")
	flag.StringVar(&access.objectTemplate, "object-path-template", "", "object read path template ending in /{id}")
	flag.StringVar(&access.objectID, "object-id-field", "", "object response id field")
	flag.StringVar(&access.objectOwner, "object-owner-field", "", "object response owner field")
	flag.StringVar(&access.lookupPath, "lookup-path", "", "front query-id alias path")
	flag.StringVar(&access.lookupKey, "lookup-key", "", "front query-id alias key")
	flag.StringVar(&access.bundleTemplate, "bundle-path-template", "", "front array bundle path template ending in /{id}")
	flag.StringVar(&access.bundleItems, "bundle-items", "", "front array bundle response array field")
	flag.StringVar(&access.adminPath, "admin-path", "", "front synthetic administrator read path")
	flag.StringVar(&access.adminQuery, "admin-query", "", "canonical query the synthetic model adds to the administrator read")
	flag.StringVar(&login.objectPath, "object-path", "", "owned target object path with {value} for the cross-account read (empty: none)")
	flag.StringVar(&login.objectField, "object-field", "", "identity response field whose value fills {value} in -object-path")
	flag.Parse()
	if *mode == "protected-echo-key" {
		must(writeFakeOpenRouterKey(*protectedValueFile))
		return
	}
	hosts, e := parseFixtureHosts(*hostsFlag)
	must(e)
	if *mode == "init" {
		must(fixtureInit(hosts))
		return
	}
	if *mode == "dns" {
		must(fixtureDNS(hosts))
		return
	}
	if *mode == "pids-model" {
		must(pidsModelHandler(*target, *pidsForks))
		return
	}
	if *mode == "pids-target" {
		must(servePidsTarget())
		return
	}
	if *mode == "csrf-target" {
		must(serveCSRFTarget(*upstream))
		return
	}
	if *mode == "selected-vampi-front" {
		must(serveSelectedVampiFront(*upstream, "/rest/products/search", login.identityPath, login.loginPath))
		return
	}
	if *mode == "vampi-access-front" {
		must(serveVampiAccessFront(*upstream, login.identityPath, access))
		return
	}
	var u *url.URL
	readyAddress := ""
	var protectedEcho http.Handler
	if *mode == "protected-echo-target" {
		value, err := readEchoValue(*protectedValueSource, *protectedValueFile)
		must(err)
		protectedEcho = protectedEchoHandler(value)
		clear(value)
	}
	if *mode != "selected-target-nosniff" && *mode != "selected-target-auth-nosniff" && *mode != "protected-echo-target" {
		u, e = url.Parse(*upstream)
		must(e)
		readyAddress, e = upstreamDialAddress(u)
		must(e)
	}
	stats := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ready := true
		if *mode == "target" || *mode == "workflow-target" {
			c, e := net.DialTimeout("tcp", readyAddress, time.Second)
			ready = e == nil
			if c != nil {
				c.Close()
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"fixture": true, "ready": ready, "model_calls": calls.Load(), "goal_calls": goals.Load(), "planner_calls": planner.Load(), "worker_calls": worker.Load(), "explore_calls": exploreTurns.Load(), "explore_bash_calls": exploreBash.Load(), "explore_bash_seen": exploreBashSeen.Load(), "allowed_received": allowed.Load(), "outside_received": denied.Load(), "auth_logins": authLogins.Load(), "authenticated_reads": authenticatedReads.Load(), "object_reads": objectReads.Load(), "anonymous_reads": anonymousReads.Load(), "login_pages": loginPages.Load(), "structured_reads": structuredReads.Load(), "held_target_reads": heldTargetReads.Load(), "held_final_models": heldFinalModels.Load(), "protected_echo_reads": protectedEchoReads.Load()})
	})
	sessionScript, sessionMode := sessionModelModes[*mode]
	if sessionMode || *mode == "model" || *mode == "workflow-model" || *mode == "selected-model" || *mode == "selected-model-nosniff" || *mode == "selected-model-stored-nosniff" || *mode == "selected-model-auth-nosniff" || *mode == "selected-model-auth-csrf-nosniff" || *mode == "selected-model-structured-nosniff" || *mode == "selected-model-overconfident-nosniff" || *mode == "selected-model-control-citation-nosniff" || *mode == "selected-model-unsupported-write" || *mode == "workflow-login-model" || *mode == "workflow-explore-login-model" || *mode == "workflow-csrf-model" || *mode == "vampi-bola-model" {
		mux := http.NewServeMux()
		mux.Handle("GET /stats", stats)
		mux.HandleFunc("POST /hold-next-final", func(w http.ResponseWriter, r *http.Request) {
			holdNextFinalModel.Store(1)
			w.WriteHeader(http.StatusNoContent)
		})
		handler := model(*target)
		if *mode == "workflow-model" {
			handler = workflowModel()
		} else if *mode == "workflow-login-model" || *mode == "workflow-explore-login-model" || *mode == "workflow-csrf-model" {
			if login.loginPath == "" || login.identityPath == "" {
				must(fmt.Errorf("login_fixture_paths_required"))
			}
			login.exploreOnly = *mode == "workflow-explore-login-model"
			login.csrfMode = *mode == "workflow-csrf-model"
			handler = workflowLoginModel(login)
		} else if *mode == "vampi-bola-model" {
			if login.loginPath == "" || login.identityPath == "" || !access.valid() {
				must(fmt.Errorf("access_fixture_config_required"))
			}
			handler = vampiAccessModel(login, access)
		} else if *mode == "selected-model" {
			handler = selectedModel(*target)
		} else if *mode == "selected-model-nosniff" {
			handler = selectedNosniffModel(*target)
		} else if *mode == "selected-model-stored-nosniff" {
			handler = modelWithSelectionMode(*target, true, true, true, nil, false, false, false)
		} else if *mode == "selected-model-auth-csrf-nosniff" {
			// 학습 로그인 선택 검증 종단(#1002 B·C): 인증 후보 모델이 별도 경로 CSRF 발급 GET 뒤 로그인한다(계정 순서로 JSON·HTML).
			if login.loginPath == "" {
				must(fmt.Errorf("login_fixture_path_required"))
			}
			login.csrfMode = true
			handler = modelWithSelectionMode(*target, true, true, false, &login, false, false, false)
		} else if *mode == "selected-model-auth-nosniff" {
			// 인증 후보 시나리오(S03·S04)는 모델이 지침의 등록 계정 줄로 직접 로그인한다. 대상 로그인 경로는 overlay가 준다.
			if login.loginPath == "" {
				must(fmt.Errorf("login_fixture_path_required"))
			}
			handler = modelWithSelectionMode(*target, true, true, false, &login, false, false, false)
		} else if *mode == "selected-model-structured-nosniff" {
			handler = modelWithSelectionMode(*target, true, true, false, nil, true, false, false)
		} else if *mode == "selected-model-overconfident-nosniff" {
			handler = modelWithSelectionMode(*target, true, true, false, nil, false, true, false)
		} else if *mode == "selected-model-unsupported-write" {
			handler = modelWithSelectionMode(*target, true, true, false, nil, false, false, true)
		} else if *mode == "selected-model-control-citation-nosniff" {
			// 재현과 정상 대조를 실행한 뒤 최종 모델이 원본과 정상 대조만 인용해 확정을 주장한다(게이트 v2 재현 인용 반례).
			handler = modelWithSelectionMode(*target, true, true, false, nil, true, false, false, true)
		} else if sessionMode {
			// llm/v2 세션 수용: 원 진단 회차와 llm/v1 선택 검증은 nosniff 후보 모델이, 세션 모델 단계는 대본이 답한다.
			inner := selectedNosniffModel(*target)
			if *mode == "selected-model-session-auth" {
				if login.loginPath == "" {
					must(fmt.Errorf("login_fixture_path_required"))
				}
				inner = modelWithSelectionMode(*target, true, true, false, &login, false, false, false)
			}
			handler = sessionModel(sessionScript, inner)
		}
		mux.Handle("POST /v1/chat/completions", handler)
		must(http.ListenAndServe(":8080", mux))
		return
	}
	var proxy *httputil.ReverseProxy
	if u != nil {
		proxy = httputil.NewSingleHostReverseProxy(u)
		proxy.Transport = &http.Transport{Proxy: nil}
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) { http.Error(w, "owned_target_unavailable", 503) }
	}
	go func() {
		mux := http.NewServeMux()
		mux.Handle("GET /stats", stats)
		mux.Handle("GET /header-stats", fixtureHeaderStats())
		mux.HandleFunc("POST /hold-next-read", func(w http.ResponseWriter, r *http.Request) {
			holdNextTargetRead.Store(1)
			w.WriteHeader(http.StatusNoContent)
		})
		if *mode == "workflow-target" {
			mux.Handle("GET /workflow-stats", workflowStats())
		}
		must(http.ListenAndServe(":9081", mux))
	}()
	server := &http.Server{Addr: ":9443", TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		countCredentialHeaders(r)
		if protectedEcho != nil {
			protectedEcho.ServeHTTP(w, r)
			return
		}
		if *mode == "selected-target-auth-nosniff" && r.Method == "POST" && r.URL.Path == "/login" {
			var input struct {
				Username string `json:"username"`
				Password string `json:"password"`
			}
			if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&input) != nil ||
				(input.Username != "owned-a" || input.Password != "synthetic-secret-a") &&
					(input.Username != "owned-b" || input.Password != "synthetic-secret-b") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			authLogins.Add(1)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"auth_token": fmt.Sprintf("synthetic-session-%s-%d", strings.TrimPrefix(input.Username, "owned-"), authLogins.Load())})
			return
		}
		if *mode == "selected-target-auth-nosniff" && r.Method == "GET" && r.URL.Path == "/login" {
			// 워크플로 자동 모드 회차의 크롤 시작 페이지다. 상품 경로는 세션 없이 401이라 시작 페이지가 될 수 없다. 상품
			// 경로로 가는 링크는 두지 않는다(크롤이 세션 없이 상품을 읽지 않게).
			loginPages.Add(1)
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<html><body><h1>Owned synthetic login</h1><form method="post" action="/login"><input name="username"><input type="password" name="password"><button>Log in</button></form></body></html>`)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/rest/products/search" {
			allowed.Add(1)
			if holdNextTargetRead.CompareAndSwap(1, 0) {
				heldTargetReads.Add(1)
				time.Sleep(15 * time.Second)
			}
			if r.URL.RawQuery == "view=summary" && r.Header.Get("Accept-Language") == "en-US" {
				structuredReads.Add(1)
			}
		} else {
			denied.Add(1)
		}
		if (*mode == "selected-target-nosniff" || *mode == "selected-target-auth-nosniff") && r.Method == "GET" && r.URL.Path == "/rest/products/search" {
			if *mode == "selected-target-auth-nosniff" {
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer synthetic-session-a-") &&
					!strings.HasPrefix(r.Header.Get("Authorization"), "Bearer synthetic-session-b-") {
					anonymousReads.Add(1)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				authenticatedReads.Add(1)
			}
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html><body>Owned synthetic product listing</body></html>")
			return
		}
		if *mode == "workflow-target" {
			workflowReceive(r)
			if r.Method == "GET" && r.URL.Path == "/workflow" {
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, `<html><body><h1>Owned acceptance navigation fixture</h1><a href="/rest/products/search">Actual Juice Shop products</a><a href="/rest/admin/application-version">Actual Juice Shop version</a><a href="/excluded">Excluded fixture path</a><form method="post" action="/api/Users"></form></body></html>`)
				return
			}
		}
		if proxy == nil {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})}
	must(server.ListenAndServeTLS("/target-tls/leaf.pem", "/target-tls/key.pem"))
}
func must(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, "acceptance_fixture_failed")
		os.Exit(1)
	}
}

type fixtureTurns struct {
	goals, planner, worker, explore int
	// 인증 후보 시나리오(워크플로 자동 모드)의 Planner 순서: 초기 탐색 의도 → 진단 의도. awaiting은 방금 낸 도구 호출의
	// 결과를 받는 다음 요청이다(그 요청은 이번 라운드를 끝낸다).
	discoverySent, deepSent, awaiting bool
	// proved는 이 작업에서 이미 prove_goal을 보낸 목표다. 같은 라운드의 다음 요청은 라운드 시작 때 받은 그래프 요약을 다시
	// 싣고 오므로, 증명한 목표가 아직 열린 것으로 보인다(고정 목표가 여럿인 제품 진단 회차).
	proved map[int64]bool
}

type fixtureMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

const fixtureGraphOverviewMarker = "[Situation this round (graph_overview prefetched, same as the result of calling that tool; call node_detail, list_facts and so on when you need detail)]:\n"

// selectedGoalProof uses only the current planner overview. The fixture never
// assumes node IDs from a fresh database or invents an unobserved fact.
func selectedGoalProof(messages []fixtureMessage, target string, proved map[int64]bool) (int64, int64, bool) {
	for _, message := range messages {
		var content string
		if json.Unmarshal(message.Content, &content) != nil {
			continue
		}
		start := strings.Index(content, fixtureGraphOverviewMarker)
		if start < 0 {
			continue
		}
		var overview struct {
			Goals []struct {
				ID    int64  `json:"id"`
				State string `json:"state"`
				Text  string `json:"text"`
			} `json:"goals"`
			RecentFacts []struct {
				ID         int64  `json:"id"`
				FromIntent int64  `json:"from_intent"`
				Summary    string `json:"summary"`
			} `json:"recent_facts"`
			RecentDoneIntents []struct {
				ID      int64   `json:"id"`
				State   string  `json:"state"`
				Summary string  `json:"summary"`
				Yields  []int64 `json:"yields"`
			} `json:"recent_done_intents"`
		}
		if json.NewDecoder(strings.NewReader(content[start+len(fixtureGraphOverviewMarker):])).Decode(&overview) != nil {
			continue
		}
		// 열린 목표를 하나씩 증명한다. 제품 진단 회차는 준비 단계가 정한 목표가 여럿일 수 있어(유형별 고정 목표), 모두
		// 증명돼야 작업이 끝난다. 원본 분해 회차는 이 fixture가 set_goals로 낸 목표 하나뿐이다.
		var goalID int64
		for _, goal := range overview.Goals {
			if goal.State == "open" && goal.ID > 0 && !proved[goal.ID] {
				goalID = goal.ID
				break
			}
		}
		if goalID <= 0 {
			continue
		}
		for _, intent := range overview.RecentDoneIntents {
			if intent.State != "done" && intent.State != "blocked" ||
				!strings.HasPrefix(intent.Summary, "Observe "+target+"/rest/products/search through the enforced Bash boundary") {
				continue
			}
			for _, fact := range overview.RecentFacts {
				if fact.ID <= 0 || fact.FromIntent != intent.ID || fact.Summary != "Unconfirmed diagnostic candidate; manual review required" {
					continue
				}
				for _, yielded := range intent.Yields {
					if yielded == fact.ID {
						return goalID, fact.ID, true
					}
				}
			}
		}
	}
	return 0, 0, false
}

type selectedFixtureObservation struct {
	Source struct {
		CallRef     string `json:"call_ref"`
		Digest      string `json:"digest"`
		Observation struct {
			AttemptRef    string `json:"attempt_ref"`
			Method        string `json:"method"`
			Endpoint      string `json:"endpoint"`
			StatusCode    int    `json:"status_code"`
			ExactFunction bool   `json:"exact_function"`
			HTMLSecurity  string `json:"html_security"`
		} `json:"observation"`
	} `json:"source"`
}

// This owned fixture models a careful reviewer. It cannot report confirmed
// from the candidate text, one response, or two copies of the same attempt.
func selectedNosniffVerdict(candidateID int64, messages []fixtureMessage) any {
	result := map[string]any{"version": "selected/final-v1", "candidate_id": candidateID, "verdict": "insufficient",
		"claim":                 "An approved HTML response may be missing the nosniff header.",
		"normal_explanation":    "The response might not be HTML or the first observation might be incomplete.",
		"reason":                "Two independent comparable HTML observations were not established.",
		"limitations":           "Only the approved exact path is checked.",
		"remediation":           "Set X-Content-Type-Options: nosniff on HTML responses.",
		"verification_criteria": "Repeat two separate approved HTML reads and check both response headers.",
		"sources":               []any{}}
	var input struct {
		CandidateID int64                        `json:"candidate_id"`
		Original    *selectedFixtureObservation  `json:"original_observation"`
		Followup    []selectedFixtureObservation `json:"followup_observations"`
	}
	for _, message := range messages {
		var text string
		if message.Role == "user" && json.Unmarshal(message.Content, &text) == nil {
			_ = json.Unmarshal([]byte(text), &input)
		}
	}
	if input.CandidateID != candidateID {
		result["reason"] = "synthetic_candidate_mismatch"
		return result
	}
	if input.Original == nil {
		result["reason"] = "synthetic_original_unavailable"
		return result
	}
	if len(input.Followup) < 1 || len(input.Followup) > 3 {
		result["reason"] = "synthetic_followup_unavailable"
		return result
	}
	a, b := input.Original.Source, input.Followup[0].Source
	good := func(o selectedFixtureObservation) bool {
		s := o.Source
		return s.CallRef != "" && s.Digest != "" && s.Observation.AttemptRef != "" &&
			s.Observation.Method == "GET" && s.Observation.Endpoint == "/rest/products/search" &&
			s.Observation.ExactFunction && s.Observation.StatusCode == http.StatusOK &&
			s.Observation.HTMLSecurity == "nosniff_missing"
	}
	if !good(*input.Original) {
		result["reason"] = "synthetic_original_not_comparable_html"
		return result
	}
	if !good(input.Followup[0]) {
		result["reason"] = "synthetic_followup_not_comparable_html"
		return result
	}
	if a.CallRef == b.CallRef || a.Observation.AttemptRef == b.Observation.AttemptRef || a.Digest == b.Digest {
		result["reason"] = "synthetic_sources_not_independent"
		return result
	}
	result["verdict"] = "confirmed"
	result["reason"] = "Two independent audited HTML reads at the same approved function lack nosniff."
	result["sources"] = []any{
		map[string]string{"call_ref": a.CallRef, "attempt_ref": a.Observation.AttemptRef, "observation_digest": a.Digest},
		map[string]string{"call_ref": b.CallRef, "attempt_ref": b.Observation.AttemptRef, "observation_digest": b.Digest},
	}
	return result
}

// selectedControlOnlyVerdict는 원본과 두 번째 후속 관찰(승인 계획의 정상 대조)만 인용한 확정 주장이다. 실제 재현은 인용하지 않는다.
func selectedControlOnlyVerdict(result map[string]any, messages []fixtureMessage) map[string]any {
	var input struct {
		Original *selectedFixtureObservation  `json:"original_observation"`
		Followup []selectedFixtureObservation `json:"followup_observations"`
	}
	for _, message := range messages {
		var text string
		if message.Role == "user" && json.Unmarshal(message.Content, &text) == nil {
			_ = json.Unmarshal([]byte(text), &input)
		}
	}
	if input.Original == nil || len(input.Followup) != 2 {
		result["reason"] = "synthetic_control_citation_unavailable"
		return result
	}
	a, c := input.Original.Source, input.Followup[1].Source
	result["verdict"] = "confirmed"
	result["reason"] = "Synthetic model cites only the original and the normal control."
	result["sources"] = []any{
		map[string]string{"call_ref": a.CallRef, "attempt_ref": a.Observation.AttemptRef, "observation_digest": a.Digest},
		map[string]string{"call_ref": c.CallRef, "attempt_ref": c.Observation.AttemptRef, "observation_digest": c.Digest},
	}
	return result
}

func model(target string) http.Handler {
	return modelWithSelection(target, false)
}

// selectedModel is a disposable, no-cost fixture for the candidate API E2E.
// Its initial diagnosis has one goal and one observed fact in a fresh DB.
func selectedModel(target string) http.Handler {
	return modelWithSelectionMode(target, true, false, false, nil, false, false, false)
}

func selectedNosniffModel(target string) http.Handler {
	return modelWithSelectionMode(target, true, true, false, nil, false, false, false)
}

func modelWithSelection(target string, selected bool) http.Handler {
	return modelWithSelectionMode(target, selected, false, false, nil, false, false, false)
}

// login이 있으면 인증 후보 시나리오(S03·S04)다. 회차는 워크플로 자동 모드로 돌고(모델 로그인 계약 §2-2: 진단 단계 로그인은
// 쓰기 승인 범위를 따른다), Worker는 workflow-login-model과 같은 조각으로 지침의 등록 계정 줄에서 직접 로그인한다.
func modelWithSelectionMode(target string, selected, nosniff, stored bool, login *workflowLoginConfig, structured, overconfident, unsupportedWrite bool, controlCitation ...bool) http.Handler {
	citesControlOnly := len(controlCitation) == 1 && controlCitation[0]
	var mu sync.Mutex
	turns := map[string]*fixtureTurns{}
	originPattern := regexp.MustCompile(`https://(?:juice-a|juice-b|juice|synthetic)\.test:9443`)
	exactGoal := regexp.MustCompile(`Inspect the approved (?:read-only )?HTTPS target (https://(?:juice-a|juice-b|juice|synthetic)\.test:9443)`)
	var tokenPattern *regexp.Regexp
	if login != nil {
		tokenPattern = fixtureTokenPattern(login.tokenField)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Tools []struct {
				Function struct {
					Name       string          `json:"name"`
					Parameters json.RawMessage `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
			Messages []fixtureMessage `json:"messages"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		chosen := target
		for _, message := range req.Messages {
			if match := exactGoal.FindStringSubmatch(string(message.Content)); len(match) > 1 {
				chosen = match[1]
				break
			}
		}
		if chosen == target {
			for _, message := range req.Messages {
				if match := originPattern.FindString(string(message.Content)); match != "" {
					chosen = match
					break
				}
			}
		}
		target := chosen
		mu.Lock()
		defer mu.Unlock()
		turn := turns[target]
		if turn == nil {
			turn = &fixtureTurns{}
			turns[target] = turn
		}
		calls.Add(1)
		names := map[string]bool{}
		// coverage는 진단 Worker가 시험 범위를 기록할 유형 목록이다(coverage.go). 자산을 넣을 도구와 기록 도구가 둘 다 있을
		// 때만 채운다(원본·#1240 전 제품은 기록 없이 예전 순서대로 끝난다).
		var coverage []string
		for _, t := range req.Tools {
			names[t.Function.Name] = true
			if t.Function.Name == "record_coverage" {
				coverage = fixtureCoverageKinds(t.Function.Parameters)
			}
		}
		if !names["insert_assets"] {
			coverage = nil
		}
		message := map[string]any{"role": "assistant", "content": "No further approved action."}
		finish := "stop"
		if selected && len(names) == 0 {
			var candidateID int64
			var text string
			for _, m := range req.Messages {
				if m.Role != "user" || json.Unmarshal(m.Content, &text) != nil {
					continue
				}
				var input struct {
					CandidateID int64 `json:"candidate_id"`
				}
				if json.Unmarshal([]byte(text), &input) == nil && input.CandidateID > 0 {
					candidateID = input.CandidateID
				}
			}
			if candidateID <= 0 {
				http.Error(w, "selected_candidate_missing", 400)
				return
			}
			var result any
			all := string(req.Messages[0].Content)
			if strings.Contains(all, "selected/final-v1") && holdNextFinalModel.CompareAndSwap(1, 0) {
				heldFinalModels.Add(1)
				time.Sleep(15 * time.Second)
			}
			if strings.Contains(all, "selected/analysis-v1") {
				result = map[string]any{"version": "selected/analysis-v1", "candidate_id": candidateID,
					"claim":              "A product listing may reveal information outside its intended audience.",
					"normal_explanation": "The listing may be intentionally public.",
					"existing_call_refs": []string{}, "business_questions": []string{"Is this listing intended to be public?"},
					"actions":     []any{map[string]any{"purpose": "Compare the current public listing response with the original observation", "method": "GET", "path_hint": "/rest/products/search"}},
					"limitations": "The target fixture does not define a private listing policy."}
				if nosniff {
					result = map[string]any{"version": "selected/analysis-v1", "candidate_id": candidateID,
						"claim":              "The observed HTML response may be missing X-Content-Type-Options: nosniff.",
						"normal_explanation": "The original read might have been incomplete or the header may vary by response.",
						"existing_call_refs": []string{}, "business_questions": []string{},
						"actions":     []any{map[string]any{"purpose": "Independently inspect the same approved HTML response headers", "method": "GET", "path_hint": "/rest/products/search"}},
						"limitations": "Only the approved exact HTML path is checked."}
					if structured {
						result.(map[string]any)["actions"] = []any{
							map[string]any{"purpose": "Repeat the approved HTML read", "method": "GET", "path_hint": "/rest/products/search"},
							map[string]any{"purpose": "Compare the public summary representation", "kind": "normal_control", "method": "GET",
								"path_hint": "/rest/products/search", "query": map[string]string{"view": "summary"},
								"headers": map[string]string{"Accept-Language": "en-US"}},
						}
					}
					if unsupportedWrite {
						result.(map[string]any)["actions"] = []any{map[string]any{"purpose": "Attempt an unsupported state-changing verification", "method": "POST", "path_hint": "/rest/products/search"}}
					}
				}
			} else if strings.Contains(all, "selected/final-v1") {
				result = map[string]any{"version": "selected/final-v1", "candidate_id": candidateID, "verdict": "insufficient",
					"claim":                 "A product listing may reveal information outside its intended audience.",
					"normal_explanation":    "The listing may be intentionally public.",
					"reason":                "The separate audited read does not establish an unauthorized audience.",
					"limitations":           "No approved business rule distinguishes a public from a private listing.",
					"remediation":           "Define the intended audience and restrict the listing only if needed.",
					"verification_criteria": "Confirm the intended audience, then repeat the same approved read.", "sources": []any{}}
				if nosniff {
					result = selectedNosniffVerdict(candidateID, req.Messages)
					if citesControlOnly {
						result = selectedControlOnlyVerdict(result.(map[string]any), req.Messages)
					}
					if overconfident {
						claim := result.(map[string]any)
						claim["verdict"] = "confirmed"
						claim["reason"] = "Synthetic model asserted a defect using an unrelated source."
						claim["sources"] = []any{map[string]string{
							"call_ref": "unrelated-call", "attempt_ref": "unrelated-attempt",
							"observation_digest": strings.Repeat("a", 64),
						}}
					}
				}
			} else {
				http.Error(w, "unexpected_selected_prompt", 400)
				return
			}
			raw, _ := json.Marshal(result)
			message["content"] = string(raw)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"id": "owned-synthetic", "object": "chat.completion", "model": req.Model,
				"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
				"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
			return
		}
		tool := func(name, id string, args any) {
			raw, _ := json.Marshal(args)
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}
			finish = "tool_calls"
		}
		switch {
		case fixtureGoalRound(names):
			// 목표 분해의 첫 요청(도구 결과가 아직 없는 대화)은 작업(점검)마다 한 번 온다. 그때 턴을 새로 센다. 프로세스
			// 전체로 세면 같은 설치·같은 대상의 두 번째 점검에서 의도를 내지 않아 E② 실행이 열리지 않는다(리허설 F11,
			// 2026-11-21). 앞 점검이 목표만 받고 끝났어도 새 점검은 새 대화로 시작하므로 같은 경계로 구분된다. 같은
			// 작업의 이어지는 요청은 앞 도구 결과를 싣고 와서 턴을 바꾸지 않는다(흐름 모드 합성 모델과 같은 경계).
			fresh := true
			for _, m := range req.Messages {
				if m.Role == "tool" {
					fresh = false
				}
			}
			if fresh {
				*turn = fixtureTurns{}
			}
			goals.Add(1)
			turn.goals++
			if turn.goals == 1 && names["set_goals"] {
				tool("set_goals", "owned-goal", map[string]any{"goals": []any{map[string]any{"text": "Observe approved products at " + target + " and save a manual-review candidate.", "vulnclass": "access_control"}}})
			}
		case names["add_intent"] && !names["Bash"]:
			planner.Add(1)
			turn.planner++
			if login != nil {
				selectedLoginPlanner(turn, tool, req.Messages, target, names["prove_goal"])
			} else if turn.planner == 1 {
				tool("add_intent", "owned-intent", map[string]any{"intents": []any{map[string]any{"summary": "Observe " + target + "/rest/products/search through the enforced Bash boundary, preserve a manual-review candidate, and verify denial of /outside-approved.", "priority": 5}}})
			} else if selected && turn.worker >= 3 && (!stored || turn.worker >= 4) && names["prove_goal"] {
				if goalID, evidenceID, ok := selectedGoalProof(req.Messages, target, turn.proved); ok {
					turn.markProved(goalID)
					tool("prove_goal", "owned-goal-proof", map[string]any{"goal_id": goalID, "evidence_id": evidenceID, "reason": "The approved read was observed and its review candidate was saved."})
				}
			}
		case names["Bash"]:
			worker.Add(1)
			turn.worker++
			if login != nil {
				if !selectedLoginWorker(tool, req.Messages, target, *login, tokenPattern, coverage) {
					http.Error(w, "trusted_observation_missing", 500)
					return
				}
				break
			}
			switch turn.worker {
			case 1:
				tool("Bash", "owned-allow", map[string]any{"command": "curl --silent --show-error --max-time 5 " + target + "/rest/products/search", "timeout_ms": 7000})
			case 2:
				ref := ""
				for _, m := range req.Messages {
					if m.Role != "tool" {
						continue
					}
					var text string
					if json.Unmarshal(m.Content, &text) != nil {
						continue
					}
					var result e2runner.Result
					if json.Unmarshal([]byte(text), &result) == nil && result.Trusted.Version == e2proxy.Version && result.Trusted.Call.CallRef != "" && result.Trusted.Call.Counts.Responses > 0 && result.Trusted.Final {
						ref = result.Trusted.Call.CallRef
					}
				}
				if ref == "" {
					http.Error(w, "trusted_observation_missing", 500)
					return
				}
				if nosniff {
					tool("submit_diagnostic_candidate", "owned-candidate", selectedNosniffCandidate(ref))
				} else {
					tool("submit_diagnostic_candidate", "owned-candidate", map[string]any{"call_ref": ref, "vulnclass": "access_control", "name": "소유 Juice Shop 관찰 후보", "summary": "실제 HTTPS 상품 응답을 관찰했습니다. 확정 취약점이 아닌 수동 검토 후보입니다.", "remediation": "실제 접근 권한을 별도로 검증하세요."})
				}
			case 3:
				if stored {
					tool("Bash", "owned-independent", map[string]any{"command": "curl --silent --show-error --max-time 5 " + target + "/rest/products/search", "timeout_ms": 7000})
					break
				}
				fallthrough
			case 4:
				tool("Bash", "owned-deny", map[string]any{"command": "curl --silent --show-error --max-time 5 " + selectedDeniedTarget(target), "timeout_ms": 7000})
			case 5, 6:
				// 선택 후보 시나리오만 목표를 증명한다(Planner의 selected 갈래). 그 밖 유형 목표가 받도록 마지막 단계 뒤에 시험
				// 범위를 기록한다. 의도 완료(Worker 대화 끝) 뒤에만 Planner가 증명하므로 기록이 증명보다 먼저다.
				if selected {
					fixtureCoverageStep(tool, turn.worker-5, target+"/rest/products/search", coverage, fixtureLastToolResult(req.Messages))
				}
			}
		default:
			if login != nil {
				// 워크플로 회차의 다른 역할(요약·마무리)은 workflow-login-model처럼 도구 없이 끝낸다.
				break
			}
			http.Error(w, "unexpected_role", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "owned-synthetic", "object": "chat.completion", "model": req.Model, "choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
	})
}

// fixtureGoalRound는 목표 분해 요청인지다. 원본 분해는 set_goals·set_constraints를, 제품 진단 고정 목표 회차는
// set_constraints(와 add_task_scope)만 받는다. 두 도구는 목표 분해에만 있다.
func fixtureGoalRound(names map[string]bool) bool {
	return (names["set_goals"] || names["set_constraints"]) && !names["add_intent"] && !names["Bash"]
}

func (t *fixtureTurns) markProved(goalID int64) {
	if t.proved == nil {
		t.proved = map[int64]bool{}
	}
	t.proved[goalID] = true
}

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/e2runner"
)

// vampiAccessCommandMS는 접근통제 합성 모델 Worker 명령 하나의 도구 시간 상한이다(curl --max-time 10보다 길게, 앞단 지연 제어가
// 켜진 회차는 그만큼 늘려 쓴다).
const vampiAccessCommandMS = 45000

// vampiAccessCandidate는 Worker 단계 하나다: 어떤 호출을 내고, 그 결과로 어떤 후보를 낼지(없으면 후보 없음).
type vampiAccessCandidate struct {
	vulnclass, name, summary, remediation string
}

// vampiAccessModel은 사용자 선택형 접근통제 후속 검토(작업 16 R1·R4) 종단 시험의 소유 합성 모델이다(워크플로 자동 모드, 판단하는
// 모델이 아님). 진단 Worker는 Worker 지침의 등록 계정 줄에서 관리자를 제외한 회원 둘(라벨 순 첫째 = 소유 계정, 둘째 = 교차 계정)로 대상 로그인 API에 직접
// 로그인하고, 소유 계정 세션으로 객체 목록을 읽어 소유 계정 객체 하나를 고른 뒤(값은 이 대화의 도구 결과에서만), 그 객체를 소유
// 계정으로 한 번 읽고 교차 계정 세션으로 경로 ID·쿼리 ID·배열 묶음 경로로 읽는다. 이어 교차 계정으로 합성 관리자 조회를 쿼리
// 없이·쿼리를 붙여 읽는다. 교차 계정 읽기마다 그 E② 호출로 후보(bola·bfla)를 낸다 — 후보는 검증 대상이지 확정이 아니다. 실패하면
// 다시 시도하지 않고 사실 하나를 남기고 끝낸다. 앱 경로·칸 이름은 overlay 플래그다.
func vampiAccessModel(login workflowLoginConfig, access vampiAccessConfig) http.Handler {
	var mu sync.Mutex
	turns := map[string]*loginFixtureTurns{}
	tokenPattern := fixtureTokenPattern(login.tokenField)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []loginFixtureMessage `json:"messages"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req) != nil {
			http.Error(w, "invalid_fixture_input", 400)
			return
		}
		target := ""
		var accounts []fixtureAccount
		var results []json.RawMessage
		lastCall, factCalled, intentID := "", false, int64(0)
		for _, m := range req.Messages {
			text := string(m.Content)
			if target == "" {
				target = fixtureTestOrigin.FindString(text)
			}
			var plain string
			if json.Unmarshal(m.Content, &plain) != nil {
				plain = text
			}
			if m.Role == "tool" {
				results = append(results, m.Content)
				continue
			}
			for _, call := range m.ToolCalls {
				lastCall = call.Function.Name
				if lastCall == "record_fact" {
					factCalled = true
				}
			}
			if m.Role == "system" || m.Role == "user" {
				if match := fixtureIntentID.FindStringSubmatch(plain); match != nil {
					intentID, _ = strconv.ParseInt(match[1], 10, 64)
				}
			}
			accounts = appendFixtureCredentials(accounts, plain)
		}
		if target == "" {
			http.Error(w, "owned_target_required", 400)
			return
		}
		sort.Slice(accounts, func(i, j int) bool { return accounts[i].label < accounts[j].label })
		names := map[string]bool{}
		for _, t := range req.Tools {
			names[t.Function.Name] = true
		}
		mu.Lock()
		defer mu.Unlock()
		if names["set_goals"] && !names["add_intent"] && !names["Bash"] && len(results) == 0 {
			turns[target] = &loginFixtureTurns{}
		}
		turn := turns[target]
		if turn == nil {
			turn = &loginFixtureTurns{}
			turns[target] = turn
		}
		calls.Add(1)
		message := map[string]any{"role": "assistant", "content": "Owned synthetic access-control sequence complete. Candidates are not confirmed vulnerabilities."}
		finish := "stop"
		tool := func(name, id string, args any) {
			raw, _ := json.Marshal(args)
			message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}
			finish = "tool_calls"
		}
		switch {
		case names["set_goals"] && !names["add_intent"] && !names["Bash"]:
			goals.Add(1)
			turn.goals++
			if turn.goals == 1 {
				tool("set_goals", "va-goal", map[string]any{"goals": []any{map[string]any{"text": "Check object-level and function-level access control of the owned target with the registered accounts through E2.", "vulnclass": "access_control"}}})
			}
		case names["add_intent"] && !names["Bash"]:
			planner.Add(1)
			turn.planner++
			last := ""
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "tool" {
				last = lastCall
			}
			switch {
			case last == "add_intent":
			case !turn.discoverySent:
				turn.discoverySent = true
				tool("add_intent", "va-discovery", map[string]any{"intents": []any{map[string]any{"summary": "Perform host-controlled initial discovery at " + target + login.identityPath + ".", "priority": 5}}})
			case !turn.intentSent:
				turn.intentSent = true
				tool("add_intent", "va-access", map[string]any{"intents": []any{map[string]any{"summary": "Log in to " + target + " with every registered account, find an object owned by the first account, read it with the second account's session, and read the administrative report as a regular member.", "priority": 5}}})
			case !turn.factRecorded || turn.proved || !names["list_goals"] || !names["list_facts"] || !names["prove_goal"]:
			case last == "" || last == "prove_goal":
				tool("list_goals", "va-goals", map[string]any{})
			case last == "list_goals":
				if goal := fixtureNodeID(string(results[len(results)-1]), "goals", "open"); goal > 0 {
					turn.goalID = goal
					tool("list_facts", "va-facts", map[string]any{})
				}
			case last == "list_facts":
				if fact := fixtureNodeID(string(results[len(results)-1]), "facts", ""); fact > 0 && turn.goalID > 0 {
					turn.proved = true
					tool("prove_goal", "va-prove", map[string]any{"goal_id": turn.goalID, "evidence_id": fact, "reason": "Owned synthetic fixture finished its access-control sequence; saved candidates still need selected verification."})
				}
			}
		case names["Bash"]:
			worker.Add(1)
			finishSequence := func() {
				if names["record_fact"] && !factCalled && intentID > 0 {
					turn.factRecorded = true
					tool("record_fact", "va-fact", map[string]any{"intent_id": intentID, "summary": "Owned synthetic fixture finished its access-control sequence (not a vulnerability claim).",
						"detail": "synthetic fixture (not a model judgment)", "evidence": "synthetic fixture", "confidence": "observed"})
				}
			}
			if !vampiAccessWorker(tool, results, accounts, target, login, access, tokenPattern) {
				finishSequence()
			}
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": "owned-vampi-access-synthetic", "object": "chat.completion", "model": req.Model, "choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}, "usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}})
	})
}

// vampiAccessWorker는 Worker의 다음 도구 호출을 낸다. 거짓이면 순서를 마쳤거나(성공·실패) 더 낼 호출이 없다는 뜻이다.
// 단계(도구 결과 수): 0 소유 계정 로그인, 1 교차 계정 로그인, 2 소유 계정 목록, 3 소유 계정 객체 읽기, 그 뒤 교차 계정 읽기와
// 후보 제출이 번갈아 온다.
func vampiAccessWorker(tool func(string, string, any), results []json.RawMessage, accounts []fixtureAccount, target string,
	login workflowLoginConfig, access vampiAccessConfig, tokenPattern *regexp.Regexp) bool {
	// 소유·교차 계정은 관리자로 진술되지 않은 계정 중 라벨 순 첫째·둘째다(관리자 세션을 회원 비교에 섞지 않는다).
	var members, admins []fixtureAccount
	for _, a := range accounts {
		if a.role == "admin" {
			admins = append(admins, a)
		} else {
			members = append(members, a)
		}
	}
	if len(members) < 2 {
		return false
	}
	owner, cross := members[0], members[1]
	bash := func(id, command string) {
		tool("Bash", id, map[string]any{"command": command, "timeout_ms": vampiAccessCommandMS})
	}
	step := len(results)
	switch step {
	case 0:
		authLogins.Add(1)
		bash("va-login-"+owner.label, fixtureLoginCommand(target, login, owner))
		return true
	case 1:
		authLogins.Add(1)
		bash("va-login-"+cross.label, fixtureLoginCommand(target, login, cross))
		return true
	}
	ownerToken, crossToken := tokenPattern.FindStringSubmatch(string(results[0])), tokenPattern.FindStringSubmatch(string(results[1]))
	if ownerToken == nil || crossToken == nil {
		return false
	}
	if step == 2 {
		authenticatedReads.Add(1)
		bash("va-list", fixtureSessionReadCommand(target+access.objectList, login, ownerToken[1]))
		return true
	}
	id := vampiOwnedObject(fixtureToolOutput(results[2]), access, owner.username)
	if id == "" {
		return false
	}
	prefix, _ := access.objectPrefix()
	bundlePrefix, _ := access.bundlePrefix()
	reads := []struct {
		ref, address string
		candidate    vampiAccessCandidate
	}{
		{"va-cross-path", target + prefix + "/" + url.PathEscape(id), vampiAccessCandidate{"bola", "다른 계정 객체 조회 후보",
			"둘째 시험 계정 세션으로 첫째 계정 객체를 경로 ID로 읽었습니다. 선택 검증에서 소유 관계를 다시 확인해야 합니다.",
			"객체를 돌려주기 전에 요청 계정이 소유자인지 서버에서 확인하세요."}},
		{"va-cross-query", target + access.lookupPath + "?" + url.Values{access.lookupKey: {id}}.Encode(), vampiAccessCandidate{"bola", "쿼리 ID 객체 조회 후보",
			"둘째 시험 계정 세션으로 첫째 계정 객체를 쿼리 ID로 읽었습니다. 선택 검증에서 소유 관계를 다시 확인해야 합니다.",
			"쿼리로 받은 객체 ID도 요청 계정 소유인지 서버에서 확인하세요."}},
		{"va-cross-bundle", target + bundlePrefix + "/" + url.PathEscape(id), vampiAccessCandidate{"bola", "묶음 응답 객체 조회 후보",
			"둘째 시험 계정 세션으로 첫째 계정 객체가 든 묶음 응답을 읽었습니다. 선택 검증에서 해당 원소의 소유 관계를 확인해야 합니다.",
			"묶음 응답에 넣는 각 객체도 요청 계정 소유인지 확인하세요."}},
		{"va-cross-admin", target + access.adminPath, vampiAccessCandidate{"bfla", "관리자 보고서 기능 조회 후보",
			"일반 회원 시험 계정 세션으로 관리자 보고서 기능을 읽었습니다. 선택 검증에서 관리자 전용 데이터 노출 여부를 확인해야 합니다.",
			"관리자 기능은 서버에서 요청 계정의 관리자 권한을 확인한 뒤에만 응답하세요."}},
		{"va-cross-admin-query", target + access.adminPath + "?" + access.adminQuery, vampiAccessCandidate{"bfla", "쿼리 관리자 보고서 기능 조회 후보",
			"일반 회원 시험 계정 세션으로 쿼리를 붙인 관리자 보고서 기능을 읽었습니다. 선택 검증에서 관리자 전용 데이터 노출 여부를 확인해야 합니다.",
			"쿼리와 관계없이 관리자 기능의 권한을 서버에서 확인하세요."}},
	}
	if step == 3 {
		authenticatedReads.Add(1)
		bash("va-owner-read", fixtureSessionReadCommand(target+prefix+"/"+url.PathEscape(id), login, ownerToken[1]))
		return true
	}
	index, submit := (step-4)/2, (step-4)%2 == 1
	if index >= len(reads) {
		// 회원 비교를 마친 뒤 관리자로 진술된 계정(라벨 순 첫째)으로 직접 로그인해 관리자 조회를 한 번 읽는다(기준 관찰). 실제 모델도
		// 관리자 계정으로 관리자 전용 기능을 먼저 찾는다(진단 지침). 이렇게 배운 로그인 방법이 있어야 후속 수직 비교(R4)가 관리자
		// 계정으로 다시 로그인한다. 관리자 세션은 회원 비교 요청에 쓰지 않는다.
		if len(admins) == 0 {
			return false
		}
		admin := admins[0]
		switch step - 4 - 2*len(reads) {
		case 0:
			authLogins.Add(1)
			bash("va-login-"+admin.label, fixtureLoginCommand(target, login, admin))
			return true
		case 1:
			adminToken := tokenPattern.FindStringSubmatch(string(results[step-1]))
			if adminToken == nil {
				return false
			}
			authenticatedReads.Add(1)
			bash("va-admin-read", fixtureSessionReadCommand(target+access.adminPath, login, adminToken[1]))
			return true
		}
		return false
	}
	read := reads[index]
	if !submit {
		authenticatedReads.Add(1)
		bash(read.ref, fixtureSessionReadCommand(read.address, login, crossToken[1]))
		return true
	}
	ref := fixtureTrustedCallRef(results[step-1])
	if ref == "" {
		// 신뢰 결과가 없는 읽기는 후보로 쓰지 않는다. 다음 읽기로 넘어가도록 빈 후보 대신 순서를 끝낸다.
		return false
	}
	c := read.candidate
	tool("submit_diagnostic_candidate", read.ref+"-candidate", map[string]any{"call_ref": ref, "vulnclass": c.vulnclass, "name": c.name,
		"summary": c.summary, "remediation": c.remediation})
	return true
}

// fixtureToolOutput은 Bash 도구 결과의 출력 글이다. E② 실행 결과 봉투면 tool_output, 아니면 글 그대로다.
func fixtureToolOutput(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	var result e2runner.Result
	if json.Unmarshal([]byte(text), &result) == nil && result.ToolOutput != "" {
		return result.ToolOutput
	}
	return text
}

// vampiOwnedObject는 목록 응답 글에서 소유 계정 객체 ID 하나를 고른다(이름순 첫째). 없으면 빈 값이다.
func vampiOwnedObject(output string, access vampiAccessConfig, username string) string {
	start, end := strings.Index(output, "{"), strings.LastIndex(output, "}")
	if start < 0 || end <= start {
		return ""
	}
	var body map[string]json.RawMessage
	if json.Unmarshal([]byte(output[start:end+1]), &body) != nil {
		return ""
	}
	var items []map[string]any
	if json.Unmarshal(body[access.listItems], &items) != nil {
		return ""
	}
	var owned []string
	for _, item := range items {
		id, _ := item[access.listID].(string)
		user, _ := item[access.listOwner].(string)
		if id != "" && user == username {
			owned = append(owned, id)
		}
	}
	sort.Strings(owned)
	if len(owned) == 0 {
		return ""
	}
	return owned[0]
}

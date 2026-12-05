package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/pathmask"
	"github.com/Autumn-27/artex/server"
)

// 작업대 실데이터 읽기 API(docs/contracts/workbench-live-data.md §3·§4). 실행 결속 디렉터리(runs/<job>)에 남은 정책
// 파일과 전송 통제 감사 기록을 읽어 표시용으로 투영한다. 작업 결속(AuthorizeTask)을 확인한 뒤에만 부른다. 키·자격·CA·
// helper·상태 디렉터리 경로와 명령 원문·URL·헤더·본문은 내보내지 않는다.
const (
	controlPolicyViewFormat = "abc2lab.control-policy-view/v1"
	e2FlowViewFormat        = "abc2lab.e2-flow-view/v1"
	// e2FlowJournalNone은 실행은 결속됐지만 E② 저널이 아직 없는 e2-flow의 저널 상태다(verified·invalid와 따로).
	e2FlowJournalNone = "none"
	// e2FlowTailCalls는 처음 조회(after 없음)에 주는 최근 호출 수, e2FlowPageEvents는 이어 받기 한 번의 사건 수다.
	e2FlowTailCalls  = 200
	e2FlowPageEvents = 1000
	maxRunAuditKey   = 4 << 10
	maxRunAuthority  = 64 << 10
	// maxRunAttemptPatterns는 표시용 시도 경로 패턴 파일의 읽기 상한이다. 넘으면 패턴 없이 보인다.
	maxRunAttemptPatterns = 4 << 20
	// maxAttemptPatternBytes는 이전 버전 가림 패턴 하나의 상한이다(원문 경로 상한 server.ObservedPathMaxBytes와 같다).
	maxAttemptPatternBytes = server.ObservedPathMaxBytes
)

// liveDataView는 task 경로가 작업대 실데이터 읽기 API인지다("control-policy"·"e2-flow", 아니면 "").
func liveDataView(path string) string {
	tail, ok := strings.CutPrefix(path, "/api/tasks/")
	if !ok {
		return ""
	}
	parts := strings.Split(tail, "/")
	switch {
	case len(parts) == 2 && (parts[1] == "control-policy" || parts[1] == "e2-flow" || parts[1] == accountCoverageView):
		return parts[1]
	case len(parts) == 3 && parts[1] == "e2-flow" && parts[2] == "requests":
		return e2RequestsView
	case len(parts) == 5 && parts[1] == "e2-flow" && parts[2] == "requests":
		return e2RequestView
	}
	return ""
}

var errRunNotBound = errors.New("run_not_bound")

type controlPolicyRule struct {
	Ref          string   `json:"ref"`
	Purpose      string   `json:"purpose"`
	Origin       string   `json:"origin"`
	ConnectIP    string   `json:"connect_ip"`
	PathMatch    string   `json:"path_match,omitempty"`
	PathPrefix   string   `json:"path_prefix"`
	PathScopeRef string   `json:"path_scope_ref"`
	Methods      []string `json:"methods"`
	TLSPinned    bool     `json:"tls_pinned"`
}

type controlPolicyLimits struct {
	MaxRequests          uint64 `json:"max_requests"`
	MaxAttempts          uint64 `json:"max_attempts"`
	MaxConcurrent        int    `json:"max_concurrent"`
	MaxBodyBytes         int64  `json:"max_body_bytes"`
	MaxResponseBodyBytes int64  `json:"max_response_body_bytes"`
	RequestTimeoutMS     int64  `json:"request_timeout_ms"`
	// E③ 확정 단계 몫. 실행 정책에 칸이 있으면(0 포함) 그대로 싣고, 없는 이전 회차는 칸을 빼서 0과 구분한다.
	E3ConfirmationRequests  *uint64 `json:"e3_confirmation_requests,omitempty"`
	E3ConfirmationTimeoutMS *int64  `json:"e3_confirmation_timeout_ms,omitempty"`
}

type controlPolicyView struct {
	Format                  string              `json:"format"`
	PolicyRef               string              `json:"policy_ref"`
	PolicyRevision          string              `json:"policy_revision"`
	PolicyFingerprintSHA256 string              `json:"policy_fingerprint_sha256,omitempty"`
	ApprovalMode            string              `json:"approval_mode"`
	HeaderMode              string              `json:"header_mode"`
	ValidFrom               time.Time           `json:"valid_from"`
	ValidUntil              time.Time           `json:"valid_until"`
	Rules                   []controlPolicyRule `json:"rules"`
	Limits                  controlPolicyLimits `json:"limits"`
	Accounts                []string            `json:"accounts"`
	AuditBound              bool                `json:"audit_bound"`
}

// runBinding은 한 실행의 결속 디렉터리를 연 것이다. 정책 파일은 운영자 승인(authority.json)의 해시와 같아야 한다.
type runBinding struct {
	root        *os.Root
	dir         string
	policy      server.E2HTTPFilePolicy
	taskID      int64
	fingerprint string
}

func openRunBinding(runsDir, jobID string) (*runBinding, error) {
	if !managementReference.MatchString(jobID) || filepath.Base(jobID) != jobID {
		return nil, errRunNotBound
	}
	parent, err := os.OpenRoot(runsDir)
	if err != nil {
		return nil, errRunNotBound
	}
	defer parent.Close()
	root, err := parent.OpenRoot(jobID)
	if err != nil {
		return nil, errRunNotBound
	}
	raw, err := readRunFile(root, "policy.json", e2config.MaxPolicyBytes)
	if err != nil {
		_ = root.Close()
		return nil, errRunNotBound
	}
	authorityRaw, err := readRunFile(root, "authority.json", maxRunAuthority)
	var approval server.FirstDiagnosisHTTPApproval
	if err != nil || e2config.StrictJSON(authorityRaw, &approval) != nil || urlSHA(raw) != approval.PolicySHA256 {
		_ = root.Close()
		return nil, errPreparation
	}
	// 실행 factory가 받는 형식 그대로 읽는다(닫힌 형식·집행 의미·감사 키 pin, 진단 워크플로 칸·작업대 승인 방식 포함).
	// 평가 단독 E② 서비스용 검증기는 워크플로 칸을 몰라 AI 자동 워크플로 실행을 늘 거부했다(11/13 실제 점검 409).
	policy, fingerprint, err := server.ValidateE2HTTPRunPolicyDocument(raw)
	if err != nil {
		_ = root.Close()
		return nil, errPreparation
	}
	// 자격 pin 규칙이 있으면 지문에 헤더 이름이 들어가 pin 파일 없이는 실행과 같은 값을 못 낸다. 그때는 비운다.
	for _, rule := range policy.Rules {
		if rule.Credentials != nil {
			fingerprint = ""
		}
	}
	return &runBinding{root: root, dir: filepath.Join(runsDir, jobID), policy: policy, taskID: approval.TaskID, fingerprint: fingerprint}, nil
}

func (b *runBinding) Close() error { return b.root.Close() }

func readRunFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errPreparation
	}
	return raw, nil
}

func controlPolicyOf(b *runBinding) controlPolicyView {
	p := b.policy
	view := controlPolicyView{Format: controlPolicyViewFormat, PolicyRef: p.PolicyRef, PolicyRevision: p.PolicyRevision, ApprovalMode: string(p.ApprovalMode), HeaderMode: string(p.HeaderMode),
		ValidFrom: p.ValidFrom, ValidUntil: p.ValidUntil, Rules: []controlPolicyRule{}, Accounts: []string{},
		Limits: controlPolicyLimits{MaxRequests: p.MaxRequests, MaxAttempts: p.Limits.MaxAttempts, MaxConcurrent: p.Limits.MaxConcurrent, MaxBodyBytes: p.Limits.MaxBodyBytes,
			MaxResponseBodyBytes: p.Limits.MaxResponseBodyBytes, RequestTimeoutMS: p.Limits.RequestTimeoutMS,
			E3ConfirmationRequests: p.Limits.E3ConfirmationRequests, E3ConfirmationTimeoutMS: p.Limits.E3ConfirmationTimeoutMS},
		AuditBound: p.AuditKey.File != "" && urlDigestValid(p.AuditKey.SHA256)}
	if view.Limits.MaxResponseBodyBytes == 0 {
		// 전달 상한을 따로 정하지 않은 정책은 요청 본문 상한을 같이 쓴다(C16 결정안 3).
		view.Limits.MaxResponseBodyBytes = p.Limits.MaxBodyBytes
	}
	view.PolicyFingerprintSHA256 = b.fingerprint
	for _, r := range p.Rules {
		view.Rules = append(view.Rules, controlPolicyRule{Ref: r.Ref, Purpose: r.Purpose, Origin: r.Origin, ConnectIP: r.ConnectIP, PathPrefix: r.PathPrefix, PathMatch: r.PathMatch,
			PathScopeRef: r.PathScopeRef, Methods: append([]string{}, r.Methods...), TLSPinned: r.TLSSPKISHA256 != ""})
	}
	if p.Auth != nil {
		for _, a := range p.Auth.Accounts {
			view.Accounts = append(view.Accounts, a.Label)
		}
	}
	return view
}

type e2FlowAttempt struct {
	AttemptID         string    `json:"attempt_id"`
	Index             uint64    `json:"index"`
	Sequence          uint64    `json:"sequence"`
	Stage             string    `json:"stage"`
	Method            string    `json:"method"`
	RuleRef           string    `json:"rule_ref"`
	PathPattern       string    `json:"path_pattern"`
	Decision          string    `json:"decision"`
	Reason            string    `json:"reason"`
	ForwardAttempted  bool      `json:"forward_attempted"`
	RequestWritten    bool      `json:"request_written"`
	ResponseReceived  bool      `json:"response_received"`
	ResponseComplete  bool      `json:"response_complete"`
	StatusCode        int       `json:"status_code"`
	ResponseTruncated bool      `json:"response_truncated"`
	At                time.Time `json:"at"`
	// LoginRefusal은 로그인 시도 판정기가 보내기 전에 막은 고정 사유다(policy_denied 결과 행만, 계약 §4.2). 결속을 확인하지
	// 못하면 없다.
	LoginRefusal string `json:"login_refusal,omitempty"`
}

type e2FlowCall struct {
	CallRef     string          `json:"call_ref"`
	IntentID    int64           `json:"intent_id"`
	Closed      bool            `json:"closed"`
	ClosedIndex uint64          `json:"closed_index,omitempty"`
	Attempts    []e2FlowAttempt `json:"attempts"`
}

type e2FlowCounts struct {
	Attempts         int `json:"attempts"`
	Allowed          int `json:"allowed"`
	Denied           int `json:"denied"`
	Unsupported      int `json:"unsupported"`
	ForwardAttempted int `json:"forward_attempted"`
	Responses        int `json:"responses"`
	Unknown          int `json:"unknown"`
	Transient        int `json:"transient"`
	Withheld         int `json:"withheld"`
	Calls            int `json:"calls"`
}

type e2ModelWrites struct {
	Responded2xx int `json:"responded_2xx"`
	Unverified   int `json:"unverified"`
}

type e2FlowView struct {
	Format       string         `json:"format"`
	Journal      string         `json:"journal"`
	LastIndex    uint64         `json:"last_index"`
	More         bool           `json:"more"`
	OmittedCalls int            `json:"omitted_calls"`
	Counts       e2FlowCounts   `json:"counts"`
	ModelWrites  *e2ModelWrites `json:"model_writes,omitempty"`
	// TargetRequests는 대상에 나간 요청 내역이다(url_target_requests.go). 검증한 저널이 있을 때만 싣는다.
	TargetRequests *e2FlowTargetRequests `json:"target_requests,omitempty"`
	Calls          []e2FlowCall          `json:"calls"`
}

// e2FlowEvents는 결속 디렉터리의 감사 기록을 실행 감사 키로 끝까지 검증하고 사건을 돌려준다. 키가 pin과 다르거나
// 기록이 틀리면 ok가 거짓이다(사건 없음). 실행이 E②를 잡은 적이 없어 저널이 아직 없으면 errRunNotBound다. E②를 잡은 기록은
// 있는데 저널이 없으면 ok가 거짓이다(무효).
func e2FlowEvents(ctx context.Context, b *runBinding) ([]e2proxy.Event, bool, error) {
	p := b.policy
	if filepath.Clean(p.StateDir) != filepath.Join(b.dir, "state") || filepath.Base(p.AuditKey.File) != p.AuditKey.File {
		return nil, false, nil
	}
	journal, err := b.root.Open("state/events.jsonl")
	if errors.Is(err, fs.ErrNotExist) {
		// 저널이 없다. 실행이 E②를 잡은 적이 없다고 확인될 때만(취득 기록 없음) '아직 없음'이다. 취득 기록은 저널보다 먼저
		// 남기므로, 기록은 있는데 저널이 없으면 지워졌거나 만들지 못한 것이다 — 사건 없이 무효로 답한다(#983 리뷰 P1). 기록이
		// 없다고 확인하지 못한 경우도 '아직 없음'으로 답하지 않는다.
		if _, recordErr := b.root.Lstat("state/" + server.E2AcquireRecordFile); errors.Is(recordErr, fs.ErrNotExist) {
			return nil, false, errRunNotBound
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errPreparation
	}
	defer journal.Close()
	key, err := readRunFile(b.root, p.AuditKey.File, maxRunAuditKey)
	if err != nil {
		return nil, false, nil
	}
	defer clear(key)
	sum := sha256.Sum256(key)
	if hex.EncodeToString(sum[:]) != p.AuditKey.SHA256 {
		return nil, false, nil
	}
	events, _, err := e2proxy.VerifyScreenJournalEvents(ctx, journal, key)
	if err != nil {
		return nil, false, nil
	}
	return events, true, nil
}

// attemptPath는 시도 하나의 화면용 경로와 상세 수준이다. 세 조회(e2-flow 시도 행·요청 목록·요청 상세)가 이 값 하나를
// 같이 써서 같은 시도에 다른 경로를 보이지 않는다.
type attemptPath struct {
	Path  string
	State server.PathDetailState
	// Query는 그 시도 쿼리 원문이다(v3 observed_query, 기록이 없거나 싣지 못했으면 빈 값). 화면 경로 표시에는 쓰지 않는다.
	Query string
	// QueryAbsent는 새 시도 기록이 원래 요청에 쿼리가 없었다고 명시한 경우에만 참이다. 이전 v3의 빈 쿼리 칸은 모름이다.
	QueryAbsent bool
}

// attemptPatterns는 실행 상태 디렉터리의 표시용 시도 경로 기록(server.E2AttemptPatternsFile)을 읽는다. 감사 기록이
// 아니므로 형식이 맞는 줄만 받고, 파일이 없거나 상한을 넘거나 읽지 못하면 빈 결과다(경로 표시 불가).
//   - v3(display_version 3): observed_path가 원문 모양이면 exact. 원문을 싣지 않은 행(path_withheld)은 unavailable이고,
//     너무 긴 경로는 pathmask.LongPath, 보호 값이 든 경로는 server.E2ProtectedPathPlaceholder를 자리 표시로 둔다.
//   - v2와 그 이전: 가린 패턴만 있으므로 pattern_only다. 이전 판 파일에는 경로 조각 원문이 있을 수 있어 v2의 검증된 틀 밖은
//     슬래시 구조만 남긴다. 가린 기록을 원문으로 바꾸거나 다른 기록으로 채우지 않는다.
func attemptPatterns(b *runBinding) map[string]attemptPath {
	out := map[string]attemptPath{}
	seen := map[string]bool{}
	raw, err := readRunFile(b.root, "state/"+server.E2AttemptPatternsFile, maxRunAttemptPatterns)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		var row server.E2AttemptPatternRow
		if line == "" || e2config.StrictJSON([]byte(line), &row) != nil || !attemptRefValid(row.AttemptID) {
			continue
		}
		// 훅은 시도당 한 번만 기록한다. 같은 ID가 두 번 나오면 늦은 행으로 앞선 경로를
		// 덮지 않고, 그 시도의 표시 기록 전체를 불신한다.
		if seen[row.AttemptID] {
			delete(out, row.AttemptID)
			continue
		}
		seen[row.AttemptID] = true
		if p, ok := attemptPathOf(row); ok {
			out[row.AttemptID] = p
		}
	}
	return out
}

func attemptPathOf(row server.E2AttemptPatternRow) (attemptPath, bool) {
	if row.DisplayVersion == server.E2AttemptObservedDisplayVersion {
		if row.PathPattern != "" || (row.ObservedPath == "") == (row.PathWithheld == "") ||
			row.QueryAbsent && (row.ObservedQuery != "" || row.QueryWithheld != "" || row.ObservedPath == "") ||
			row.ObservedQuery != "" && (row.QueryWithheld != "" || row.ObservedPath == "" || !server.ObservedQueryValid(row.ObservedQuery)) ||
			row.QueryWithheld != "" && (row.ObservedPath == "" || row.QueryWithheld != server.E2PathWithheldInvalid &&
				row.QueryWithheld != server.E2PathWithheldProtected && row.QueryWithheld != server.E2PathWithheldTooLong) {
			return attemptPath{}, false
		}
		switch {
		case row.ObservedPath != "" && server.ObservedPathValid(row.ObservedPath):
			return attemptPath{Path: row.ObservedPath, State: server.PathDetailExact, Query: row.ObservedQuery, QueryAbsent: row.QueryAbsent}, true
		case row.PathWithheld == server.E2PathWithheldTooLong:
			return attemptPath{Path: pathmask.LongPath, State: server.PathDetailUnavailable}, true
		case row.PathWithheld == server.E2PathWithheldProtected:
			return attemptPath{Path: server.E2ProtectedPathPlaceholder, State: server.PathDetailUnavailable}, true
		case row.PathWithheld == server.E2PathWithheldInvalid:
			return attemptPath{State: server.PathDetailUnavailable}, true
		}
		return attemptPath{}, false
	}
	if row.ObservedPath != "" || row.PathWithheld != "" || row.ObservedQuery != "" || row.QueryWithheld != "" || row.QueryAbsent ||
		row.DisplayVersion != 0 && row.DisplayVersion != 2 ||
		!strings.HasPrefix(row.PathPattern, "/") || len(row.PathPattern) > maxAttemptPatternBytes || strings.ContainsAny(row.PathPattern, "?#\r\n") {
		return attemptPath{}, false
	}
	pattern := row.PathPattern
	if row.DisplayVersion != 2 || !pathmask.ValidDisplayPattern(pattern) {
		pattern = pathmask.DisplayShape(pattern)
	}
	if pattern == pathmask.LongPath {
		return attemptPath{Path: pattern, State: server.PathDetailUnavailable}, true
	}
	return attemptPath{Path: pattern, State: server.PathDetailPatternOnly}, true
}

// attemptRefValid는 E② 시도 ID 형식(16바이트 소문자 16진수)이다.
func attemptRefValid(v string) bool {
	b, err := hex.DecodeString(v)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == v
}

// withAttemptPatterns는 시도 행에 화면용 경로를 붙인다(계약 §4 path_pattern: 원문 또는 이전 기록의 가린 패턴). 경로가
// 없는 시도는 비운다.
func withAttemptPatterns(view e2FlowView, patterns map[string]attemptPath) e2FlowView {
	for i := range view.Calls {
		for j := range view.Calls[i].Attempts {
			view.Calls[i].Attempts[j].PathPattern = patterns[view.Calls[i].Attempts[j].AttemptID].Path
		}
	}
	return view
}

// e2FlowOf는 검증된 사건을 호출 단위로 묶는다(계약 §4 커서 규칙). after가 없으면 최근 호출 e2FlowTailCalls개를 그
// 호출의 모든 사건으로, after가 있으면 그보다 큰 번호의 사건만 오래된 것부터 e2FlowPageEvents개까지 준다.
func e2FlowOf(events []e2proxy.Event, after *uint64) e2FlowView {
	view := e2FlowView{Format: e2FlowViewFormat, Journal: "verified", Calls: []e2FlowCall{}}
	attempts, calls := map[string]bool{}, map[string]bool{}
	for _, e := range events {
		if e.CallRef != "" {
			calls[e.CallRef] = true
		}
		if e.Stage != "result" || e.AttemptID == "" || attempts[e.AttemptID] {
			continue
		}
		attempts[e.AttemptID] = true
		view.Counts.Attempts++
		switch e.Decision {
		case "allowed":
			view.Counts.Allowed++
		case "denied":
			view.Counts.Denied++
		case "unsupported":
			view.Counts.Unsupported++
		}
		if e.ForwardAttempted {
			view.Counts.ForwardAttempted++
		}
		if e.ResponseReceived {
			view.Counts.Responses++
		}
		switch e.Reason {
		case e2proxy.Unknown:
			view.Counts.Unknown++
		case e2proxy.TransportFailed:
			view.Counts.Transient++
		case e2proxy.Withheld:
			view.Counts.Withheld++
		}
	}
	view.Counts.Calls = len(calls)
	selected := events
	if after != nil {
		view.LastIndex = *after
		start := sort.Search(len(events), func(i int) bool { return events[i].Index > *after })
		selected = events[start:]
		if len(selected) > e2FlowPageEvents {
			selected, view.More = selected[:e2FlowPageEvents], true
		}
	}
	grouped := map[string]*e2FlowCall{}
	order := []string{}
	for _, e := range selected {
		view.LastIndex = max(view.LastIndex, e.Index)
		if e.CallRef == "" {
			// 실행 통제 사건(control)은 호출에 묶이지 않는다. 커서는 지나간다.
			continue
		}
		c := grouped[e.CallRef]
		if c == nil {
			c = &e2FlowCall{CallRef: e.CallRef, IntentID: e.IntentID, Attempts: []e2FlowAttempt{}}
			grouped[e.CallRef] = c
			order = append(order, e.CallRef)
		}
		switch {
		case e.Stage == "call_closed":
			c.Closed, c.ClosedIndex = true, e.Index
		case e.AttemptID != "":
			row := e2FlowAttempt{AttemptID: e.AttemptID, Index: e.Index, Sequence: e.Sequence, Stage: e.Stage, Method: e.Method, RuleRef: e.RuleRef,
				Decision: e.Decision, Reason: string(e.Reason), ForwardAttempted: e.ForwardAttempted, RequestWritten: e.RequestWritten,
				ResponseReceived: e.ResponseReceived, ResponseComplete: e.ResponseComplete, StatusCode: e.StatusCode, ResponseTruncated: e.ResponseTruncated, At: e.At}
			replaced := false
			for i := range c.Attempts {
				if c.Attempts[i].AttemptID == row.AttemptID {
					c.Attempts[i], replaced = row, true
				}
			}
			if !replaced {
				c.Attempts = append(c.Attempts, row)
			}
		}
	}
	if after == nil && len(order) > e2FlowTailCalls {
		view.OmittedCalls = len(order) - e2FlowTailCalls
		order = order[len(order)-e2FlowTailCalls:]
	}
	for _, ref := range order {
		view.Calls = append(view.Calls, *grouped[ref])
	}
	return view
}

// explorationRecordNow는 탐색 요청 기록의 지금 값이다(탐색 중이면 경계가 보고하는 수). 기록을 못 읽으면 모름이다.
func explorationRecordNow(ctx context.Context, b *runBinding, jobID string, live liveExploration) explorationRequestsRecord {
	exploration, err := readExplorationRequests(b)
	if err != nil {
		exploration = explorationRequestsRecord{Format: explorationRequestsFormat, State: explorationUnknown}
	}
	return explorationNow(ctx, exploration, jobID, live)
}

// noJournalFlow는 E② 저널이 아직 없는 결속 실행의 e2-flow다: 저널 상태 none, 호출·누계 0, 대상 요청 내역은 탐색 수만(진단
// 갈래는 0). 저널이 없다는 것은 E② 사건이 없다는 뜻이고(저널은 E② 실행을 잡을 때 만든다), 사건을 지어내지 않는다.
func noJournalFlow(ctx context.Context, b *runBinding, jobID string, live liveExploration) e2FlowView {
	view := e2FlowOf(nil, nil)
	view.Journal = e2FlowJournalNone
	requests := targetRequestsOf(nil, explorationRecordNow(ctx, b, jobID, live))
	view.TargetRequests = &requests
	return view
}

// serveLiveData는 작업 결속을 확인한 task의 실데이터 읽기 API다. 실행 결속 전이면 404, 정책 파일이 승인 해시와
// 다르면 409다.
func serveLiveData(w http.ResponseWriter, r *http.Request, runsDir, jobID, view string) {
	serveLiveDataWith(w, r, runsDir, jobID, view, nil)
}

// serveLiveDataWith는 탐색 중 경계가 보고하는 지금 요청 수(live)를 함께 쓴다. live가 nil이면 기록만 쓴다.
func serveLiveDataWith(w http.ResponseWriter, r *http.Request, runsDir, jobID, view string, live liveExploration) {
	if r.Method != http.MethodGet {
		http.Error(w, "읽기만 받습니다", http.StatusMethodNotAllowed)
		return
	}
	var after *uint64
	if raw, ok := r.URL.Query()["after"]; ok {
		n, err := strconv.ParseUint(strings.Join(raw, ""), 10, 64)
		if view != "e2-flow" || len(raw) != 1 || err != nil || strconv.FormatUint(n, 10) != raw[0] {
			http.Error(w, "조회 조건이 맞지 않습니다", http.StatusBadRequest)
			return
		}
		after = &n
	}
	b, err := openRunBinding(runsDir, jobID)
	if errors.Is(err, errRunNotBound) {
		http.Error(w, "실행이 아직 결속되지 않았습니다", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "실행 정책이 승인과 다릅니다", http.StatusConflict)
		return
	}
	defer b.Close()
	if view == e2RequestsView || view == e2RequestView {
		serveE2Requests(w, r, b, view)
		return
	}
	if view == accountCoverageView {
		writeLiveJSON(w, r, view, accountCoverageOf(r.Context(), b, jobAccountAuth(r.Context())))
		return
	}
	var out any
	if view == "control-policy" {
		out = controlPolicyOf(b)
	} else {
		events, ok, err := e2FlowEvents(r.Context(), b)
		switch {
		case errors.Is(err, errRunNotBound):
			// 실행은 결속됐지만 E② 저널이 아직 없다(첫 진단 작업이 E②를 잡기 전 — 탐색·계획 중, 또는 E②를 한 번도 잡지
			// 않고 끝난 회차). 404 대신 저널 상태 none과 탐색 요청 수를 준다. 그래야 끝난 회차의 '보낸 요청'이 '읽기 실패'로
			// 보이지 않는다(2026-11-27 사용자 결정 (가), 계약 workbench-live-data §4).
			flow := noJournalFlow(r.Context(), b, jobID, live)
			if r.Header.Get(server.E2ModelWritesHeader) == "1" {
				writes := summarizeE2ModelWrites(nil)
				flow.ModelWrites = &writes
			}
			out = flow
		case err != nil:
			http.Error(w, "전송 통제 기록을 읽지 못했습니다", http.StatusServiceUnavailable)
			return
		case !ok:
			out = e2FlowView{Format: e2FlowViewFormat, Journal: "invalid", Calls: []e2FlowCall{}}
		default:
			flow := withLoginRefusals(withAttemptPatterns(e2FlowOf(events, after), attemptPatterns(b)), loginRefusals(b, events))
			// 세 내역(저널 두 갈래·탐색)은 이 응답 하나에서 같은 시점에 읽는다. 탐색 기록을 못 읽으면 탐색 수는 모름이다.
			requests := targetRequestsOf(events, explorationRecordNow(r.Context(), b, jobID, live))
			flow.TargetRequests = &requests
			if r.Header.Get(server.E2ModelWritesHeader) == "1" {
				writes := summarizeE2ModelWrites(events)
				flow.ModelWrites = &writes
			}
			out = flow
		}
	}
	writeLiveJSON(w, r, view, out)
}

func writeLiveJSON(w http.ResponseWriter, r *http.Request, view string, out any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		logLiveWriteError(r, view, err)
	}
}

// jobAccountAuthKey는 작업 결속 확인 때 받은 점검 상태의 account_auth를 조회 문맥에 싣는 키다(계정별 현황의 진단 인증 칸).
type jobAccountAuthKey struct{}

func withJobAccountAuth(ctx context.Context, auth map[string]string) context.Context {
	return context.WithValue(ctx, jobAccountAuthKey{}, auth)
}

func jobAccountAuth(ctx context.Context) map[string]string {
	auth, _ := ctx.Value(jobAccountAuthKey{}).(map[string]string)
	return auth
}

// jobModelUseKey는 작업 결속 확인 때 받은 점검 상태의 모델 사용량·예산을 조회 문맥에 싣는 키다(계정별 현황의 D3 측정 칸).
type jobModelUseKey struct{}

type jobModelUse struct {
	usage  *diagnosisprep.ModelUsage
	budget *diagnosisprep.Budget
}

// withJobModelUse는 점검 상태의 모델 사용량(정산 값)과 범위 예산을 복사해 싣는다. 없으면 싣지 않는다(측정 칸은 모름).
func withJobModelUse(ctx context.Context, job *diagnosisprep.Job) context.Context {
	if job == nil || job.ModelUsage == nil {
		return ctx
	}
	usage := *job.ModelUsage
	use := jobModelUse{usage: &usage}
	if job.Scope != nil {
		budget := job.Scope.Budget
		use.budget = &budget
	}
	return context.WithValue(ctx, jobModelUseKey{}, use)
}

func jobModelUseOf(ctx context.Context) (jobModelUse, bool) {
	use, ok := ctx.Value(jobModelUseKey{}).(jobModelUse)
	return use, ok
}

// logLiveWriteError는 작업대 실데이터 응답을 쓰지 못한 까닭을 둘로 나눠 남긴다. 요청자가 응답 전에 연결을 끊은 경우(화면
// 이동·폴링 취소로 브라우저가 요청을 중단하면 관리 브리지 요청도 끝난다)와 그 밖의 쓰기 오류다. 앞의 것은 화면 동작이라
// 문제가 아니다. 둘을 한 문구로 남기면 리허설 기록에서 원인을 가를 수 없었다(2026-11-25 화면 회차 발견 6).
func logLiveWriteError(r *http.Request, view string, err error) {
	if liveWriteClosedByRequester(r.Context(), err) {
		log.Printf("[first-diagnosis] 작업대 실데이터 응답 전에 요청자가 연결을 끊음(화면 이동·폴링 취소): 화면=%s", view)
		return
	}
	log.Printf("[first-diagnosis] 작업대 실데이터 응답 쓰기 실패: 화면=%s", view)
}

// liveWriteClosedByRequester는 쓰기 실패가 요청자가 먼저 끊은 탓인지 본다. 서버는 연결이 닫히면 요청 문맥을 끝내지만
// 쓰기 오류와 순서가 경합하므로, 끊긴 연결에 쓴 오류(EPIPE·ECONNRESET)도 같은 경우로 본다.
func liveWriteClosedByRequester(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

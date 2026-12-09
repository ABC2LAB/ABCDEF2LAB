package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// 진단 시험 범위 기록(record_coverage)과 그 밖 유형 목표 확인(작업 54, 최민준 #1221 리뷰 2026-12-09).
//
// 그 밖 유형 고정 목표는 "표면마다 시도한 유형과 해당 없음 이유를 적은 근거로만 닫으라"고 모델에 지시하지만, 그 근거를
// 프로그램이 보지 않으면 12/9 체인처럼 시도조차 안 한 유형이 있어도 목표가 닫힌다. 그래서 시험 범위를 자유 글 fact가 아니라
// 구조화된 기록으로 받고(record_coverage), prove_goal이 그 목표를 닫을 때 회차 전체로 확인한다.
//   - 작업 범위의 endpoint 자산마다 고정 유형 목록이 빠짐없이 시도함 또는 해당 없음(이유 포함)으로 기록됐는가
//   - 시도함으로 기록한 자산에 이 회차 E② 전송 요청(메서드 + 질의 뺀 경로)이 있는가
// IDOR 목표 확인(goalEvidence)처럼 prove_goal이 인용한 근거 노드가 아니라 회차 기록 전체를 본다(모델 인용이 부정확하다).

// GoalClassOtherTypes는 제품 진단 고정 목표 가운데 그 밖 유형 목표의 유형 값이다(준비 단계 urlDiagnosisGoalSpecs).
const GoalClassOtherTypes = "Other Web Vulnerabilities"

const coverageToolName = "record_coverage"

// coverageKinds는 그 밖 유형 목표 문장(goalOtherTypesCoverage)의 표면 종류별 시험 목록과 같은 순서의 고정 유형이다. 대상과
// 무관하다.
var coverageKinds = []string{
	"injection", "stored_script", "ssrf_redirect", "path_traversal", "user_enumeration",
	"mass_assignment", "numeric_and_replay", "token_handling", "known_versions",
}

const (
	// coverageRecordVersion은 fact payload coverage 칸의 판이다.
	coverageRecordVersion = "coverage/v1"
	// coveragePayloadKey는 프로그램만 쓰는 payload 칸이다. record_fact는 summary·detail·evidence·confidence만 써서 이 칸을 만들 수 없다.
	coveragePayloadKey = "coverage"
	// 한 번에 받는 항목 수. 자산 수는 fact 앵커 상한(db.MaxTaskAssetMutationCount)을 따른다.
	coverageMaxEntries = 50
	// 해당 없음 이유 하나의 바이트 상한.
	coverageMaxReasonBytes = 300
	// 목표 확인이 읽는 endpoint 자산·기록 fact 상한. 넘으면 확인할 수 없어 거절한다(시험 범위를 말할 수 없음).
	coverageMaxEndpoints = 5000
	coverageMaxRecords   = 2000
	// 거절 문장에 이름을 적는 자산 수.
	coverageRefusalListed = 10
	// coverageRefusalRepeatLimit은 목표를 미결로 닫는 연속 같은 거절 수다. 첫 거절로 빠진 것을 알린 뒤, 그 사이 새 시험 범위
	// 기록도 새 E② 전송도 없이 두 번 더 같은 거절이면 모델이 이 회차에 고칠 수 없거나 고치지 않는 것으로 본다. 목표를 계속
	// 붙잡고 시간 상한까지 도는 것(12/5 공회전 53분)을 막는다. 같은 아이디 연속 실패 로그인 상한(회차당 3번)과 같은 크기다.
	coverageRefusalRepeatLimit = 3
)

// 그 밖 유형 목표를 프로그램이 미결(abandoned)로 닫은 사유다. 판단 불가이지 '취약점 없음'이 아니다(절대 규칙 5). 진단 로그
// 사유 어휘·보고서 문구·목표 결론 읽기(server readTaskGoalConclusions)가 같은 값을 쓴다.
const (
	// GoalUnresolvedCoverageIncomplete: 빠진 유형·자산이나 요청 없는 시도함이 같은 채로 거절이 반복됐다.
	GoalUnresolvedCoverageIncomplete = "coverage_record_incomplete"
	// GoalUnresolvedCoverageUnavailable: 프로그램이 확인하지 못한 거절(기록 읽기 실패·상한 초과·전송 기록 없음)이 반복됐다.
	GoalUnresolvedCoverageUnavailable = "coverage_check_unavailable"
)

type coverageNotApplicable struct {
	Kinds  []string `json:"kinds"`
	Reason string   `json:"reason"`
}

type coverageEntry struct {
	AssetIDs      []int64                 `json:"asset_ids"`
	Tried         []string                `json:"tried"`
	NotApplicable []coverageNotApplicable `json:"not_applicable,omitempty"`
}

type coverageRecord struct {
	Version string          `json:"version"`
	Entries []coverageEntry `json:"entries"`
}

// coverageStore는 record_coverage와 목표 확인이 쓰는 저장소다(시험에서 바꿔 끼운다).
type coverageStore interface {
	TaskEndpointAssets(taskID int64, limit int) ([]db.EndpointAsset, bool, error)
	ListFactsWithPayloadKey(key string, limit int) ([]*db.Node, bool, error)
	AddTaskFact(taskID int64, payload map[string]any, origin string, anchors []int64) (int64, error)
	AddTaskFactFromIntent(taskID int64, payload map[string]any, origin string, anchors []int64, intentID int64) (int64, error)
}

type coverageDBStore struct {
	ts *db.ExplorationStore
	as *db.AssetStore
}

func (s coverageDBStore) TaskEndpointAssets(taskID int64, limit int) ([]db.EndpointAsset, bool, error) {
	return s.as.TaskEndpointAssets(taskID, limit)
}

func (s coverageDBStore) ListFactsWithPayloadKey(key string, limit int) ([]*db.Node, bool, error) {
	return s.ts.ListFactsWithPayloadKey(key, limit)
}

func (s coverageDBStore) AddTaskFact(taskID int64, payload map[string]any, origin string, anchors []int64) (int64, error) {
	return s.ts.AddTaskFact(taskID, payload, origin, anchors)
}

func (s coverageDBStore) AddTaskFactFromIntent(taskID int64, payload map[string]any, origin string, anchors []int64, intentID int64) (int64, error) {
	return s.ts.AddTaskFactFromIntent(taskID, payload, origin, anchors, intentID)
}

func newCoverageDBStore(ts *db.ExplorationStore, as *db.AssetStore) coverageStore {
	if ts == nil || as == nil {
		return nil
	}
	return coverageDBStore{ts: ts, as: as}
}

const coverageToolDescription = "Record which vulnerability kinds were tested on discovered endpoint assets of this task, and why each other kind does not apply. " +
	"The other-vulnerability-types goal can be proved only after every endpoint asset of this task has a record that accounts for all kinds, and an endpoint recorded as tried must have a diagnostic request in this run's request records.\n" +
	"kinds: injection (SQL, NoSQL operators, server-side code or template evaluation, OS command), stored_script (script injection where a stored value is shown again), " +
	"ssrf_redirect (server-side request forgery and open redirect on URL- or host-like values), path_traversal (file- or path-like values), " +
	"user_enumeration (login, registration and password reset response differences), mass_assignment (write fields that appear only in the read response), " +
	"numeric_and_replay (negative, zero and very large values, repeated one-time actions), token_handling (signature, algorithm, expiry, weak signing secret), " +
	"known_versions (revealed library and framework versions against known vulnerabilities).\n" +
	"Each entry groups endpoint asset ids (from list_assets or list_untested_assets, type endpoint) that share the same result: tried lists the kinds actually tested, " +
	"not_applicable gives the remaining kinds with a short reason. Every kind must appear exactly once in tried or not_applicable. Record only what was actually tested."

// newCoverageTool은 진단 Worker·Planner의 record_coverage다. intentID가 0보다 크면(Worker) 그 의도에서 나온 fact로 잇는다.
func newCoverageTool(store coverageStore, taskID, intentID int64, origin string) actool.CoreTool {
	if store == nil || taskID <= 0 || origin == "" {
		return nil
	}
	kindSchema := map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": coverageKinds}}
	schema := obj(map[string]any{
		"entries": map[string]any{"type": "array", "description": "Coverage entries", "items": obj(map[string]any{
			"asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Endpoint asset ids that share this result"},
			"tried":     kindSchema,
			"not_applicable": map[string]any{"type": "array", "items": obj(map[string]any{
				"kinds":  kindSchema,
				"reason": str("Why these kinds do not apply to these endpoints"),
			}, "kinds", "reason")},
		}, "asset_ids", "tried")},
	}, "entries")
	return writeTool(coverageToolName, coverageToolDescription, schema, func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var a struct {
			Entries []struct {
				AssetIDs      []json.RawMessage       `json:"asset_ids"`
				Tried         []string                `json:"tried"`
				NotApplicable []coverageNotApplicable `json:"not_applicable"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(in, &a); err != nil {
			return actool.Errorf("entries must be an array of {asset_ids, tried, not_applicable}"), nil
		}
		endpoints, truncated, err := store.TaskEndpointAssets(taskID, coverageMaxEndpoints)
		if err != nil {
			log.Printf("[record_coverage] 작업=%d endpoint 자산 읽기 실패 오류 유형=%T", taskID, err)
			return actool.Errorf("the endpoint assets of this task could not be read; try again later"), nil
		}
		if truncated {
			return actool.Errorf(fmt.Sprintf("this task has more than %d endpoint assets, so coverage cannot be recorded", coverageMaxEndpoints)), nil
		}
		known := make(map[int64]bool, len(endpoints))
		for _, e := range endpoints {
			known[e.ID] = true
		}
		entries := make([]coverageEntry, 0, len(a.Entries))
		for i, raw := range a.Entries {
			ids := pidList(raw.AssetIDs)
			if len(ids) != len(raw.AssetIDs) {
				return actool.Errorf(fmt.Sprintf("entries[%d].asset_ids must be positive integer asset ids", i)), nil
			}
			entry := coverageEntry{AssetIDs: ids, Tried: raw.Tried, NotApplicable: raw.NotApplicable}
			if problem := checkCoverageEntry(entry, known); problem != "" {
				return actool.Errorf(fmt.Sprintf("entries[%d]: %s", i, problem)), nil
			}
			entries = append(entries, normalizeCoverageEntry(entry))
		}
		if len(entries) == 0 || len(entries) > coverageMaxEntries {
			return actool.Errorf(fmt.Sprintf("entries must have 1 to %d items", coverageMaxEntries)), nil
		}
		var anchors []int64
		for _, e := range entries {
			for _, id := range e.AssetIDs {
				if !slices.Contains(anchors, id) {
					anchors = append(anchors, id)
				}
			}
		}
		if len(anchors) > db.MaxTaskAssetMutationCount {
			return actool.Errorf(fmt.Sprintf("one call can record at most %d endpoint assets; split the entries over several calls", db.MaxTaskAssetMutationCount)), nil
		}
		payload := map[string]any{
			"summary":          fmt.Sprintf("Coverage record for %d endpoint assets", len(anchors)),
			coveragePayloadKey: coverageRecord{Version: coverageRecordVersion, Entries: entries},
		}
		var id int64
		if intentID > 0 {
			id, err = store.AddTaskFactFromIntent(taskID, payload, origin, anchors, intentID)
		} else {
			id, err = store.AddTaskFact(taskID, payload, origin, anchors)
		}
		if err != nil {
			if errors.Is(err, db.ErrFactAssetReference) || errors.Is(err, db.ErrFactAssetLimit) || errors.Is(err, db.ErrFactIntentReference) {
				return actool.Errorf("the coverage record refers to assets or an intent outside this task"), nil
			}
			log.Printf("[record_coverage] 작업=%d 기록 저장 실패 오류 유형=%T", taskID, err)
			return actool.Errorf("saving the coverage record could not be confirmed; call record_coverage again"), nil
		}
		remaining := -1
		if records, recordsTruncated, err := readCoverageRecords(store); err == nil && !recordsTruncated {
			remaining = len(uncoveredEndpoints(endpoints, records))
		}
		if remaining < 0 {
			return actool.Text(fmt.Sprintf("coverage recorded for %d endpoint assets (fact %d)", len(anchors), id)), nil
		}
		return actool.Text(fmt.Sprintf("coverage recorded for %d endpoint assets (fact %d); %d of %d endpoint assets of this task still lack a complete coverage record",
			len(anchors), id, remaining, len(endpoints))), nil
	})
}

// checkCoverageEntry는 항목 하나가 유형 목록을 빠짐없이 한 번씩 적었는지, 자산이 작업 범위의 endpoint인지 본다.
func checkCoverageEntry(e coverageEntry, known map[int64]bool) string {
	if len(e.AssetIDs) == 0 || len(e.AssetIDs) > db.MaxTaskAssetMutationCount {
		return fmt.Sprintf("asset_ids must have 1 to %d endpoint asset ids", db.MaxTaskAssetMutationCount)
	}
	for _, id := range e.AssetIDs {
		if !known[id] {
			return fmt.Sprintf("asset %d is not an endpoint asset of this task (use list_assets with type endpoint)", id)
		}
	}
	seen := make(map[string]bool, len(coverageKinds))
	mark := func(kind string) string {
		if !slices.Contains(coverageKinds, kind) {
			return fmt.Sprintf("unknown kind %q (kinds: %s)", kind, strings.Join(coverageKinds, ", "))
		}
		if seen[kind] {
			return fmt.Sprintf("kind %q appears more than once", kind)
		}
		seen[kind] = true
		return ""
	}
	for _, kind := range e.Tried {
		if problem := mark(kind); problem != "" {
			return problem
		}
	}
	for _, n := range e.NotApplicable {
		reason := strings.TrimSpace(n.Reason)
		if reason == "" || len(reason) > coverageMaxReasonBytes {
			return fmt.Sprintf("each not_applicable reason must be 1 to %d bytes", coverageMaxReasonBytes)
		}
		if len(n.Kinds) == 0 {
			return "each not_applicable item needs kinds"
		}
		for _, kind := range n.Kinds {
			if problem := mark(kind); problem != "" {
				return problem
			}
		}
	}
	var missing []string
	for _, kind := range coverageKinds {
		if !seen[kind] {
			missing = append(missing, kind)
		}
	}
	if len(missing) > 0 {
		return "every kind must be in tried or not_applicable; missing: " + strings.Join(missing, ", ")
	}
	return ""
}

func normalizeCoverageEntry(e coverageEntry) coverageEntry {
	out := coverageEntry{AssetIDs: slices.Clone(e.AssetIDs), Tried: slices.Clone(e.Tried)}
	slices.Sort(out.AssetIDs)
	out.AssetIDs = slices.Compact(out.AssetIDs)
	if out.Tried == nil {
		out.Tried = []string{}
	}
	for _, n := range e.NotApplicable {
		out.NotApplicable = append(out.NotApplicable, coverageNotApplicable{Kinds: slices.Clone(n.Kinds), Reason: strings.TrimSpace(n.Reason)})
	}
	return out
}

// readCoverageRecords는 이 탐색의 시험 범위 기록을 읽는다. 판이 다르거나 모양이 깨진 기록은 버린다(프로그램이 쓴 칸이라 생기지
// 않아야 하지만, 모델 출력이 아닌 저장 자료도 다시 검증한다).
func readCoverageRecords(store coverageStore) ([]coverageRecord, bool, error) {
	nodes, truncated, err := store.ListFactsWithPayloadKey(coveragePayloadKey, coverageMaxRecords)
	if err != nil || truncated {
		return nil, truncated, err
	}
	out := make([]coverageRecord, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		var p struct {
			Coverage coverageRecord `json:"coverage"`
		}
		if json.Unmarshal(n.Payload, &p) != nil || p.Coverage.Version != coverageRecordVersion {
			continue
		}
		out = append(out, p.Coverage)
	}
	return out, false, nil
}

type endpointCoverage struct {
	accounted map[string]bool
	tried     bool
}

func coverageByEndpoint(records []coverageRecord) map[int64]*endpointCoverage {
	out := map[int64]*endpointCoverage{}
	for _, r := range records {
		for _, e := range r.Entries {
			if !coverageEntryShapeOK(e) {
				continue
			}
			for _, id := range e.AssetIDs {
				c := out[id]
				if c == nil {
					c = &endpointCoverage{accounted: map[string]bool{}}
					out[id] = c
				}
				for _, kind := range e.Tried {
					c.accounted[kind] = true
					c.tried = true
				}
				for _, n := range e.NotApplicable {
					for _, kind := range n.Kinds {
						c.accounted[kind] = true
					}
				}
			}
		}
	}
	return out
}

// coverageEntryShapeOK는 저장된 항목이 자산 범위를 빼고 유형 조건을 지키는지다(저장 뒤 자산 범위는 목표 확인이 따로 본다).
func coverageEntryShapeOK(e coverageEntry) bool {
	known := make(map[int64]bool, len(e.AssetIDs))
	for _, id := range e.AssetIDs {
		known[id] = true
	}
	return checkCoverageEntry(e, known) == ""
}

type uncoveredEndpoint struct {
	asset   db.EndpointAsset
	missing []string
}

func uncoveredEndpoints(endpoints []db.EndpointAsset, records []coverageRecord) []uncoveredEndpoint {
	byID := coverageByEndpoint(records)
	var out []uncoveredEndpoint
	for _, ep := range endpoints {
		c := byID[ep.ID]
		var missing []string
		for _, kind := range coverageKinds {
			if c == nil || !c.accounted[kind] {
				missing = append(missing, kind)
			}
		}
		if len(missing) > 0 {
			out = append(out, uncoveredEndpoint{asset: ep, missing: missing})
		}
	}
	return out
}

// coverageVerdict는 그 밖 유형 목표 확인 한 번의 결과다. refusal이 비면 받는다. signature는 같은 거절을 가르는 결정적 값이다:
// 빠진 (자산, 유형) 전체 목록·요청 없는 시도함 자산 목록(거절 문장처럼 앞 10개로 자르지 않음)과 이 회차 시험 범위 기록 수·E②
// 전송 요청 수로 만든다. 그래서 그 사이 새 기록이나 새 전송이 있으면 같은 거절이 아니다. unavailable은 프로그램이 확인하지
// 못한 거절이다(모델이 고칠 수 없음).
type coverageVerdict struct {
	refusal, signature string
	unavailable        bool
}

// coverageGoalCheck는 그 밖 유형 목표 prove_goal의 확인이다(회차 전체 기준, 인용 노드 무관). 작업 범위에 endpoint 자산이
// 없으면 확인할 대상이 없어 받는다.
func coverageGoalCheck(store coverageStore, taskID int64, sent E2HTTPSentRequests) coverageVerdict {
	const prefix = "prove_goal refused for the other-vulnerability-types goal: "
	if store == nil || taskID <= 0 {
		return coverageUnavailable("unwired", nil, nil, prefix+"this run's coverage records could not be read, so coverage cannot be checked.")
	}
	var requests []E2HTTPSentRequest
	var sentOK bool
	var sentCount *int
	if sent != nil {
		requests, sentOK = sent()
		if sentOK {
			n := len(requests)
			sentCount = &n
		}
	}
	records, recordsTruncated, recordsErr := readCoverageRecords(store)
	var recordCount *int
	if recordsErr == nil && !recordsTruncated {
		n := len(records)
		recordCount = &n
	}
	endpoints, truncated, err := store.TaskEndpointAssets(taskID, coverageMaxEndpoints)
	if err != nil {
		log.Printf("[prove_goal] 작업=%d endpoint 자산 읽기 실패 오류 유형=%T", taskID, err)
		return coverageUnavailable("endpoints_unreadable", recordCount, sentCount, prefix+"the endpoint assets of this task could not be read; try again later.")
	}
	if truncated {
		return coverageUnavailable("endpoints_over_limit", recordCount, sentCount, prefix+fmt.Sprintf("this task has more than %d endpoint assets, so coverage cannot be checked.", coverageMaxEndpoints))
	}
	if len(endpoints) == 0 {
		return coverageVerdict{}
	}
	if sent == nil {
		return coverageUnavailable("unwired", recordCount, nil, prefix+"this run's E2 request records could not be read, so tried endpoints cannot be checked.")
	}
	if recordsErr != nil {
		log.Printf("[prove_goal] 작업=%d 시험 범위 기록 읽기 실패 오류 유형=%T", taskID, recordsErr)
		return coverageUnavailable("records_unreadable", nil, sentCount, prefix+"the coverage records could not be read; try again later.")
	}
	if recordsTruncated {
		return coverageUnavailable("records_over_limit", nil, sentCount, prefix+fmt.Sprintf("this run has more than %d coverage records, so coverage cannot be checked.", coverageMaxRecords))
	}
	if !sentOK {
		return coverageUnavailable("requests_unreadable", recordCount, nil, prefix+"this run's E2 request records could not be read, so tried endpoints cannot be checked.")
	}
	uncovered := uncoveredEndpoints(endpoints, records)
	byID := coverageByEndpoint(records)
	var unsent []db.EndpointAsset
	for _, ep := range endpoints {
		if c := byID[ep.ID]; c != nil && c.tried && !endpointRequested(ep, requests) {
			unsent = append(unsent, ep)
		}
	}
	if len(uncovered) == 0 && len(unsent) == 0 {
		return coverageVerdict{}
	}
	sig := sha256.New()
	fmt.Fprintf(sig, "gap|records=%d|requests=%d|uncovered=", len(records), len(requests))
	for _, u := range uncovered {
		fmt.Fprintf(sig, "%d:%s;", u.asset.ID, strings.Join(u.missing, ","))
	}
	sig.Write([]byte("|unsent="))
	for _, ep := range unsent {
		fmt.Fprintf(sig, "%d;", ep.ID)
	}
	var b strings.Builder
	b.WriteString(prefix)
	if len(uncovered) > 0 {
		fmt.Fprintf(&b, "%d of %d endpoint assets of this task lack a coverage record for every kind:", len(uncovered), len(endpoints))
		for i, u := range uncovered {
			if i == coverageRefusalListed {
				fmt.Fprintf(&b, " and %d more", len(uncovered)-i)
				break
			}
			fmt.Fprintf(&b, " asset %d %s (missing: %s);", u.asset.ID, endpointLabel(u.asset), strings.Join(u.missing, ", "))
		}
		b.WriteString(" ")
	}
	if len(unsent) > 0 {
		fmt.Fprintf(&b, "%d endpoint assets are recorded as tried, but this run's request records show no diagnostic request to them:", len(unsent))
		for i, ep := range unsent {
			if i == coverageRefusalListed {
				fmt.Fprintf(&b, " and %d more", len(unsent)-i)
				break
			}
			fmt.Fprintf(&b, " asset %d %s;", ep.ID, endpointLabel(ep))
		}
		b.WriteString(" ")
	}
	b.WriteString("Test the applicable kinds on them (or record with record_coverage why a kind does not apply), then call prove_goal again.")
	return coverageVerdict{refusal: b.String(), signature: hex.EncodeToString(sig.Sum(nil))}
}

// coverageUnavailable은 확인하지 못한 거절이다. 읽은 기록 수·전송 요청 수를 signature에 넣어(읽지 못했으면 "?"), 그 사이 새
// 기록이나 전송이 있으면 같은 거절로 세지 않는다.
func coverageUnavailable(cause string, records, requests *int, refusal string) coverageVerdict {
	count := func(n *int) string {
		if n == nil {
			return "?"
		}
		return strconv.Itoa(*n)
	}
	return coverageVerdict{refusal: refusal, signature: "unavailable|" + cause + "|records=" + count(records) + "|requests=" + count(requests), unavailable: true}
}

// coverageRefusalStreaks는 그 밖 유형 목표마다 연속 같은 거절 수를 센다. Planner가 라운드를 넘어 가진다(목표 id는 노드 id라
// 작업 사이에 겹치지 않는다).
type coverageRefusalStreaks struct {
	mu     sync.Mutex
	byGoal map[int64]coverageRefusalStreak
}

type coverageRefusalStreak struct {
	signature string
	count     int
}

// observe는 목표 하나의 확인 결과를 센다. 받았으면 지우고 0, 직전 거절과 signature가 같으면 하나 늘리고, 다르면 1부터 센다.
func (s *coverageRefusalStreaks) observe(goalID int64, v coverageVerdict) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.refusal == "" {
		delete(s.byGoal, goalID)
		return 0
	}
	if s.byGoal == nil {
		s.byGoal = map[int64]coverageRefusalStreak{}
	}
	cur := s.byGoal[goalID]
	if cur.signature == v.signature {
		cur.count++
	} else {
		cur = coverageRefusalStreak{signature: v.signature, count: 1}
	}
	s.byGoal[goalID] = cur
	return cur.count
}

// coverageGoalDecision은 prove_goal이 쓰는 결정이다. refusal이 비면 받는다. unresolved가 있으면 같은 거절이 상한만큼 이어져
// 목표를 그 사유로 미결로 닫는다.
type coverageGoalDecision struct {
	refusal, unresolved string
	repeats             int
}

func decideCoverageGoal(streaks *coverageRefusalStreaks, goalID int64, v coverageVerdict) coverageGoalDecision {
	n := streaks.observe(goalID, v)
	d := coverageGoalDecision{refusal: v.refusal, repeats: n}
	if v.refusal != "" && n >= coverageRefusalRepeatLimit {
		d.unresolved = GoalUnresolvedCoverageIncomplete
		if v.unavailable {
			d.unresolved = GoalUnresolvedCoverageUnavailable
		}
	}
	return d
}

func endpointLabel(ep db.EndpointAsset) string {
	path := "[invalid endpoint URL]"
	if u, err := url.Parse(ep.URL); err == nil {
		path = u.EscapedPath()
		if path == "" {
			path = "/"
		}
	}
	if ep.Method == "" {
		return path
	}
	return ep.Method + " " + path
}

// endpointRequested는 endpoint 자산에 이 회차 E② 전송 요청이 있었는지다. 메서드가 같고(자산 메서드가 비면 아무 메서드)
// 질의를 뺀 경로가 같거나, 조각 수가 같고 다른 조각이 모두 ID 모양(숫자·UUID·긴 16진수)이거나 자산 쪽이 틀 조각이면 같다고 본다.
func endpointRequested(ep db.EndpointAsset, sent []E2HTTPSentRequest) bool {
	u, err := url.Parse(ep.URL)
	if err != nil {
		return false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	for _, s := range sent {
		if ep.Method != "" && !strings.EqualFold(ep.Method, s.Method) {
			continue
		}
		if coveragePathMatches(path, s.Path) {
			return true
		}
	}
	return false
}

var (
	coverageUUIDSegment = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	coverageHexSegment  = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	coverageNumSegment  = regexp.MustCompile(`^[0-9]+$`)
)

func coveragePathMatches(assetPath, sentPath string) bool {
	if assetPath == sentPath {
		return true
	}
	a, s := strings.Split(assetPath, "/"), strings.Split(sentPath, "/")
	if len(a) != len(s) {
		return false
	}
	for i := range a {
		if a[i] == s[i] || coverageTemplateSegment(a[i]) && s[i] != "" || coverageIDSegment(a[i]) && coverageIDSegment(s[i]) {
			continue
		}
		return false
	}
	return true
}

func coverageIDSegment(seg string) bool {
	return coverageNumSegment.MatchString(seg) || coverageUUIDSegment.MatchString(seg) || coverageHexSegment.MatchString(seg)
}

// coverageTemplateSegment는 자산 경로의 틀 조각({id}, :id)이다. EscapedPath는 중괄호를 %7B·%7D로 쓴다.
func coverageTemplateSegment(seg string) bool {
	if strings.HasPrefix(seg, ":") && len(seg) > 1 {
		return true
	}
	lower := strings.ToLower(seg)
	return strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") && len(seg) > 2 ||
		strings.HasPrefix(lower, "%7b") && strings.HasSuffix(lower, "%7d") && len(seg) > 6
}

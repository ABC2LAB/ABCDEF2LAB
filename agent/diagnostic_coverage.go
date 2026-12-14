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
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/pathscope"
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

// GoalClassSessionConfig는 세션 처리·요청 위조·보안 설정·데이터 노출 고정 목표의 유형 값이다(작업 73 A4). 그 밖 유형 목표 문장이
// 목표 상한(2048바이트)에 거의 차서 따로 둔다. 두 목표는 같은 시험 범위 장부(coverageKinds 전체)로 확인한다.
const GoalClassSessionConfig = "Session, Request Forgery, Configuration and Data Exposure"

// coverageGoalClass는 prove_goal 전에 시험 범위 장부 확인을 받는 목표 유형인지다.
func coverageGoalClass(vulnClass string) bool {
	return vulnClass == GoalClassOtherTypes || vulnClass == GoalClassSessionConfig
}

// 진단 로그 goal_class 값(diagnosticlog 목표 유형 어휘, server goalLogClass와 같다). 세션·설정 목표를 "other"로 줄이면 두 목표가
// 같은 이름으로 미결 목록·보고서에 겹쳐 보인다.
const (
	GoalLogClassOther         = "other"
	GoalLogClassSessionConfig = "session_config"
)

// coverageGoalLogClass는 장부 확인 목표의 진단 로그 유형 값이다.
func coverageGoalLogClass(vulnClass string) string {
	if vulnClass == GoalClassSessionConfig {
		return GoalLogClassSessionConfig
	}
	return GoalLogClassOther
}

const coverageToolName = "record_coverage"

const coverageAbsentRoutesNote = "%d endpoint assets answered only 404/410 to this run's test-account requests (absent routes) and are not counted; a non-404 response makes them count again."

// coverageKinds는 그 밖 유형 목표 문장(goalOtherTypesCoverage)과 세션·설정 목표 문장(goalSessionConfigCoverage)의 표면 종류별 시험
// 목록과 같은 순서의 고정 유형이다. 대상과 무관하다. 뒤 넷(작업 73 A4)은 표준 점검 범주(OWASP WSTG 세션 관리·설정·정보 노출)
// 가운데 앞 아홉이 다루지 않던 것이다. 3회차까지 이 범주는 장부에 칸이 없어 시도·기록 자체가 없었다.
var coverageKinds = []string{
	"injection", "stored_script", "ssrf_redirect", "path_traversal", "user_enumeration",
	"mass_assignment", "numeric_and_replay", "token_handling", "known_versions",
	"session_handling", "request_forgery", "security_config", "data_exposure",
}

const (
	// coverageRecordVersion은 fact payload coverage 칸의 판이다.
	coverageRecordVersion = "coverage/v1"
	// coveragePayloadKey는 프로그램만 쓰는 payload 칸이다. record_fact는 summary·detail·evidence·confidence만 써서 이 칸을 만들 수 없다.
	coveragePayloadKey = "coverage"
	// 한 번에 받는 항목 수. 자산 수는 fact 앵커 상한(db.MaxTaskAssetMutationCount)을 따른다.
	coverageMaxEntries = 50
	// 해당 없음 이유 하나의 바이트 상한. 넘으면 거절하지 않고 글자 경계에서 줄여 받는다(clampCoverageReason).
	coverageMaxReasonBytes = 300
	// 목표 확인이 읽는 endpoint 자산·기록 fact 상한. 넘으면 확인할 수 없어 거절한다(시험 범위를 말할 수 없음).
	coverageMaxEndpoints = 5000
	coverageMaxRecords   = 2000
	// 거절 문장에 이름을 적는 자산 수.
	coverageRefusalListed = 10
	// coverageRefusalRepeatLimit은 목표를 미결로 닫는 연속 같은 거절 수다. 첫 거절로 빠진 것을 알린 뒤, 그 사이
	// 빠진 목록 변화도 새 E② 전송도 없이 두 번 더 같은 거절이면 모델이 이 회차에 고칠 수 없거나 고치지 않는 것으로 본다. 목표를 계속
	// 붙잡고 시간 상한까지 도는 것(12/5 공회전 53분)을 막는다. 같은 아이디 연속 실패 로그인 상한(회차당 3번)과 같은 크기다.
	coverageRefusalRepeatLimit = 3
	// coverageGapRecordLimit는 미결로 닫을 때 목표에 남기는 표면(·요청) 목록 하나의 상한이다. 넘는 것은 잘린 수(*_total)로
	// 남긴다. endpoint 상한(5000)을 다 실으면 목표 노드 하나가 수백 KB가 되어 보고서·회차 기록 읽기가 무거워진다.
	coverageGapRecordLimit = 200
)

// CoverageGapPayloadKey는 미결로 닫힌 그 밖 유형 목표 payload에 남기는 "시험하지 못한 것" 목록 칸이다(최민준 #1240 조건 1).
// 회차 기록(진단 실행 조회)·보고서가 읽는다. 모델에는 주지 않는다(list_goals·node_detail이 뺀다).
const CoverageGapPayloadKey = "unresolved_coverage"

// CoverageGapVersion은 CoverageGapRecord의 판이다.
const CoverageGapVersion = "coverage-gaps/v1"

// CoverageGapRecord는 같은 거절이 상한만큼 이어져 미결로 닫힌 순간의 확인 결과다. 목록마다 앞 coverageGapRecordLimit개와 전체 수를
// 남긴다. Cause는 확인하지 못한 거절의 원인이다(그때 목록은 비어 있다).
type CoverageGapRecord struct {
	Version           string               `json:"version"`
	Reason            string               `json:"reason"`
	Repeats           int                  `json:"repeats"`
	Cause             string               `json:"cause,omitempty"`
	Uncovered         []CoverageGapSurface `json:"uncovered"`
	UncoveredTotal    int                  `json:"uncovered_total"`
	Unsent            []CoverageGapSurface `json:"unsent"`
	UnsentTotal       int                  `json:"unsent_total"`
	Unregistered      []CoverageGapRequest `json:"unregistered_requests"`
	UnregisteredTotal int                  `json:"unregistered_requests_total"`
	// ObjectNoSession은 객체 ID를 받는데 이 회차 시험 계정 세션 요청이 닿지 않은 표면이다(D11 폭 하한, 켰을 때만).
	ObjectNoSession      []CoverageGapSurface `json:"object_no_session,omitempty"`
	ObjectNoSessionTotal int                  `json:"object_no_session_total,omitempty"`
	// ObjectSingleProbe는 객체 ID를 받는데 시험 계정 하나·경로 하나로만 요청한 표면이다(D11 깊이 하한, 켰을 때만).
	ObjectSingleProbe      []CoverageGapSurface `json:"object_single_probe,omitempty"`
	ObjectSingleProbeTotal int                  `json:"object_single_probe_total,omitempty"`
	// InjectionNoBaseline은 입력이 있고 주입을 tried로 적었는데 정상 처리 응답이 없는 표면이다(D11 깊이 하한, 켰을 때만).
	InjectionNoBaseline      []CoverageGapSurface `json:"injection_no_baseline,omitempty"`
	InjectionNoBaselineTotal int                  `json:"injection_no_baseline_total,omitempty"`
}

// CoverageGapSurface는 시험 범위가 모자란 endpoint 자산 하나다. Missing은 기록이 없거나 untested로 남은 유형이다(요청 없는 시도함이면 비어 있다).
type CoverageGapSurface struct {
	AssetID int64    `json:"asset_id"`
	Method  string   `json:"method,omitempty"`
	Path    string   `json:"path"`
	Missing []string `json:"missing,omitempty"`
}

// CoverageGapRequest는 작업 범위에 endpoint 자산이 없는데 이 회차에 보낸 진단 요청 하나(메서드·질의 뺀 경로)다.
type CoverageGapRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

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

// coverageEntry는 기록 항목 하나다. 적은 유형마다 tried·not_applicable·untested·signals 가운데 정확히 한 곳에 있다. untested는 그 표면에
// 적용되고 승인 메서드로 닿지만 이 기록에서 시험하지 않은 유형이다(다른 의도로 넘김·아직 안 함·승인 메서드 안에서 E② 차단). 목표 확인에서 빠진 유형으로 남는다
// (작업 63 R8: 12/9 흐름 확인 체인 세 대상 모두 "다른 인텐트에서 다룸"·"직접 요청 안 함"·"고의 미실행"·정책 차단을
// not_applicable에 넣어 시험하지 않은 유형으로 그 밖 유형 목표가 닫혔다). 옛 기록(칸 없음)은 빈 값이다.
type coverageEntry struct {
	AssetIDs      []int64                 `json:"asset_ids"`
	Tried         []string                `json:"tried"`
	NotApplicable []coverageNotApplicable `json:"not_applicable,omitempty"`
	Untested      []coverageNotApplicable `json:"untested,omitempty"`
	Signals       []coverageSignal        `json:"signals,omitempty"`
	SignalSent    map[int64]int           `json:"signal_sent,omitempty"`
	SignalSentBy  map[int64]map[int64]int `json:"signal_sent_by,omitempty"`
	TriedSent     map[int64]int           `json:"tried_sent,omitempty"`
}

type coverageRecord struct {
	Version string          `json:"version"`
	Entries []coverageEntry `json:"entries"`
	// IntentID는 기록을 쓴 Worker 의도다(프로그램이 씀, 작업 84 3바퀴 tried 출처). Planner 기록과 옛 기록은 0이다.
	IntentID int64 `json:"intent_id,omitempty"`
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

const coverageToolDescription = "Record which vulnerability kinds were tested on discovered endpoint assets of this task, and why each other kind needs no test or was not tested. " +
	"The other-vulnerability-types goal and the session, request forgery, configuration and data exposure goal can be proved only after every endpoint asset of this task has a record that accounts for all kinds. An endpoint recorded as tried must have a diagnostic request in this run's request records that was not rejected as malformed (HTTP 400, 415 or 422).\n" +
	"kinds: injection (SQL, NoSQL operators, server-side code or template evaluation, OS command), stored_script (script injection where a stored value is shown again), " +
	"ssrf_redirect (server-side request forgery and open redirect on URL- or host-like values), path_traversal (file- or path-like values), " +
	"user_enumeration (login, registration and password reset response differences), mass_assignment (write fields that only reads show, checked in every read of that record, not just one), " +
	"numeric_and_replay (negative, zero and very large values, repeated one-time actions), token_handling (signature, algorithm, expiry, weak signing secret), " +
	"known_versions (revealed library and framework versions against known vulnerabilities), " +
	"session_handling (Secure, HttpOnly and SameSite on cookies that keep a login or other state, read from responses without sending logout or extra login requests), " +
	"request_forgery (whether a forged cross-site request can make a cookie-authenticated state-changing request succeed), " +
	"security_config (security headers, banners, error or debug detail, default or sample files, directory listings), " +
	"data_exposure (personal, secret or internal fields a response does not need; other users' data shown without changing an object ID).\n" +
	"Each entry groups endpoint asset ids (from list_assets or list_untested_assets, type endpoint) that share the same result: tried lists the kinds actually tested " +
	"(a request the endpoint rejected as malformed did not reach what it targets, so it does not count: fix the request and send it again, or put the kind in untested); " +
	"not_applicable gives kinds that need no test on these endpoints, with a short reason: the kind does not occur there, or the approved methods cannot reach it; " +
	"untested gives kinds that apply and the approved methods can reach but that this record did not test (left to another intent or not gotten to), with a short reason. " +
	"If a kind was tested and its response showed an anomaly (an error, reflection, unexpected success, unneeded internal value or accepted write with unconfirmed effect) but no candidate or exclusion was concluded, record it in signals with a note and asset_ids naming only the assets where you saw it (required when the entry has multiple assets). Close it with tried in a later record only after that intent sends another request to the asset. " +
	"Each listed kind must appear exactly once in tried, not_applicable, untested or signals. Kinds left out of an entry are stored as untested and still count as missing. Record only what was actually tested: a kind in untested or signals still counts as missing for the goal " +
	"until a later record marks it tried; untested can also be resolved as not_applicable when no test is needed, but not_applicable never closes a signal. " +
	"An endpoint that takes input (a path value segment such as {id} or {name} or an object ID in its path, query keys, or body fields in its params) is an injection surface: " +
	"injection cannot be not_applicable there."

// coverageReasonDescription은 해당 없음 이유 칸 설명이다. 상한을 스키마에 적어 모델이 거절을 받기 전에 알게 한다(12/9 체인
// VAmPI: 상한이 설명에 없어 한국어 이유가 301~711바이트로 넘어 record_coverage 16번 중 5번 거절됐다).
var coverageReasonDescription = fmt.Sprintf("Why these kinds need no test on these endpoints (the kind does not occur there or the approved methods cannot reach it), at most %d bytes (about %d Korean characters); longer text is cut at that limit",
	coverageMaxReasonBytes, coverageMaxReasonBytes/3)

// coverageUntestedReasonDescription은 미시험 이유 칸 설명이다. 상한은 해당 없음 이유와 같다.
var coverageUntestedReasonDescription = fmt.Sprintf("Why these applicable kinds were not tested in this record, at most %d bytes (about %d Korean characters); longer text is cut at that limit",
	coverageMaxReasonBytes, coverageMaxReasonBytes/3)

// newCoverageTool은 진단 Worker·Planner의 record_coverage다. intentID가 0보다 크면(Worker) 그 의도에서 나온 fact로 잇는다.
// sent는 이 회차 E② 전송 요청이다. 받은 tried가 목표에 세어지지 않을 때 바로 알리는 데만 쓴다(nil이면 알리지 않음).
func newCoverageTool(store coverageStore, taskID, intentID int64, origin string, sent E2HTTPSentRequests, scope ...coverageToolScope) actool.CoreTool {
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
				"reason": str(coverageReasonDescription),
			}, "kinds", "reason")},
			"untested": map[string]any{"type": "array", "items": obj(map[string]any{
				"kinds":  kindSchema,
				"reason": str(coverageUntestedReasonDescription),
			}, "kinds", "reason")},
			"signals": map[string]any{"type": "array", "items": obj(map[string]any{
				"kinds":     kindSchema,
				"note":      str(coverageSignalNoteDescription),
				"asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Only entry asset ids where this signal was observed; required for multi-asset entries"},
			}, "kinds", "note")},
		}, "asset_ids", "tried")},
	}, "entries")
	description := coverageToolDescriptionFor(coverageFloorsFromEnv())
	if coverageProvenanceOn() {
		description += coverageProvenanceNote
	}
	return writeTool(coverageToolName, description, schema, func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var a struct {
			Entries []struct {
				AssetIDs      []json.RawMessage       `json:"asset_ids"`
				Tried         []string                `json:"tried"`
				NotApplicable []coverageNotApplicable `json:"not_applicable"`
				Untested      []coverageNotApplicable `json:"untested"`
				Signals       []coverageSignal        `json:"signals"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(in, &a); err != nil {
			return actool.Errorf("entries must be an array of {asset_ids, tried, not_applicable, untested, signals}"), nil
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
		byID := make(map[int64]db.EndpointAsset, len(endpoints))
		for _, e := range endpoints {
			known[e.ID] = true
			byID[e.ID] = e
		}
		entries := make([]coverageEntry, 0, len(a.Entries))
		shortened := 0
		var filled []string
		var recordRequests []E2HTTPSentRequest
		var recordSentOK bool
		if sent != nil {
			recordRequests, recordSentOK = sent()
		}
		for i, raw := range a.Entries {
			ids := pidList(raw.AssetIDs)
			if len(ids) != len(raw.AssetIDs) {
				return actool.Errorf(fmt.Sprintf("entries[%d].asset_ids must be positive integer asset ids", i)), nil
			}
			entry := coverageEntry{AssetIDs: ids, Tried: raw.Tried, NotApplicable: raw.NotApplicable, Untested: raw.Untested, Signals: raw.Signals}
			if problem := checkCoverageEntry(entry, known); problem != "" {
				return actool.Errorf(fmt.Sprintf("entries[%d]: %s", i, problem)), nil
			}
			if problem := checkCoverageSignalTargets(entry); problem != "" {
				return actool.Errorf(fmt.Sprintf("entries[%d]: %s", i, problem)), nil
			}
			if problem := coverageInputProblem(entry, byID); problem != "" {
				return actool.Errorf(fmt.Sprintf("entries[%d]: %s", i, problem)), nil
			}
			normalized, cut := normalizeCoverageEntry(entry)
			shortened += cut
			if len(normalized.Signals) > 0 || len(normalized.Tried) > 0 {
				counts := make(map[int64]int, len(normalized.AssetIDs))
				for _, assetID := range normalized.AssetIDs {
					if recordSentOK {
						counts[assetID] = intentRequestsTo(byID[assetID], intentID, recordRequests)
					}
				}
				if len(normalized.Signals) > 0 {
					normalized.SignalSent = counts
					if !recordSentOK {
						return actool.Errorf("signals need readable sent requests to save signal_sent_by; try again later"), nil
					}
					normalized.SignalSentBy = make(map[int64]map[int64]int)
					for _, group := range normalized.Signals {
						for _, assetID := range normalized.AssetIDs {
							if signalTargetsAsset(group, assetID) {
								normalized.SignalSentBy[assetID] = sentByIntentTo(byID[assetID], recordRequests)
							}
						}
					}
				}
				if len(normalized.Tried) > 0 {
					normalized.TriedSent = counts
				}
			}
			if missing := coverageMissingKinds(entry); len(missing) > 0 {
				filled = append(filled, fmt.Sprintf("entries[%d]: %s", i, strings.Join(missing, ", ")))
			}
			entries = append(entries, normalized)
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
			coveragePayloadKey: coverageRecord{Version: coverageRecordVersion, Entries: entries, IntentID: max(intentID, 0)},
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
		records, recordsTruncated, recordsErr := readCoverageRecords(store)
		recordsOK := recordsErr == nil && !recordsTruncated
		note := ""
		if shortened > 0 {
			note = fmt.Sprintf("; %d reasons or signal notes were longer than %d bytes and were cut at that limit", shortened, coverageMaxReasonBytes)
		}
		if len(filled) > 0 {
			note += "; omitted kinds stored as untested (" + strings.Join(filled, "; ") + ")"
		}
		counted := endpoints
		if recordSentOK {
			if len(scope) > 0 {
				counted, _ = coverageWithoutExcluded(counted, scope[0].excluded)
				counted, _, _ = coverageWithoutUnapprovedMethods(counted, scope[0].methods)
			}
			var absent []db.EndpointAsset
			counted, absent = coverageWithoutAbsentRoutes(counted, recordRequests)
			if len(absent) > 0 {
				note += "; " + fmt.Sprintf(coverageAbsentRoutesNote, len(absent))
			}
		}
		if recordsOK {
			remaining = len(uncoveredEndpointsWithSignals(counted, records, openCoverageSignals(records, counted)))
		}
		if coverageProvenanceOn() && recordSentOK {
			checked := records
			if !recordsOK {
				checked = []coverageRecord{{Version: coverageRecordVersion, IntentID: max(intentID, 0), Entries: entries}}
			}
			filtered, drops := coverageWithProvenance(checked, counted, recordRequests)
			if recordsOK {
				remaining = len(uncoveredEndpointsWithSignals(counted, filtered, openCoverageSignals(filtered, counted)))
			}
			note += coverageProvenanceWriteNote(intentID, drops)
		}
		if remaining < 0 {
			return actool.Text(fmt.Sprintf("coverage recorded for %d endpoint assets (fact %d)%s", len(anchors), id, note)), nil
		}
		return actool.Text(fmt.Sprintf("coverage recorded for %d endpoint assets (fact %d); %d of %d endpoint assets of this task still lack a complete coverage record%s",
			len(anchors), id, remaining, len(counted), note)), nil
	})
}

type coverageToolScope struct {
	excluded E2HTTPExcludedPaths
	methods  E2HTTPModelMethods
}

// coverageDuplicateRule은 유형 중복 거절 끝에 한 번 붙이는 규칙이다. coverageSignalNotTried는 tried와 signals에 같은 유형을
// 함께 적었을 때만 더한다. 2026-12-15 qwen4 Juice Shop: 시험했고 이상 신호도 본 유형을 두 곳에 적어, 어느 칸끼리 겹쳤는지
// 없는 "appears more than once"만 받고 같은 항목을 여섯 번 다시 보냈다(그중 셋은 이미 거절된 배치 그대로).
const (
	coverageDuplicateRule  = "each listed kind must appear exactly once in tried, not_applicable, untested or signals"
	coverageSignalNotTried = "a kind you tested whose response showed an anomaly without a concluded candidate or exclusion goes only in signals, not also in tried"
)

// coverageDuplicate는 겹친 유형 하나를 나온 칸 모두와 칸마다 나온 횟수와 함께 적는다. places는 나온 차례대로의 칸 이름이다.
func coverageDuplicate(kind string, places []string) string {
	var order []string
	count := make(map[string]int, len(places))
	for _, place := range places {
		if count[place] == 0 {
			order = append(order, place)
		}
		count[place]++
	}
	parts := make([]string, 0, len(order))
	for _, place := range order {
		switch n := count[place]; n {
		case 1:
			parts = append(parts, "in "+place)
		case 2:
			parts = append(parts, "twice in "+place)
		default:
			parts = append(parts, fmt.Sprintf("%d times in %s", n, place))
		}
	}
	return fmt.Sprintf("kind %q appears more than once (%s)", kind, strings.Join(parts, " and "))
}

// checkCoverageEntry는 적은 유형이 항목마다 한 번씩(tried·not_applicable·untested·signals 가운데 한 곳) 있는지, 자산이 작업
// 범위의 endpoint인지 본다. 겹친 유형은 다시 보낼 때 한 번에 고치도록 그 항목에서 겹친 것을 모두 칸 이름과 함께 돌려준다.
// 모르는 유형·빈 이유 같은 다른 문제는 지금처럼 처음 것만 바로 돌려준다.
func checkCoverageEntry(e coverageEntry, known map[int64]bool) string {
	if len(e.AssetIDs) == 0 || len(e.AssetIDs) > db.MaxTaskAssetMutationCount {
		return fmt.Sprintf("asset_ids must have 1 to %d endpoint asset ids", db.MaxTaskAssetMutationCount)
	}
	for _, id := range e.AssetIDs {
		if !known[id] {
			return fmt.Sprintf("asset %d is not an endpoint asset of this task (use list_assets with type endpoint)", id)
		}
	}
	// 유형마다 나온 칸을 모두 모아 두고 끝에서 겹친 것만 알린다. 세 번 이상 나온 유형도 칸을 빠뜨리지 않는다(Codex 리뷰 12/15).
	places := make(map[string][]string, len(coverageKinds))
	var order []string
	mark := func(kind, group string) string {
		if !slices.Contains(coverageKinds, kind) {
			return fmt.Sprintf("unknown kind %q (kinds: %s)", kind, strings.Join(coverageKinds, ", "))
		}
		if len(places[kind]) == 0 {
			order = append(order, kind)
		}
		places[kind] = append(places[kind], group)
		return ""
	}
	for _, kind := range e.Tried {
		if problem := mark(kind, "tried"); problem != "" {
			return problem
		}
	}
	for _, group := range []struct {
		name  string
		items []coverageNotApplicable
	}{{"not_applicable", e.NotApplicable}, {"untested", e.Untested}} {
		for _, n := range group.items {
			// 긴 이유는 거절하지 않고 normalizeCoverageEntry가 줄인다. 이유는 사람이 읽는 설명이고 판정·목표 확인에 쓰이지 않는다.
			if strings.TrimSpace(n.Reason) == "" {
				return "each " + group.name + " item needs a non-empty reason"
			}
			if len(n.Kinds) == 0 {
				return "each " + group.name + " item needs kinds"
			}
			for _, kind := range n.Kinds {
				if problem := mark(kind, group.name); problem != "" {
					return problem
				}
			}
		}
	}
	for _, signal := range e.Signals {
		if strings.TrimSpace(signal.Note) == "" {
			return "each signals item needs a non-empty note"
		}
		if len(signal.Kinds) == 0 {
			return "each signals item needs kinds"
		}
		for _, kind := range signal.Kinds {
			if problem := mark(kind, "signals"); problem != "" {
				return problem
			}
		}
	}
	var duplicates []string
	signalTried := false
	for _, kind := range order {
		if len(places[kind]) < 2 {
			continue
		}
		duplicates = append(duplicates, coverageDuplicate(kind, places[kind]))
		signalTried = signalTried || (slices.Contains(places[kind], "tried") && slices.Contains(places[kind], "signals"))
	}
	if len(duplicates) == 0 {
		return ""
	}
	out := strings.Join(duplicates, "; ") + "; " + coverageDuplicateRule
	if signalTried {
		out += "; " + coverageSignalNotTried
	}
	return out
}

// 입력에서만 신호 자산 범위를 요구한다. 저장된 옛 다자산 기록은 asset_ids 없이도 읽는다.
func checkCoverageSignalTargets(e coverageEntry) string {
	for i, signal := range e.Signals {
		if len(signal.AssetIDs) == 0 {
			if len(e.AssetIDs) > 1 {
				return fmt.Sprintf("signals[%d].asset_ids is required: list only entry assets where the anomaly was observed", i)
			}
			continue
		}
		seen := map[int64]bool{}
		for _, id := range signal.AssetIDs {
			if id <= 0 || !slices.Contains(e.AssetIDs, id) || seen[id] {
				return fmt.Sprintf("signals[%d].asset_ids must contain only distinct ids from entry asset_ids where the anomaly was observed", i)
			}
			seen[id] = true
		}
	}
	return ""
}

func coverageMissingKinds(e coverageEntry) []string {
	seen := map[string]bool{}
	for _, kind := range e.Tried {
		seen[kind] = true
	}
	for _, items := range [][]coverageNotApplicable{e.NotApplicable, e.Untested} {
		for _, item := range items {
			for _, kind := range item.Kinds {
				seen[kind] = true
			}
		}
	}
	for _, signal := range e.Signals {
		for _, kind := range signal.Kinds {
			seen[kind] = true
		}
	}
	var missing []string
	for _, kind := range coverageKinds {
		if !seen[kind] {
			missing = append(missing, kind)
		}
	}
	return missing
}

// coverageInputKind는 입력이 있는 표면에서 해당 없음으로 받지 않는 유형이다(작업 74). 주입은 서버가 처리하는 입력 값 하나만
// 있어도 성립할 수 있어, 입력이 있는 표면에서 "적용되지 않는다"는 판단은 시험 없이는 나오지 않는다. 4차 체인(12/10) VAmPI에서
// Planner가 /users/v1/<이름> 자산을 "파라미터 없는 읽기 전용 출력"으로 해당 없음에 넣어 목표가 닫혔고, 3차에 그 경로로 잡은
// 주입 후보를 놓쳤다. 다른 유형(경로 조작·SSRF 등)은 입력의 뜻에 따라 정말 해당 없을 수 있어 막지 않는다.
const coverageInputKind = "injection"

// coverageInputLabelLimit는 거절 글에 적는 입력 수 상한이다.
const coverageInputLabelLimit = 6

// coverageInputProblem은 항목이 입력 있는 자산의 주입을 해당 없음으로 적었으면 거절 글을, 아니면 빈 글을 돌려준다.
func coverageInputProblem(e coverageEntry, byID map[int64]db.EndpointAsset) string {
	notApplicable := false
	for _, n := range e.NotApplicable {
		if slices.Contains(n.Kinds, coverageInputKind) {
			notApplicable = true
		}
	}
	if !notApplicable {
		return ""
	}
	for _, id := range e.AssetIDs {
		ep, ok := byID[id]
		if !ok {
			continue
		}
		inputs := endpointInputs(ep)
		if len(inputs) == 0 {
			continue
		}
		listed := inputs
		more := ""
		if len(listed) > coverageInputLabelLimit {
			more = fmt.Sprintf(" and %d more", len(listed)-coverageInputLabelLimit)
			listed = listed[:coverageInputLabelLimit]
		}
		return fmt.Sprintf("injection cannot be not_applicable for asset %d %s because it takes input (%s%s). A value the server processes can carry injection, so record injection as tried after sending injection variants in those inputs, or as untested.",
			id, endpointLabel(ep), strings.Join(listed, "; "), more)
	}
	return ""
}

// endpointInputs는 자산이 받는 입력이다: 틀 조각({id}, :name)·객체 ID 모양 조각(숫자·UUID·긴 16진수)인 경로 값, URL 질의 이름,
// 자산 params의 이름(헤더·쿠키 위치 제외: 인증·세션 값이라 이 판단의 입력으로 치지 않는다). 순서는 경로·질의·params 순이고
// 같은 것은 한 번만 적는다.
func endpointInputs(ep db.EndpointAsset) []string {
	var out []string
	seen := map[string]bool{}
	add := func(label string) {
		if !seen[label] {
			seen[label] = true
			out = append(out, label)
		}
	}
	if u, err := url.Parse(ep.URL); err == nil {
		for _, segment := range strings.Split(u.EscapedPath(), "/") {
			decoded := segment
			if unescaped, err := url.PathUnescape(segment); err == nil {
				decoded = unescaped
			}
			if coverageTemplateSegment(segment) {
				add("path value " + decoded)
			} else if coverageIDSegment(decoded) {
				add("path value " + decoded + " (object ID)")
			}
		}
		if q, err := url.ParseQuery(u.RawQuery); err == nil {
			names := make([]string, 0, len(q))
			for name := range q {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				add("query " + name)
			}
		}
	}
	for _, p := range ep.Params {
		switch p.Location {
		case "header", "cookie":
			continue
		case "path":
			add("path value {" + p.Name + "}")
		case "":
			add("parameter " + p.Name)
		default:
			add(p.Location + " " + p.Name)
		}
	}
	return out
}

// coverageOmittedReason은 모델이 이 기록에서 적지 않은 유형에 프로그램이 붙이는 이유다.
const coverageOmittedReason = "not listed in this entry"

// normalizeCoverageEntry는 저장할 모양으로 정리하고, 상한을 넘어 줄인 이유 수를 같이 낸다.
func normalizeCoverageEntry(e coverageEntry) (coverageEntry, int) {
	out := coverageEntry{AssetIDs: slices.Clone(e.AssetIDs), Tried: slices.Clone(e.Tried)}
	slices.Sort(out.AssetIDs)
	out.AssetIDs = slices.Compact(out.AssetIDs)
	if out.Tried == nil {
		out.Tried = []string{}
	}
	shortened := 0
	clamp := func(items []coverageNotApplicable) []coverageNotApplicable {
		var kept []coverageNotApplicable
		for _, n := range items {
			reason, cut := clampCoverageReason(strings.TrimSpace(n.Reason))
			if cut {
				shortened++
			}
			kept = append(kept, coverageNotApplicable{Kinds: slices.Clone(n.Kinds), Reason: reason})
		}
		return kept
	}
	out.NotApplicable = clamp(e.NotApplicable)
	out.Untested = clamp(e.Untested)
	for _, signal := range e.Signals {
		note, cut := clampCoverageReason(strings.TrimSpace(signal.Note))
		if cut {
			shortened++
		}
		out.Signals = append(out.Signals, coverageSignal{Kinds: slices.Clone(signal.Kinds), Note: note, AssetIDs: slices.Clone(signal.AssetIDs)})
	}
	out.SignalSent = e.SignalSent
	out.SignalSentBy = e.SignalSentBy
	out.TriedSent = e.TriedSent
	if missing := coverageMissingKinds(e); len(missing) > 0 {
		out.Untested = append(out.Untested, coverageNotApplicable{Kinds: missing, Reason: coverageOmittedReason})
	}
	return out, shortened
}

// clampCoverageReason은 이유를 coverageMaxReasonBytes 안으로 줄인다. 글자(UTF-8) 중간에서 자르지 않고, 줄였다는 표시(…)를 상한
// 안에 붙인다. 모델이 고칠 상한을 모른 채 같은 거절을 되풀이하지 않게 거절 대신 줄여 받는다(#1219 Bash timeout과 같은 방식).
func clampCoverageReason(reason string) (string, bool) {
	if len(reason) <= coverageMaxReasonBytes {
		return reason, false
	}
	const mark = "…"
	limit := coverageMaxReasonBytes - len(mark)
	for limit > 0 && !utf8.RuneStart(reason[limit]) {
		limit--
	}
	return strings.TrimRightFunc(reason[:limit], unicode.IsSpace) + mark, true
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
	// triedKinds는 어느 기록에서든 tried로 적힌 유형이다(D11 깊이 하한이 주입 시도함을 본다).
	triedKinds map[string]bool
	// injectionUntestedLast는 이 자산의 주입을 모델이 마지막으로 untested로 적었는지다(기록 순서 = 사실 id 순, 항목 순).
	// 출처 부족으로 프로그램이 옮긴 untested는 모델의 철회가 아니므로 깊이 하한 ②에서 세지 않는다.
	injectionUntestedLast bool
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
					c = &endpointCoverage{accounted: map[string]bool{}, triedKinds: map[string]bool{}}
					out[id] = c
				}
				for _, kind := range e.Tried {
					c.accounted[kind] = true
					c.triedKinds[kind] = true
					c.tried = true
					if kind == coverageInputKind {
						c.injectionUntestedLast = false
					}
				}
				for _, n := range e.NotApplicable {
					for _, kind := range n.Kinds {
						c.accounted[kind] = true
						if kind == coverageInputKind {
							c.injectionUntestedLast = false
						}
					}
				}
				for _, n := range e.Untested {
					if n.Reason != coverageProvenanceUntestedReason && n.Reason != coverageOmittedReason && slices.Contains(n.Kinds, coverageInputKind) {
						c.injectionUntestedLast = true
					}
				}
				// untested는 채우지 않는다: 다른 기록이 tried·not_applicable로 적기 전까지 빠진 유형이다.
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
	return uncoveredEndpointsWithSignals(endpoints, records, nil)
}

func uncoveredEndpointsWithSignals(endpoints []db.EndpointAsset, records []coverageRecord, open []openCoverageSignal) []uncoveredEndpoint {
	byID := coverageByEndpoint(records)
	for _, signal := range open {
		if c := byID[signal.asset.ID]; c != nil {
			delete(c.accounted, signal.kind)
		}
	}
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
// 빠진 (자산, 유형) 전체 목록·요청 없는 시도함 자산 목록(거절 문장처럼 앞 10개로 자르지 않음)과 E② 전송 요청 수로
// 만든다. 그래서 그 사이 빠진 목록이 변하거나 새 전송이 있으면 같은 거절이 아니다. unavailable은 프로그램이 확인하지
// 못한 거절이다(모델이 고칠 수 없음).
type coverageVerdict struct {
	refusal, signature string
	unavailable        bool
	// 미결로 닫을 때 남길 목록(전체). cause는 확인하지 못한 거절의 원인이다.
	cause     string
	uncovered []uncoveredEndpoint
	// unsent는 닿은 진단 요청이 없는 시도함 자산이다: 요청이 없거나 모두 형식 거절(400·415·422)을 받았다.
	unsent       []db.EndpointAsset
	unregistered []E2HTTPSentRequest
	// floors는 D11 하한을 채우지 못한 자산이다(diagnostic_coverage_floor.go).
	floors coverageFloorGaps
}

// coverageGoalCheck는 두 시험 범위 목표 prove_goal의 공통 확인이다(회차 전체 기준, 인용 노드 무관). 작업 범위에 endpoint 자산이
// 없고 이 회차 E② 진단 요청도 없으면 확인할 대상이 없어 받는다.
func coverageGoalCheck(store coverageStore, taskID int64, sent E2HTTPSentRequests) coverageVerdict {
	return coverageGoalCheckExcluding(store, taskID, sent, nil)
}

// coverageGoalCheckExcluding은 운영자 제외 경로(excluded)에 걸리는 endpoint 자산을 분모에서 뺀 확인이다(작업 84). 그런 자산은
// E②가 모든 진단 요청을 거부해 '시도함'이 될 수 없고, 입력이 있으면 주입을 '해당 없음'으로도 적을 수 없어 목표가 영영
// 닫히지 않았다(12/12 VAmPI: 제외 경로 PUT 비밀번호 변경 자산 하나 때문에 두 목표가 미결, Planner가 의도 0건으로 확인만
// 되풀이). 판정은 E② 정책으로만 하고 모델의 말은 쓰지 않는다. excluded가 nil이거나 빈 목록이면 모든 자산을 센다.
func coverageGoalCheckExcluding(store coverageStore, taskID int64, sent E2HTTPSentRequests, excluded E2HTTPExcludedPaths) coverageVerdict {
	return coverageGoalCheckReach(store, taskID, sent, excluded, nil)
}

// coverageGoalCheckReach는 E②가 보내지 않는 끝점(운영자 제외 경로, 승인 메서드 밖)을 분모에서 빼고 확인한다(작업 84).
func coverageGoalCheckReach(store coverageStore, taskID int64, sent E2HTTPSentRequests, excluded E2HTTPExcludedPaths, methods E2HTTPModelMethods) coverageVerdict {
	// 그 밖 유형 목표와 세션·설정 목표가 같은 장부로 확인하므로 거절 머리말은 두 목표에 같이 맞게 쓴다(작업 73 A4).
	const prefix = "prove_goal refused for this coverage goal: "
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
	if errors.Is(err, errCoverageInventoryIncomplete) {
		return coverageUnavailable("inventory_incomplete", recordCount, sentCount, prefix+"some endpoints that discovery selected for this task could not be added to its endpoint assets yet, so coverage cannot be checked; try again later.")
	}
	if err != nil {
		log.Printf("[prove_goal] 작업=%d endpoint 자산 읽기 실패 오류 유형=%T", taskID, err)
		return coverageUnavailable("endpoints_unreadable", recordCount, sentCount, prefix+"the endpoint assets of this task could not be read; try again later.")
	}
	if truncated {
		return coverageUnavailable("endpoints_over_limit", recordCount, sentCount, prefix+fmt.Sprintf("this task has more than %d endpoint assets, so coverage cannot be checked.", coverageMaxEndpoints))
	}
	if sent == nil {
		return coverageUnavailable("unwired", recordCount, nil, prefix+"this run's E2 request records could not be read, so tried endpoints cannot be checked.")
	}
	endpoints, policyExcluded := coverageWithoutExcluded(endpoints, excluded)
	endpoints, methodExcluded, allowedMethods := coverageWithoutUnapprovedMethods(endpoints, methods)
	var absent []db.EndpointAsset
	if sentOK {
		endpoints, absent = coverageWithoutAbsentRoutes(endpoints, requests)
	}
	if len(endpoints) == 0 {
		// 제외 경로 자산을 뺀 뒤에도 같은 규칙이다. 남은 자산은 0인데 다른 진단 요청이 있으면 시험한 표면을 기록할 수 없으므로
		// 거절한다(최민준 #1240 조건 2). 요청을 읽지 못하면 0인지 알 수 없어 거절한다.
		if !sentOK {
			return coverageUnavailable("requests_unreadable", recordCount, nil, prefix+"this run's E2 request records could not be read, so it cannot be confirmed that nothing was tested.")
		}
		unregistered := coverageRequestsWithoutAssets(requests, absent)
		if len(unregistered) == 0 {
			return coverageVerdict{}
		}
		v := unregisteredRequestsVerdict(prefix, unregistered, recordCount)
		if policyExcluded > 0 {
			v.refusal += fmt.Sprintf(" Operator-excluded endpoint assets not counted: %d.", policyExcluded)
		}
		if methodExcluded > 0 {
			v.refusal += fmt.Sprintf(" Endpoint assets with a method E2 does not allow (allowed: %s) not counted: %d.", strings.Join(allowedMethods, ", "), methodExcluded)
		}
		if len(absent) > 0 {
			v.refusal += " " + fmt.Sprintf(coverageAbsentRoutesNote, len(absent))
		}
		return v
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
	var drops []coverageProvenanceDrop
	if coverageProvenanceOn() {
		records, drops = coverageWithProvenance(records, endpoints, requests)
	}
	openSignals := openCoverageSignals(records, endpoints)
	uncovered := uncoveredEndpointsWithSignals(endpoints, records, openSignals)
	drops = provenanceDropsMissing(drops, uncovered)
	byID := coverageByEndpoint(records)
	var unsent, rejected []db.EndpointAsset
	for _, ep := range endpoints {
		c := byID[ep.ID]
		if c == nil || !c.tried {
			continue
		}
		switch endpointReachOf(ep, requests) {
		case reachNone:
			unsent = append(unsent, ep)
		case reachRejected:
			rejected = append(rejected, ep)
		}
	}
	floors := coverageFloorCheck(coverageFloorsFromEnv(), endpoints, requests, byID)
	uncovered = withMissingKind(uncovered, endpoints, floors.injectionWithdrawn, coverageInputKind)
	if len(uncovered) == 0 && len(unsent) == 0 && len(rejected) == 0 && floors.empty() {
		return coverageVerdict{}
	}
	sig := sha256.New()
	fmt.Fprintf(sig, "gap|requests=%d|uncovered=", len(requests))
	for _, u := range uncovered {
		fmt.Fprintf(sig, "%d:%s;", u.asset.ID, strings.Join(u.missing, ","))
	}
	sig.Write([]byte("|unsent="))
	for _, ep := range unsent {
		fmt.Fprintf(sig, "%d;", ep.ID)
	}
	sig.Write([]byte("|rejected="))
	for _, ep := range rejected {
		fmt.Fprintf(sig, "%d;", ep.ID)
	}
	floors.writeSignature(sig)
	writeProvenanceSignature(sig, drops)
	writeOpenSignalsSignature(sig, openSignals)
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
	if len(rejected) > 0 {
		fmt.Fprintf(&b, "%d endpoint assets are recorded as tried, but every diagnostic request to them in this run was rejected as malformed (HTTP 400, 415 or 422), so the tests did not reach what they target:", len(rejected))
		for i, ep := range rejected {
			if i == coverageRefusalListed {
				fmt.Fprintf(&b, " and %d more", len(rejected)-i)
				break
			}
			fmt.Fprintf(&b, " asset %d %s;", ep.ID, endpointLabel(ep))
		}
		b.WriteString(" Fix the request so the endpoint accepts it for processing and send it again, or record those kinds as untested. ")
	}
	floors.writeRefusal(&b)
	writeProvenanceRefusal(&b, drops)
	writeOpenSignalsRefusal(&b, openSignals)
	if policyExcluded > 0 {
		fmt.Fprintf(&b, "Operator-excluded endpoint assets not counted: %d. E2 refuses every request to them, so they need no coverage record. ", policyExcluded)
	}
	if methodExcluded > 0 {
		fmt.Fprintf(&b, "Endpoint assets with a method E2 does not allow in this run (allowed: %s) not counted: %d; they need no coverage record. ", strings.Join(allowedMethods, ", "), methodExcluded)
	}
	if len(absent) > 0 {
		fmt.Fprintf(&b, coverageAbsentRoutesNote+" ", len(absent))
	}
	b.WriteString("Kinds recorded as untested are listed as missing. Test the applicable kinds on them (or record with record_coverage why a kind needs no test there), then call prove_goal again.")
	// 미결 기록에는 형식 거절만 받은 표면도 '닿은 요청 없는 시도함 표면'으로 함께 남긴다(사람용 목록, 거절 글은 둘을 나눠 알림).
	return coverageVerdict{refusal: b.String(), signature: hex.EncodeToString(sig.Sum(nil)), uncovered: uncovered, unsent: append(unsent, rejected...), floors: floors}
}

// coverageWithoutAbsentRoutes는 시험 계정에 귀속된 요청을 포함해 맞는 요청 모두가 404·410인
// 구체 경로만 분모에서 뺀다. 상태를 모르는 요청이나 객체 ID·틀 경로는 보수적으로 남긴다.
func coverageWithoutAbsentRoutes(endpoints []db.EndpointAsset, requests []E2HTTPSentRequest) ([]db.EndpointAsset, []db.EndpointAsset) {
	if len(requests) == 0 {
		return endpoints, nil
	}
	// ID·틀 경로를 아래에서 제외하므로 후보의 경로 맞춤은 정확한 경로 문자열에 한정된다.
	byPath := make(map[string][]E2HTTPSentRequest)
	for _, request := range requests {
		byPath[request.Path] = append(byPath[request.Path], request)
	}
	kept := make([]db.EndpointAsset, 0, len(endpoints))
	var absent []db.EndpointAsset
	for _, ep := range endpoints {
		path, ok := endpointMatchPath(ep)
		if !ok {
			kept = append(kept, ep)
			continue
		}
		concrete := true
		for _, segment := range strings.Split(path, "/") {
			if coverageIDSegment(segment) || coverageTemplateSegment(segment) {
				concrete = false
				break
			}
		}
		if !concrete {
			kept = append(kept, ep)
			continue
		}
		matched, account, absentOnly := false, false, true
		for _, request := range byPath[path] {
			if !endpointSentMatches(ep, path, request) {
				continue
			}
			matched = true
			account = account || request.Account != ""
			if request.Status != 404 && request.Status != 410 {
				absentOnly = false
				break
			}
		}
		if matched && account && absentOnly {
			absent = append(absent, ep)
		} else {
			kept = append(kept, ep)
		}
	}
	return kept, absent
}

// 분모에서 뺀 경로에 보낸 404·410 요청은 등록되지 않은 표면 요청으로 다시 세지 않는다.
func coverageRequestsWithoutAssets(requests []E2HTTPSentRequest, absent []db.EndpointAsset) []E2HTTPSentRequest {
	if len(absent) == 0 {
		return requests
	}
	byPath := make(map[string][]db.EndpointAsset, len(absent))
	for _, ep := range absent {
		if path, ok := endpointMatchPath(ep); ok {
			byPath[path] = append(byPath[path], ep)
		}
	}
	var kept []E2HTTPSentRequest
	for _, request := range requests {
		found := false
		for _, ep := range byPath[request.Path] {
			path, ok := endpointMatchPath(ep)
			if ok && endpointSentMatches(ep, path, request) {
				found = true
				break
			}
		}
		if !found {
			kept = append(kept, request)
		}
	}
	return kept
}

// 진단 Planner의 참고용 자산 커버리지와 미기록 목록도 목표와 같은 회차 분모를 쓴다.
// 전송 기록이나 자산 목록이 불완전하면 제외를 추측하지 않는다.
func coverageRunExcludedIDs(ctx context.Context, as *db.AssetStore, taskID int64) ([]int64, int, error) {
	read := E2HTTPSentRequestsFrom(ctx)
	if !isE2HTTPPlanning(ctx) || as == nil || read == nil {
		return nil, 0, nil
	}
	requests, ok := read()
	if !ok {
		return nil, 0, errors.New("sent_requests_unreadable")
	}
	endpoints, truncated, err := as.TaskEndpointAssets(taskID, coverageMaxEndpoints)
	if err != nil {
		return nil, 0, err
	}
	if truncated {
		return nil, 0, errors.New("endpoint_assets_over_limit")
	}
	excluded, absent := coverageExcludedIDs(endpoints, requests, E2HTTPExcludedPathsFrom(ctx), E2HTTPModelMethodsFrom(ctx))
	return excluded, absent, nil
}

func coverageExcludedIDs(endpoints []db.EndpointAsset, requests []E2HTTPSentRequest, paths E2HTTPExcludedPaths, methods E2HTTPModelMethods) ([]int64, int) {
	counted, _ := coverageWithoutExcluded(endpoints, paths)
	counted, _, _ = coverageWithoutUnapprovedMethods(counted, methods)
	counted, absent := coverageWithoutAbsentRoutes(counted, requests)
	keep := make(map[int64]bool, len(counted))
	for _, ep := range counted {
		keep[ep.ID] = true
	}
	var excluded []int64
	for _, ep := range endpoints {
		if !keep[ep.ID] {
			excluded = append(excluded, ep.ID)
		}
	}
	return excluded, len(absent)
}

// coverageWithoutUnapprovedMethods는 승인 메서드 밖 메서드의 endpoint 자산을 빼고, 뺀 수와 승인 메서드 목록을 준다. 목록을
// 모르거나 비면 아무것도 빼지 않는다. 메서드가 비었거나 알 수 없는 자산('*' 등)은 그대로 센다(보낼 수 없다고 확신할 때만 뺀다).
func coverageWithoutUnapprovedMethods(endpoints []db.EndpointAsset, methods E2HTTPModelMethods) ([]db.EndpointAsset, int, []string) {
	var allowed []string
	if methods != nil {
		allowed = methods()
	}
	if len(allowed) == 0 {
		return endpoints, 0, nil
	}
	ok := make(map[string]bool, len(allowed))
	for _, m := range allowed {
		ok[strings.ToUpper(m)] = true
	}
	kept := make([]db.EndpointAsset, 0, len(endpoints))
	for _, ep := range endpoints {
		m := strings.ToUpper(strings.TrimSpace(ep.Method))
		if coverageConcreteMethod(m) && !ok[m] {
			continue
		}
		kept = append(kept, ep)
	}
	return kept, len(endpoints) - len(kept), allowed
}

// coverageConcreteMethod는 자산 메서드가 E②가 판정하는 구체 메서드인지다. 그 밖(빈 값·'*'·모르는 이름)은 빼지 않는다.
func coverageConcreteMethod(m string) bool {
	switch m {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		return true
	}
	return false
}

// coverageWithoutExcluded는 운영자 제외 경로에 걸리는 endpoint 자산을 빼고, 뺀 수를 준다. 경로는 풀린 경로로 맞춘다(E②가
// 요청 경로를 맞추는 방식과 같음). 주소를 읽지 못한 자산은 그대로 센다.
func coverageWithoutExcluded(endpoints []db.EndpointAsset, excluded E2HTTPExcludedPaths) ([]db.EndpointAsset, int) {
	var patterns []string
	if excluded != nil {
		patterns = excluded()
	}
	if len(patterns) == 0 {
		return endpoints, 0
	}
	kept := make([]db.EndpointAsset, 0, len(endpoints))
	for _, ep := range endpoints {
		if u, err := url.Parse(ep.URL); err == nil && u.Path != "" && pathscope.ExcludedAny(u.Path, patterns) {
			continue
		}
		kept = append(kept, ep)
	}
	return kept, len(endpoints) - len(kept)
}

// unregisteredRequestsVerdict는 작업 범위에 endpoint 자산이 없는데 이 회차에 진단 요청이 있는 거절이다. 요청은 메서드·경로로
// 줄여 정렬한다. signature는 줄인 요청 전체와 기록 수로 만든다.
func unregisteredRequestsVerdict(prefix string, requests []E2HTTPSentRequest, recordCount *int) coverageVerdict {
	seen := map[E2HTTPSentRequest]bool{}
	var distinct []E2HTTPSentRequest
	for _, r := range requests {
		// 경로를 남기지 못한 송신은 빈 경로 그대로 기록한다. 거절 글은 sentPathLabel을 쓴다.
		key := E2HTTPSentRequest{Method: strings.ToUpper(r.Method), Path: r.Path}
		if !seen[key] {
			seen[key] = true
			distinct = append(distinct, key)
		}
	}
	slices.SortFunc(distinct, func(a, b E2HTTPSentRequest) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Method, b.Method)
	})
	records := "?"
	if recordCount != nil {
		records = strconv.Itoa(*recordCount)
	}
	sig := sha256.New()
	fmt.Fprintf(sig, "unregistered|records=%s|requests=%d|", records, len(requests))
	for _, r := range distinct {
		fmt.Fprintf(sig, "%s %s;", r.Method, r.Path)
	}
	var b strings.Builder
	b.WriteString(prefix)
	fmt.Fprintf(&b, "this run sent diagnostic requests to %d method and path pairs, but this task has no endpoint assets in scope to record their coverage:", len(distinct))
	for i, r := range distinct {
		if i == coverageRefusalListed {
			fmt.Fprintf(&b, " and %d more", len(distinct)-i)
			break
		}
		fmt.Fprintf(&b, " %s %s;", r.Method, sentPathLabel(r.Path))
	}
	b.WriteString(" Register the tested endpoints with insert_assets, record their coverage with record_coverage, then call prove_goal again.")
	return coverageVerdict{refusal: b.String(), signature: hex.EncodeToString(sig.Sum(nil)), unregistered: distinct}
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
	return coverageVerdict{refusal: refusal, signature: "unavailable|" + cause + "|records=" + count(records) + "|requests=" + count(requests), unavailable: true, cause: cause}
}

// coverageRefusalStreaks는 시험 범위 목표마다 연속 같은 거절 수를 센다. Planner가 라운드를 넘어 가진다(목표 id는 노드 id라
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
	// gaps는 미결로 닫을 때 목표에 남기는 목록이다(unresolved가 있을 때만).
	gaps *CoverageGapRecord
}

func decideCoverageGoal(streaks *coverageRefusalStreaks, goalID int64, v coverageVerdict) coverageGoalDecision {
	n := streaks.observe(goalID, v)
	d := coverageGoalDecision{refusal: v.refusal, repeats: n}
	if v.refusal != "" && n >= coverageRefusalRepeatLimit {
		d.unresolved = GoalUnresolvedCoverageIncomplete
		if v.unavailable {
			d.unresolved = GoalUnresolvedCoverageUnavailable
		}
		d.gaps = coverageGapRecordOf(v, d.unresolved, n)
	}
	return d
}

// coverageGapRecordOf는 거절 하나의 목록을 상한까지 줄여 남길 기록으로 만든다.
func coverageGapRecordOf(v coverageVerdict, reason string, repeats int) *CoverageGapRecord {
	r := &CoverageGapRecord{Version: CoverageGapVersion, Reason: reason, Repeats: repeats, Cause: v.cause,
		Uncovered: []CoverageGapSurface{}, Unsent: []CoverageGapSurface{}, Unregistered: []CoverageGapRequest{},
		UncoveredTotal: len(v.uncovered), UnsentTotal: len(v.unsent), UnregisteredTotal: len(v.unregistered)}
	for _, u := range v.uncovered[:min(len(v.uncovered), coverageGapRecordLimit)] {
		r.Uncovered = append(r.Uncovered, CoverageGapSurface{AssetID: u.asset.ID, Method: u.asset.Method, Path: endpointPath(u.asset), Missing: append([]string(nil), u.missing...)})
	}
	for _, ep := range v.unsent[:min(len(v.unsent), coverageGapRecordLimit)] {
		r.Unsent = append(r.Unsent, CoverageGapSurface{AssetID: ep.ID, Method: ep.Method, Path: endpointPath(ep)})
	}
	for _, q := range v.unregistered[:min(len(v.unregistered), coverageGapRecordLimit)] {
		r.Unregistered = append(r.Unregistered, CoverageGapRequest{Method: q.Method, Path: q.Path})
	}
	r.ObjectNoSession, r.ObjectNoSessionTotal = gapSurfaces(v.floors.objectNoSession)
	r.ObjectSingleProbe, r.ObjectSingleProbeTotal = gapSurfaces(v.floors.objectSingleProbe)
	r.InjectionNoBaseline, r.InjectionNoBaselineTotal = gapSurfaces(v.floors.injectionNoBaseline)
	return r
}

// withoutCoverageGaps는 모델에 주는 노드 사본에서 미결 목록 칸을 뺀다. 닫힌 목표는 다시 증명하지 않으므로 모델에 필요 없고,
// 목록(최대 수백 표면)이 list_goals 결과를 키운다. 칸이 없으면 그대로 돌려준다.
func withoutCoverageGaps(n *db.Node) *db.Node {
	if n == nil || n.Kind != db.KindGoal || !strings.Contains(string(n.Payload), CoverageGapPayloadKey) {
		return n
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(n.Payload, &payload) != nil {
		return n
	}
	if _, ok := payload[CoverageGapPayloadKey]; !ok {
		return n
	}
	delete(payload, CoverageGapPayloadKey)
	raw, err := json.Marshal(payload)
	if err != nil {
		return n
	}
	copy := *n
	copy.Payload = raw
	return &copy
}

func endpointLabel(ep db.EndpointAsset) string {
	path := endpointPath(ep)
	if ep.Method == "" {
		return path
	}
	return ep.Method + " " + path
}

// sentPathLabel은 전송 요청 경로의 표시다. 보호 값 검사로 비교 경로를 남기지 못한 송신은 경로가 비어 있다.
func sentPathLabel(path string) string {
	if path == "" {
		return "[path unavailable]"
	}
	return path
}

// endpointPath는 자산 URL의 경로다. URL을 읽지 못하면 원문 대신 고정 표시를 쓴다.
func endpointPath(ep db.EndpointAsset) string {
	path := "[invalid endpoint URL]"
	if u, err := url.Parse(ep.URL); err == nil {
		path = u.EscapedPath()
		if path == "" {
			path = "/"
		}
	}
	return path
}

// endpointRequested는 endpoint 자산에 이 회차 E② 전송 요청이 있었는지다. 메서드가 같고(자산 메서드가 비면 아무 메서드)
// 질의를 뺀 경로가 같거나, 조각 수가 같고 다른 조각이 모두 ID 모양(숫자·UUID·긴 16진수·이메일)이거나 자산 쪽이 틀 조각이면 같다고 본다.
// coverageRejectedStatuses는 요청 자체를 형식 오류로 거절한 응답이다(400 잘못된 요청, 415 지원하지 않는 형식, 422 처리할 수 없는
// 본문). 이 응답만 받은 시험은 노린 처리에 닿지 않았다(작업 68 R7). 12/9 crAPI 2차에서 Worker가 연산자 페이로드를 JSON 문자열
// 안에 넣어 깨진 본문의 422 뒤 주입 없음으로 결론 냈고, 형식 거절을 받은 쓰기 표면 8곳 중 4곳(VAmPI 3곳 중 2곳)이 받아들여진
// 요청 없이 끝났다. 401·403은 넣지 않는다: 토큰 처리 시험처럼 그 거절 자체가 시험 결과인 유형이 있다. 상태를 모르는 요청(0)은
// 닿은 것으로 친다(거절을 늘리지 않는 쪽).
var coverageRejectedStatuses = map[int]bool{400: true, 415: true, 422: true}

// endpointReach는 자산 하나에 간 이 회차 진단 요청의 모양이다.
type endpointReach int

const (
	// reachNone은 맞는 요청이 하나도 없다.
	reachNone endpointReach = iota
	// reachRejected는 맞는 요청이 모두 형식 거절을 받았다.
	reachRejected
	// reachReached는 형식 거절이 아닌 응답을 받은(또는 응답을 모르는) 요청이 있다.
	reachReached
)

func endpointReachOf(ep db.EndpointAsset, sent []E2HTTPSentRequest) endpointReach {
	u, err := url.Parse(ep.URL)
	if err != nil {
		return reachNone
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	reach := reachNone
	for _, s := range sent {
		if ep.Method != "" && !strings.EqualFold(ep.Method, s.Method) {
			continue
		}
		if !coveragePathMatches(path, s.Path) {
			continue
		}
		if !coverageRejectedStatuses[s.Status] {
			return reachReached
		}
		reach = reachRejected
	}
	return reach
}

var (
	coverageUUIDSegment  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	coverageHexSegment   = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	coverageNumSegment   = regexp.MustCompile(`^[0-9]+$`)
	coverageEmailSegment = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}@[A-Za-z0-9-]{1,63}(\.[A-Za-z0-9-]{1,63})+$`)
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
	if decoded, err := url.PathUnescape(seg); err == nil {
		seg = decoded
	}
	return coverageNumSegment.MatchString(seg) || coverageUUIDSegment.MatchString(seg) || coverageHexSegment.MatchString(seg) || coverageEmailSegment.MatchString(seg)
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

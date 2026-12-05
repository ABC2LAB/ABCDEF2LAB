package diagnosisflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 흐름 사건 원장(#1126 근본 해결, 2026-12-04 사용자 지시). 공개 스냅숏의 events는 최근 32줄이고 48KiB 압축 때 가장 먼저
// 줄어드는 미리보기다. 원장은 회차의 흐름 사건을 회차 안 순번(seq)으로 하나도 지우지 않고 남긴다. 사건은 그 사건을 만든 상태
// 저장과 같은 트랜잭션에 들어가므로(Postgres.write) 상태와 원장이 어긋나지 않는다. E② 요청 기록의 정본은 그대로 E② 저널이다.
// 원장은 흐름 사건(탐색·관찰·단계 변경·흐름이 본 요청 결과)의 정본이고, 저널을 대신하거나 고치지 않는다.

// LogFormat은 원장 행의 계약 판이다.
const LogFormat = "abc2lab.workflow-log/v1"

// EventPageFormat은 원장 조회 응답(쪽)의 계약 판이다.
const EventPageFormat = "abc2lab.workflow-events/v1"

const (
	// DefaultEventPageSize·MaxEventPageSize는 한 쪽의 줄 수다(E② 요청 전체 기록의 기본 쪽 크기와 같다).
	DefaultEventPageSize = 100
	MaxEventPageSize     = 100
	// MaxEventPageBytes는 한 쪽을 JSON으로 썼을 때의 상한이다. 보호 IPC 봉투(64KiB)에 응답 머리·커서 몫을 남긴다.
	MaxEventPageBytes = 40 << 10
	// eventPageReserve는 쪽 머리(형식·식별자·커서·건수)의 몫이다. 줄을 더할 때 이만큼을 먼저 잡는다.
	eventPageReserve = 1 << 10
)

// 이력 상태. 기록 없음(흐름이 없는 회차)은 상태가 아니라 workflow_not_started 오류다.
const (
	// HistoryComplete: 회차 처음부터 원장에 남겼고, 저장된 마지막 순번까지 빈 줄이 없다.
	HistoryComplete = "complete"
	// HistoryPartial: 원장이 없어 revision 이력에 남은 사건만 모았다. 저장 전에 지워진 사건은 되살릴 수 없다.
	HistoryPartial = "partial"
	// HistoryIncomplete: 원장이 있지만 빈 순번이 있거나, 마지막 사건을 저장하지 못한 채 회차가 끝났다.
	HistoryIncomplete = "incomplete"
)

// 이력 상태의 까닭.
const (
	// HistoryLegacyRun: 원장 표가 생기기 전에 시작한 회차다.
	HistoryLegacyRun = "legacy_run"
	// HistoryLedgerNotInstalled: 이 설치 DB에 원장 표·권한이 없다(update.sh는 새 표를 만들지 않는다).
	HistoryLedgerNotInstalled = "ledger_not_installed"
	// HistoryLedgerGap: 원장 줄 수가 저장된 마지막 순번과 다르다.
	HistoryLedgerGap = "ledger_gap"
	// HistoryProjectionFailed: 흐름 기록 저장 실패로 회차가 끝났다(마지막 사건과 상태가 저장되지 않았다).
	HistoryProjectionFailed = "workflow_projection_failed"
)

// ErrEventCursor는 형식이 틀린 커서다. ErrEventCursorBinding은 다른 회차·다른 이력 방식에서 받은 커서다.
var (
	ErrEventCursor        = errors.New("workflow_events_cursor_invalid")
	ErrEventCursorBinding = errors.New("workflow_events_cursor_mismatch")
)

// LogEntry는 원장 한 줄이다. Event는 공개 스냅숏의 사건과 같은 칸이고 Seq가 회차 안 고유 번호다. 같은 시각·종류·메서드·
// 경로라도 다른 사건이면 다른 Seq를 갖는다.
type LogEntry struct {
	Event
	// Stage는 사건을 만든 저장 시점의 흐름 단계다. revision 이력에서 모은 줄은 모른다(빈 값).
	Stage string `json:"stage,omitempty"`
	// Revision은 이 사건을 처음 저장한 상태 판이다. 관찰 저장을 미룬 사건은 다음 저장 판에 같이 들어가므로 판과 사건은
	// 1:1이 아니다.
	Revision uint64 `json:"revision"`
	// ExplorationSessionRef·ExplorationSeq는 탐색 관찰 사건이 가리키는 탐색 경계 기록이다(관찰 줄에만).
	ExplorationSessionRef string `json:"exploration_session_ref,omitempty"`
	ExplorationSeq        uint64 `json:"exploration_seq,omitempty"`
}

// EventQuery는 원장 조회 조건이다. 둘 다 비면 가장 최근 쪽, Before는 그보다 오래된 쪽, After는 그 뒤에 생긴 쪽이다.
type EventQuery struct {
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// EventPage는 원장 조회의 한 쪽이다. 줄은 늘 순번 오름차순이다.
type EventPage struct {
	Format string     `json:"format"`
	JobID  string     `json:"job_id"`
	TaskID string     `json:"task_id"`
	RunRef string     `json:"run_ref"`
	Events []LogEntry `json:"events"`
	// OlderCursor는 이 쪽보다 오래된 줄을 받을 before 값이다(더 없으면 없다).
	OlderCursor string `json:"older_cursor,omitempty"`
	// NewerCursor는 이 쪽 뒤에 생긴 줄을 받을 after 값이다(늘 있다).
	NewerCursor string `json:"newer_cursor"`
	HasOlder    bool   `json:"has_older"`
	HasNewer    bool   `json:"has_newer"`
	// Total은 이 조회 시점에 저장소에 있는 줄 수다(원장이면 저장된 줄, 부분 이력이면 모은 줄).
	Total         uint64 `json:"total"`
	HistoryState  string `json:"history_state"`
	HistoryReason string `json:"history_reason,omitempty"`
}

var eventCursorPattern = regexp.MustCompile(`^w1\.([lr])\.([0-9a-f]{16})\.(0|[1-9][0-9]{0,18})$`)

// eventBinding은 커서를 회차에 묶는 값이다. 비밀이 아니다(위조해도 자기 회차의 다른 쪽을 읽을 뿐이다). 다른 회차의 커서를
// 잘못 붙이는 것만 막는다.
func eventBinding(jobID, taskID, runRef string) string {
	sum := sha256.Sum256([]byte(jobID + "\x00" + taskID + "\x00" + runRef))
	return hex.EncodeToString(sum[:8])
}

func encodeEventCursor(binding string, recovered bool, n uint64) string {
	kind := "l"
	if recovered {
		kind = "r"
	}
	return "w1." + kind + "." + binding + "." + strconv.FormatUint(n, 10)
}

// ValidEventCursor는 커서 모양만 본다(회차 결속은 조회 때 본다).
func ValidEventCursor(raw string) bool { return eventCursorPattern.MatchString(raw) }

func decodeEventCursor(raw, binding string, recovered bool) (uint64, error) {
	m := eventCursorPattern.FindStringSubmatch(raw)
	if m == nil {
		return 0, ErrEventCursor
	}
	n, err := strconv.ParseUint(m[3], 10, 63)
	if err != nil {
		return 0, ErrEventCursor
	}
	if m[2] != binding || (m[1] == "r") != recovered {
		return 0, ErrEventCursorBinding
	}
	return n, nil
}

// ValidEventQuery는 조회 조건 모양을 본다.
func ValidEventQuery(q EventQuery) bool {
	if q.Before != "" && q.After != "" || q.Limit < 0 || q.Limit > MaxEventPageSize {
		return false
	}
	return (q.Before == "" || ValidEventCursor(q.Before)) && (q.After == "" || ValidEventCursor(q.After))
}

func validLogEntry(e LogEntry, recovered bool) bool {
	if e.Seq == 0 || e.Revision == 0 || e.At.IsZero() || !validEventText(e.Kind, 64) || e.Kind == "" || !validEventText(e.Method, 16) ||
		!validEventText(e.Path, 512) || e.Status < 0 || e.Status > 599 || !validEventText(e.CallRef, 128) || !validEventText(e.AttemptID, 128) ||
		(e.CallRef == "") != (e.AttemptID == "") || !validEventText(e.Stage, 32) || !validEventText(e.ExplorationSessionRef, 128) {
		return false
	}
	// 원장 줄은 단계를 늘 남기고, 모은 줄은 단계를 모른다.
	return recovered == (e.Stage == "")
}

func validEventText(s string, limit int) bool {
	return len(s) <= limit && !strings.ContainsAny(s, "\x00\r\n")
}

// ValidEventPage는 보호 IPC 응답의 쪽 모양을 본다. 줄 순번은 오름차순이고 겹치지 않는다.
func ValidEventPage(p EventPage, jobID string) bool {
	recovered := p.HistoryState == HistoryPartial
	switch {
	case p.Format != EventPageFormat || p.JobID == "" || p.JobID != jobID || p.TaskID == "" || p.RunRef == "" || p.Events == nil || len(p.Events) > MaxEventPageSize:
		return false
	case p.HistoryState == HistoryComplete && p.HistoryReason != "":
		return false
	case p.HistoryState == HistoryPartial && p.HistoryReason != HistoryLegacyRun && p.HistoryReason != HistoryLedgerNotInstalled:
		return false
	case p.HistoryState == HistoryIncomplete && p.HistoryReason != HistoryLedgerGap && p.HistoryReason != HistoryProjectionFailed:
		return false
	case p.HistoryState != HistoryComplete && p.HistoryState != HistoryPartial && p.HistoryState != HistoryIncomplete:
		return false
	case !ValidEventCursor(p.NewerCursor) || p.HasOlder != (p.OlderCursor != "") || p.OlderCursor != "" && !ValidEventCursor(p.OlderCursor):
		return false
	case uint64(len(p.Events)) > p.Total:
		return false
	}
	var last uint64
	for _, e := range p.Events {
		if !validLogEntry(e, recovered) || e.Seq <= last {
			return false
		}
		last = e.Seq
	}
	raw, err := json.Marshal(p)
	return err == nil && len(raw) <= MaxEventPageBytes
}

// eventDirection은 조회 방향이다.
type eventDirection int

const (
	eventsNewest eventDirection = iota // 가장 최근 쪽
	eventsBefore                       // 기준 순번보다 오래된 쪽
	eventsAfter                        // 기준 순번 뒤에 생긴 쪽
)

// eventWindow는 조회 하나의 기준이다. last는 저장소에 있는 가장 큰 순번(없으면 0), total은 줄 수다.
type eventWindow struct {
	binding   string
	recovered bool
	direction eventDirection
	anchor    uint64
	limit     int
	last      uint64
	total     uint64
}

// resolveEventQuery는 조건을 회차에 맞춰 푼다. 커서는 이 회차·이 이력 방식에서 받은 것이어야 하고, 저장소에 있는 범위를
// 넘으면 안 된다(after는 마지막 순번까지, before는 1부터 마지막+1까지). 넘는 커서를 받으면 그 사이 줄이 빠질 수 있다.
func resolveEventQuery(q EventQuery, binding string, recovered bool, last, total uint64) (eventWindow, error) {
	if !ValidEventQuery(q) {
		return eventWindow{}, ErrEventCursor
	}
	w := eventWindow{binding: binding, recovered: recovered, limit: q.Limit, last: last, total: total}
	if w.limit == 0 {
		w.limit = DefaultEventPageSize
	}
	switch {
	case q.After != "":
		n, err := decodeEventCursor(q.After, binding, recovered)
		if err != nil {
			return eventWindow{}, err
		}
		if n > last {
			return eventWindow{}, ErrEventCursor
		}
		w.direction, w.anchor = eventsAfter, n
	case q.Before != "":
		n, err := decodeEventCursor(q.Before, binding, recovered)
		if err != nil {
			return eventWindow{}, err
		}
		if n == 0 || n > last+1 {
			return eventWindow{}, ErrEventCursor
		}
		w.direction, w.anchor = eventsBefore, n
	}
	return w, nil
}

// page는 저장소가 읽어 온 줄로 쪽을 만든다. rows는 조회 방향 순서다(최근 쪽·before는 순번 내림차순, after는 오름차순).
// first는 저장소에 있는 가장 작은 순번이다(없으면 0).
func (w eventWindow) page(base EventPage, rows []LogEntry, first uint64) EventPage {
	base.Format = EventPageFormat
	base.Total = w.total
	kept := make([]LogEntry, 0, len(rows))
	used := eventPageReserve
	for _, e := range rows {
		raw, _ := json.Marshal(e)
		// 줄 하나는 늘 싣는다(한 줄은 상한보다 훨씬 작다). 넘으면 거기서 끊고 남은 줄은 다음 쪽으로 넘긴다.
		if len(kept) > 0 && used+len(raw)+1 > MaxEventPageBytes {
			break
		}
		used += len(raw) + 1
		kept = append(kept, e)
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Seq < kept[j].Seq })
	base.Events = kept
	if len(kept) == 0 {
		switch w.direction {
		case eventsBefore:
			// before=n에 줄이 없으면 n보다 오래된 줄은 없다. 뒤는 n-1부터 이어 받는다.
			base.NewerCursor = encodeEventCursor(w.binding, w.recovered, w.anchor-1)
		default:
			// 최근 쪽이 비면 저장소가 비었다. after=n이 비면 n이 마지막 순번이다(resolveEventQuery).
			base.NewerCursor = encodeEventCursor(w.binding, w.recovered, w.anchor)
			if w.total > 0 {
				base.HasOlder = true
				base.OlderCursor = encodeEventCursor(w.binding, w.recovered, w.anchor+1)
			}
		}
		return base
	}
	low, high := kept[0].Seq, kept[len(kept)-1].Seq
	base.HasOlder = first != 0 && first < low
	base.HasNewer = high < w.last
	if base.HasOlder {
		base.OlderCursor = encodeEventCursor(w.binding, w.recovered, low)
	}
	base.NewerCursor = encodeEventCursor(w.binding, w.recovered, high)
	return base
}

// recoveredEvent는 원장 없는 회차에서 revision 이력의 사건 하나다. 같은 사건은 여러 판에 그대로 실려 있어 값이 같은 것을
// 하나로 친다. 한 판 안에서 값이 같은 사건이 둘 이상이면 판마다 센 가장 큰 수까지만 남긴다(지어내지 않는다).
type recoveredEvent struct {
	event    Event
	revision uint64
	ordinal  int64
}

// recoveredEntries는 시험에서 복원한 사건을 시각·처음 보인 판·판 안 순서로 줄 세운다.
func recoveredEntries(events []recoveredEvent) []LogEntry {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if !a.event.At.Equal(b.event.At) {
			return a.event.At.Before(b.event.At)
		}
		if a.revision != b.revision {
			return a.revision < b.revision
		}
		return a.ordinal < b.ordinal
	})
	out := make([]LogEntry, 0, len(events))
	for i, e := range events {
		ev := e.event
		ev.Seq = uint64(i + 1)
		out = append(out, LogEntry{Event: ev, Revision: e.revision})
	}
	return out
}

// pageFromList는 메모리에 있는 전체 줄(순번 오름차순)에서 조건에 맞는 쪽을 만든다. 모은 이력에 쓴다.
func pageFromList(base EventPage, all []LogEntry, binding string, recovered bool, q EventQuery) (EventPage, error) {
	var first, last uint64
	if len(all) > 0 {
		first, last = all[0].Seq, all[len(all)-1].Seq
	}
	w, err := resolveEventQuery(q, binding, recovered, last, uint64(len(all)))
	if err != nil {
		return EventPage{}, err
	}
	var rows []LogEntry
	if w.direction == eventsAfter {
		for _, e := range all {
			if e.Seq > w.anchor && len(rows) < w.limit {
				rows = append(rows, e)
			}
		}
	} else {
		for i := len(all) - 1; i >= 0 && len(rows) < w.limit; i-- {
			if w.direction == eventsNewest || all[i].Seq < w.anchor {
				rows = append(rows, all[i])
			}
		}
	}
	return w.page(base, rows, first), nil
}

// eventTime은 저장소에서 읽은 시각을 UTC로 맞춘다(화면이 같은 표기로 받게).
func eventTime(t time.Time) time.Time { return t.UTC() }

// Events는 이 회차의 사건 이력 한 쪽을 저장소에서 읽는다. 메모리 상태는 보지 않는다(원장이 정본이다). 저장소가 읽기를 못 하면
// 실패다. 잠금을 잡지 않으므로 저장과 겹쳐도 되고, 대상 송신·모델 호출은 없다.
func (c *Controller) Events(ctx context.Context, owner string, q EventQuery) (EventPage, error) {
	r, ok := c.store.(EventReader)
	if !ok {
		return EventPage{}, ErrUnavailable
	}
	return r.ReadEvents(ctx, owner, c.binding.JobID, q)
}

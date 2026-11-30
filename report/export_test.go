package report

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// 내보내기는 글(이름·유형·요약·증거·보고서·작업 설명·note·URL)을 가리지 않는다(DLP 폐기 ⑥-2a). 파일 이름만 정해진
// 심각도와 숫자 ID다. 원본은 바꾸지 않는다.
func TestExportKeepsFreeText(t *testing.T) {
	const secret = "private-export-canary-7e83"
	f := sampleDBFinding()
	f.Name, f.VulnClass, f.Summary = secret, secret, secret
	f.Evidence, f.Report, f.TaskDescription = secret, secret, secret
	f.TrafficBindings[0].Note = secret
	f.TrafficBindings[0].Snapshot.URL = "https://" + secret + "/?token=" + secret
	before, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"markdown": FindingsMarkdown([]*db.DBFinding{f}, time.Time{}),
		"single":   SingleFindingMarkdown(f, time.Time{}),
		"csv":      string(FindingsCSV([]*db.DBFinding{f})),
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(out, secret) || strings.Contains(out, "[REDACTED]") {
				t.Fatal("export masked free text")
			}
		})
	}
	if FindingFilename(f) != "high_finding_123.md" {
		t.Fatalf("filename = %q", FindingFilename(f))
	}
	for _, out := range []string{FindingsMarkdown([]*db.DBFinding{f}, time.Time{}), SingleFindingMarkdown(f, time.Time{})} {
		if !strings.Contains(out, "https://"+secret+"/?token="+secret) {
			t.Fatal("traffic URL masked")
		}
	}
	after, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("export mutated source evidence")
	}
}

func TestGraphReportKeepsFreeText(t *testing.T) {
	const secret = "private-graph-canary-4b17"
	payload, err := json.Marshal(map[string]any{
		"name": secret + "-name", "vulnclass": secret, "severity": "high",
		"summary": secret + "-summary", "evidence": map[string]string{"poc": secret + "-poc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := Markdown(Input{Title: secret + "-title", Goal: secret + "-goal", Findings: []*db.Node{{Payload: payload}}})
	for _, kept := range []string{"-title", "-goal", "-name", "-summary"} {
		if !strings.Contains(out, secret+kept) {
			t.Fatalf("graph report lost %s", kept)
		}
	}
	// 판정 노드의 증거는 {"poc": …} 객체다(원본 ARTEX). PoC 칸에는 그 글만 싣는다(JSON 원문을 통째로 싣지 않음).
	if !strings.Contains(out, "```\n"+secret+"-poc\n```") || strings.Contains(out, `"poc"`) {
		t.Fatalf("graph report PoC is not the stored poc text:\n%s", out)
	}
	for raw, want := range map[string]string{`"plain-poc-text"`: "plain-poc-text", `{"other":1}`: `{"other":1}`, `null`: ""} {
		if got := findingPoC(json.RawMessage(raw)); got != want {
			t.Fatalf("findingPoC(%s) = %q, want %q", raw, got, want)
		}
	}
	if strings.Contains(out, "[REDACTED]") {
		t.Fatal("graph report still masks")
	}
}

func TestProjectFindingsPreservesMetadataAndOwnsCopies(t *testing.T) {
	f := sampleDBFinding()
	task, node := int64(51), int64(61)
	f.TaskID, f.NodeID, f.AssetIDs = &task, &node, []int64{71}
	f.TrafficCount = 99 // The frozen bindings are the export count authority.
	f.ReportEvidenceVersion = 1
	f.TrafficBindings[0].Role = "proof"
	f.TrafficBindings[0].Snapshot.ReqLen, f.TrafficBindings[0].Snapshot.RespLen = 12, 34
	before, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ProjectFindings([]*db.DBFinding{f})
	if err != nil {
		t.Fatal(err)
	}
	v := out[0]
	if v.ID != 123 || *v.TaskID != task || *v.NodeID != node || v.AssetIDs[0] != 71 || v.TrafficCount != 1 ||
		v.EvidenceVersion != 2 || v.ReportEvidenceVersion != 1 || v.Severity != "high" || v.Status != "confirmed" ||
		!v.CreatedAt.Equal(f.CreatedAt) || v.TrafficBindings[0].ID != 9 || v.TrafficBindings[0].Role != "proof" ||
		v.TrafficBindings[0].Snapshot.Method != "POST" || v.TrafficBindings[0].Snapshot.Status != 200 ||
		v.TrafficBindings[0].Snapshot.ReqLen != 12 || v.TrafficBindings[0].Snapshot.RespLen != 34 {
		t.Fatal("safe metadata changed")
	}
	again, err := ProjectFindings(out)
	if err != nil || !reflect.DeepEqual(out, again) {
		t.Fatal("projection is not idempotent")
	}
	*v.TaskID, *v.NodeID, v.AssetIDs[0], v.TrafficBindings[0].ID = 1, 2, 3, 4
	after, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("export aliases source references or slices")
	}
}

// 정해지지 않은 심각도·상태·역할·메서드도 그대로 싣는다(가리지 않음). 정렬·집계·파일 이름에서는 미분류로 센다.
func TestProjectFindingsUnknownEnums(t *testing.T) {
	for _, unknown := range []string{"", " HIGH ", "private-enum-canary", "GET\r\nAuthorization: private-enum-canary"} {
		f := sampleDBFinding()
		f.Severity, f.Status = unknown, unknown
		f.TrafficBindings[0].Role, f.TrafficBindings[0].Snapshot.Method = unknown, unknown
		out, err := ProjectFindings([]*db.DBFinding{f})
		if err != nil {
			t.Fatal(err)
		}
		v := out[0]
		if v.Severity != unknown || v.Status != unknown || v.TrafficBindings[0].Role != unknown || v.TrafficBindings[0].Snapshot.Method != unknown {
			t.Fatal("unknown enum was replaced")
		}
		if FindingFilename(f) != "unknown_finding_123.md" || !strings.Contains(FindingsMarkdown([]*db.DBFinding{f}, time.Time{}), "| 미분류 | 1 |") {
			t.Fatal("unknown severity not counted as unclassified")
		}
	}
	critical, odd := sampleDBFinding(), sampleDBFinding()
	critical.ID, critical.Severity, odd.Severity = 1, "critical", "private-enum-canary"
	items := []*db.DBFinding{odd, critical}
	sortFindingsForExport(items)
	if items[0] != critical {
		t.Fatal("unknown severity sorted before critical")
	}
}

func TestProjectFindingsBlocksInvalidMetadata(t *testing.T) {
	cases := map[string]func(*db.DBFinding){
		"finding-id":       func(f *db.DBFinding) { f.ID = -1 },
		"task-id":          func(f *db.DBFinding) { n := int64(-1); f.TaskID = &n },
		"node-id":          func(f *db.DBFinding) { n := int64(-1); f.NodeID = &n },
		"asset-id":         func(f *db.DBFinding) { f.AssetIDs = []int64{-1} },
		"version":          func(f *db.DBFinding) { f.EvidenceVersion = -1 },
		"report-version":   func(f *db.DBFinding) { f.ReportEvidenceVersion = -1 },
		"finding-time":     func(f *db.DBFinding) { f.CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
		"binding-id":       func(f *db.DBFinding) { f.TrafficBindings[0].ID = -1 },
		"binding-owner":    func(f *db.DBFinding) { f.TrafficBindings[0].FindingID = 999 },
		"binding-position": func(f *db.DBFinding) { f.TrafficBindings[0].Position = -1 },
		"binding-time":     func(f *db.DBFinding) { f.TrafficBindings[0].CreatedAt = time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC) },
		"snapshot-time": func(f *db.DBFinding) {
			f.TrafficBindings[0].Snapshot.CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		},
		"captured-time":   func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.CapturedAt = -1 },
		"request-length":  func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.ReqLen = -1 },
		"response-length": func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.RespLen = -1 },
		"status-low":      func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.Status = 99 },
		"status-high":     func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.Status = 600 },
		"bindings-limit":  func(f *db.DBFinding) { f.TrafficBindings = make([]db.FindingTrafficBinding, maxExportBindings+1) },
		"assets-limit":    func(f *db.DBFinding) { f.AssetIDs = make([]int64, maxExportAssets+1) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := sampleDBFinding()
			change(f)
			out, err := ProjectFindings([]*db.DBFinding{f})
			if !errors.Is(err, ErrExportBlocked) || out != nil {
				t.Fatal("invalid metadata was exported")
			}
			if FindingsMarkdown([]*db.DBFinding{f}, time.Time{}) != blockedReport || SingleFindingMarkdown(f, time.Time{}) != blockedReport || string(FindingsCSV([]*db.DBFinding{f})) != blockedReport {
				t.Fatal("renderer fell back after a blocked projection")
			}
		})
	}
	for _, fs := range [][]*db.DBFinding{{nil}, make([]*db.DBFinding, MaxFindings+1)} {
		if out, err := ProjectFindings(fs); out != nil || !errors.Is(err, ErrExportBlocked) {
			t.Fatal("invalid collection exported")
		}
	}
}

func TestGraphReportFailsClosed(t *testing.T) {
	for name, raw := range map[string]string{
		"syntax": `{"summary":"private-json-canary"`,
		"type":   `{"severity":200}`,
		"array":  `["private-json-canary"]`,
	} {
		t.Run(name, func(t *testing.T) {
			if Markdown(Input{Findings: []*db.Node{{Payload: json.RawMessage(raw)}}}) != blockedReport {
				t.Fatal("invalid graph payload did not fail closed")
			}
		})
	}
	big := json.RawMessage(`{"summary":"` + strings.Repeat("x", maxGraphBytes) + `"}`)
	if Markdown(Input{Findings: []*db.Node{{Payload: big}}}) != blockedReport {
		t.Fatal("graph payload over the total limit exported")
	}
	for _, in := range []Input{
		{Findings: []*db.Node{nil}},
		{Findings: make([]*db.Node, MaxFindings+1)},
		{AssetCounts: map[string]int{"private-count": -1}},
		{AssetCounts: map[string]int{"a": maxExportCount, "b": 1}},
		{GeneratedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if Markdown(in) != blockedReport {
			t.Fatal("invalid graph metadata exported")
		}
	}
}

// 어떤 글이든 그대로 옮기고(가리지 않음), 메타데이터(심각도·상태·메서드·HTTP 상태)를 바꾸지 않으며, 파일 이름에는 싣지 않는다.
func FuzzExportKeepsTextAndMetadata(f *testing.F) {
	for _, seed := range []string{"Authorization: Bearer test", "=HYPERLINK(\"fixture\")", "```\n# injected", "\x00\xff", "한글 개인정보"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 128<<10 {
			return
		}
		secret := "fuzz-private-canary-" + text
		v := sampleDBFinding()
		v.Name, v.VulnClass, v.Summary, v.Evidence, v.Report, v.Worker, v.TaskDescription = secret, secret, secret, secret, secret, secret, secret
		b := &v.TrafficBindings[0]
		b.SnapshotID, b.Note = secret, secret
		b.Snapshot.ID, b.Snapshot.SourceTrafficID, b.Snapshot.URL, b.Snapshot.ContentType, b.Snapshot.ReqHead, b.Snapshot.RespHead, b.Snapshot.ReqHash, b.Snapshot.RespHash = secret, secret, secret, secret, secret, secret, secret, secret
		out, err := ProjectFindings([]*db.DBFinding{v})
		if err != nil {
			t.Fatal(err)
		}
		p, pb := out[0], out[0].TrafficBindings[0]
		for _, field := range []string{p.Name, p.VulnClass, p.Summary, p.Evidence, p.Report, p.TaskDescription, pb.SnapshotID, pb.Note,
			pb.Snapshot.ID, pb.Snapshot.SourceTrafficID, pb.Snapshot.URL, pb.Snapshot.ContentType, pb.Snapshot.ReqHead, pb.Snapshot.RespHead, pb.Snapshot.ReqHash, pb.Snapshot.RespHash} {
			if field != secret {
				t.Fatal("free text changed")
			}
		}
		if strings.Contains(FindingFilename(v), "fuzz-private-canary-") {
			t.Fatal("free text reached the filename")
		}
		if p.Severity != "high" || p.Status != "confirmed" || pb.Snapshot.Method != "POST" || pb.Snapshot.Status != 200 {
			t.Fatal("metadata lost")
		}
	})
}

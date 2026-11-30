package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

const reportExportCanary = "report-export-private-canary-8f31"

// 증거 본문(요청·응답). 내보내기 묶음(md-zip)은 stage에 복사된 이 본문을 해시·길이로 확인하고 그대로 싣는다.
var (
	reportExportRequestBody  = []byte("request-body-" + reportExportCanary + "\x00")
	reportExportResponseBody = []byte("response-body-" + reportExportCanary + "\xff")
)

func reportExportHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// stageReportExportBodies는 StageFindingsExport가 본문을 복사해 두는 모양(blobs/<앞 2자>/<해시>.bin)으로 stage를 채운다.
func stageReportExportBodies(t *testing.T) string {
	t.Helper()
	stage := t.TempDir()
	for _, body := range [][]byte{reportExportRequestBody, reportExportResponseBody} {
		hash := reportExportHash(body)
		dir := filepath.Join(stage, "blobs", hash[:2])
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, hash+".bin"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return stage
}

func reportExportFixture() *db.DBFinding {
	return &db.DBFinding{
		ID: 41, VulnClass: reportExportCanary, Name: reportExportCanary,
		Severity: "high", Status: "confirmed", Summary: reportExportCanary,
		Evidence: reportExportCanary, Report: reportExportCanary,
		TaskDescription: reportExportCanary,
		AssetIDs:        []int64{77},
		CreatedAt:       time.Date(2026, 11, 2, 1, 2, 3, 0, time.UTC),
		EvidenceVersion: 7, ReportEvidenceVersion: 6, TrafficCount: 1,
		TrafficBindings: []db.FindingTrafficBinding{{
			ID: 9, FindingID: 41, SnapshotID: reportExportCanary,
			Role: "proof", Note: reportExportCanary,
			Snapshot: db.TrafficEvidenceSnapshot{
				ID: reportExportCanary, SourceTrafficID: reportExportCanary,
				CapturedAt: 123, URL: "https://" + reportExportCanary + "/?token=" + reportExportCanary,
				Method: "POST", Status: 200, ContentType: "application/" + reportExportCanary,
				ReqHead: "POST /?token=" + reportExportCanary + " HTTP/1.1", RespHead: "HTTP/1.1 200 OK\r\nSet-Cookie: session=" + reportExportCanary,
				ReqHash: reportExportHash(reportExportRequestBody), RespHash: reportExportHash(reportExportResponseBody),
				ReqLen: int64(len(reportExportRequestBody)), RespLen: int64(len(reportExportResponseBody)),
			},
		}},
	}
}

func invokeReportExport(t *testing.T, format string, f *db.DBFinding) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/exploration/findings/export", nil)
	w := httptest.NewRecorder()
	assets := map[int64]*db.Asset{77: {ID: 77, Type: "subdomain", Domain: reportExportCanary + ".owned.test"}}
	writeFindingsExport(w, req, []*db.DBFinding{f}, format, stageReportExportBodies(t), assets, time.Date(2026, 11, 2, 2, 3, 4, 0, time.UTC))
	return w
}

// 내보내기는 글·URL·헤더·자산 이름·요청/응답 원문을 가리지 않는다(제품 기록은 내부 담당자만 봄, DLP 폐기 ⑥-2a).
func TestReportExportKeepsTextInAllFormats(t *testing.T) {
	for _, format := range []string{"md-single", "csv", "json", "md-zip"} {
		t.Run(format, func(t *testing.T) {
			f := reportExportFixture()
			before, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			w := invokeReportExport(t, format, f)
			if w.Code != http.StatusOK {
				t.Fatalf("export status=%d", w.Code)
			}
			disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
			ext := map[string]string{"md-single": "md", "csv": "csv", "json": "json", "md-zip": "zip"}[format]
			if err != nil || disposition != "attachment" || params["filename"] != "findings-20261102-020304."+ext {
				t.Fatal("export has an invalid download filename header")
			}
			if !bytes.Contains(w.Body.Bytes(), []byte(reportExportCanary)) && format != "md-zip" {
				t.Fatal("export masked free text")
			}
			if bytes.Contains(w.Body.Bytes(), []byte("[REDACTED]")) {
				t.Fatal("export still masks")
			}
			after, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("export mutated the source finding")
			}
			switch format {
			case "md-single":
				assertSafeMetadata(t, w.Body.String())
			case "csv":
				assertSafeCSV(t, w.Body.Bytes())
			case "json":
				var docs []map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &docs); err != nil {
					t.Fatal(err)
				}
				if len(docs) != 1 {
					t.Fatalf("unexpected JSON finding count: %d", len(docs))
				}
				doc := docs[0]
				if got, ok := doc["severity"].(string); !ok || got != "high" {
					t.Fatalf("safe severity missing: %#v", doc["severity"])
				}
				if got, ok := doc["report_stale"].(bool); !ok || !got {
					t.Fatalf("stale report marker missing: %#v", doc["report_stale"])
				}
				assets, ok := doc["assets"].([]any)
				if !ok || len(assets) != 1 {
					t.Fatalf("unexpected assets: %#v", doc["assets"])
				}
				asset, ok := assets[0].(map[string]any)
				if !ok || asset["id"] != "77" || asset["type"] != "subdomain" || asset["label"] != reportExportCanary+".owned.test" {
					t.Fatalf("asset name not exported: %#v", assets[0])
				}
				if doc["name"] != reportExportCanary || doc["summary"] != reportExportCanary {
					t.Fatalf("finding text not exported: %#v", doc)
				}
			case "md-zip":
				archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
				if err != nil {
					t.Fatal(err)
				}
				files := map[string][]byte{}
				for _, entry := range archive.File {
					r, err := entry.Open()
					if err != nil {
						t.Fatal(err)
					}
					data, err := io.ReadAll(r)
					r.Close()
					if err != nil {
						t.Fatal(err)
					}
					files[entry.Name] = data
					if strings.HasSuffix(entry.Name, "manifest.json") {
						var manifest db.FindingTrafficBinding
						if err := json.Unmarshal(data, &manifest); err != nil {
							t.Fatal(err)
						}
						if manifest.ID != 9 || manifest.Role != "proof" || manifest.Snapshot.Status != 200 || manifest.Note != reportExportCanary {
							t.Fatalf("missing manifest metadata: %#v", manifest)
						}
					}
				}
				prefix := "evidence/41/9/"
				for side, body := range map[string][]byte{"request": reportExportRequestBody, "response": reportExportResponseBody} {
					if !bytes.Equal(files[prefix+side+".bin"], body) {
						t.Fatalf("%s body not exported verbatim", side)
					}
					head := f.TrafficBindings[0].Snapshot.ReqHead
					if side == "response" {
						head = f.TrafficBindings[0].Snapshot.RespHead
					}
					if want := append([]byte(head+"\n\n"), body...); !bytes.Equal(files[prefix+side+".http"], want) {
						t.Fatalf("%s message not exported verbatim: %q", side, files[prefix+side+".http"])
					}
				}
				if md := files["high_finding_41.md"]; !bytes.Contains(md, []byte(reportExportCanary)) {
					t.Fatal("ZIP markdown masked free text")
				}
			}
		})
	}
}

func assertSafeMetadata(t *testing.T, output string) {
	t.Helper()
	for _, want := range []string{"HIGH", "confirmed", "POST", "200"} {
		if !strings.Contains(output, want) {
			t.Errorf("safe metadata %q missing", want)
		}
	}
}

func assertSafeCSV(t *testing.T, raw []byte) {
	t.Helper()
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))))
	records, err := r.ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("unexpected CSV: err=%v records=%d", err, len(records))
	}
	if records[1][0] != "41" || records[1][3] != "high" || records[1][4] != "confirmed" || records[1][8] != "1" {
		t.Fatalf("safe CSV metadata missing: %#v", records[1])
	}
}

func TestReportExportRejectsUnknownFormatBeforeDownload(t *testing.T) {
	f := reportExportFixture()
	w := invokeReportExport(t, "unknown", f)
	if w.Code < 400 || strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("unknown format was not rejected before download: status=%d", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(reportExportCanary)) {
		t.Fatal("error response echoed finding text")
	}
}

func TestReportExportRejectsInvalidMetadataAndCancellation(t *testing.T) {
	for name, mutate := range map[string]func(*db.DBFinding){
		"negative-status": func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.Status = -1 },
		"invalid-time":    func(f *db.DBFinding) { f.CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
		"negative-length": func(f *db.DBFinding) { f.TrafficBindings[0].Snapshot.RespLen = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			f := reportExportFixture()
			mutate(f)
			w := invokeReportExport(t, "json", f)
			if w.Code < 400 || bytes.Contains(w.Body.Bytes(), []byte(reportExportCanary)) {
				t.Fatalf("invalid metadata was not blocked: status=%d", w.Code)
			}
		})
	}
	f := reportExportFixture()
	req := httptest.NewRequest(http.MethodGet, "/api/exploration/findings/export", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()
	writeFindingsExport(w, req, []*db.DBFinding{f}, "json", t.TempDir(), nil, time.Now())
	if w.Code < 400 || strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("cancelled export was not blocked: status=%d", w.Code)
	}
}

func TestReportExportRejectsInvalidRouteInputs(t *testing.T) {
	for name, target := range map[string]string{
		"format": "/api/exploration/findings/export?format=unknown",
		"scope":  "/api/exploration/findings/export?format=json&scope=invalid",
		"id":     "/api/exploration/findings/export?format=json&scope=selected&ids=bad",
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			var s *Server
			s.findingsExport(w, req)
			if w.Code != http.StatusBadRequest || bytes.Contains(w.Body.Bytes(), []byte("unknown")) || bytes.Contains(w.Body.Bytes(), []byte("invalid")) {
				t.Fatalf("invalid route input not fixed 400: status=%d", w.Code)
			}
		})
	}
}

func TestReportExportRejectsExcessSelectedBeforeDB(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/exploration/findings/export?format=json&scope=selected&ids="+strings.Repeat("1,", report.MaxFindings)+"1", nil)
	w := httptest.NewRecorder()
	var s *Server
	s.findingsExport(w, req)
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Content-Disposition") != "" || !strings.Contains(w.Body.String(), "report export limit exceeded") {
		t.Fatal("excess selected IDs were not blocked before DB access")
	}
}

func TestReportExportBoundedReaderRejectsInvalidLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		var pg *db.DB
		rows, err := pg.ListFindingsForExportBounded(db.FindingFilter{}, nil, limit)
		if err == nil || rows != nil {
			t.Fatal("invalid limit reached the database")
		}
	}
}

func TestReportExportEvidenceErrorClassifiesWithoutEcho(t *testing.T) {
	const secret = "evidence-internal-secret-4c9a"
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "unknown", err: errors.New(secret), want: http.StatusUnprocessableEntity},
		{name: "conflict-joined", err: errors.Join(db.ErrEvidenceConflict, errors.New(secret)), want: http.StatusConflict},
		{name: "archive-state", err: db.ErrTaskArchiveState, want: http.StatusConflict},
		{name: "finding-missing", err: db.ErrFindingNotFound, want: http.StatusNotFound},
		{name: "evidence-missing", err: db.ErrEvidenceNotFound, want: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			reportExportEvidenceError(w, tc.err)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d", w.Code, tc.want)
			}
			if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
				t.Fatal("error response exposed internal data or download headers")
			}
			if got := strings.TrimSpace(w.Body.String()); got != `{"error":"report export unavailable"}` {
				t.Fatalf("unexpected fixed error body: %q", got)
			}
		})
	}
}

// 묶음은 stage의 본문을 해시·길이로 확인한다. 본문이 없으면 묶지 않는다(원문 대신 빈 안내로 바꾸지 않음).
func TestReportExportZipNeedsStagedBodiesAndDisambiguatesNames(t *testing.T) {
	first, second := reportExportFixture(), reportExportFixture()
	second.ID = 42
	second.TrafficBindings[0].FindingID = 42
	if err := buildFindingsEvidenceZip(t.TempDir()+"/missing.zip", []*db.DBFinding{first, second}, "/path/that/does/not/exist", time.Now()); err == nil {
		t.Fatal("ZIP built without staged bodies")
	}
	path := t.TempDir() + "/findings.zip"
	if err := buildFindingsEvidenceZip(path, []*db.DBFinding{first, second}, stageReportExportBodies(t), time.Now()); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	seen := map[string]bool{}
	for _, entry := range archive.File {
		if !strings.HasSuffix(entry.Name, ".md") {
			continue
		}
		if seen[entry.Name] {
			t.Fatalf("duplicate ZIP filename: %s", entry.Name)
		}
		seen[entry.Name] = true
	}
	if len(seen) != 2 {
		t.Fatalf("expected two finding markdown files, got %d", len(seen))
	}
}

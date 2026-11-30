package report

import (
	"errors"
	"time"

	"github.com/Autumn-27/artex/db"
)

var ErrExportBlocked = errors.New("report: export blocked")

const (
	// MaxFindings is shared with the reader so excess rows are rejected before
	// evidence staging, rather than only after projection has received them.
	MaxFindings       = 10000
	maxExportBindings = 10000
	maxExportAssets   = 10000
	maxExportCount    = 1<<31 - 1
	maxGraphBytes     = 8 << 20
	blockedReport     = "보고서 형식 검사에 실패해 내보낼 수 없습니다.\n"
)

// ProjectFindings는 내보내기 사본을 닫힌 필드 목록으로 만든다(얕은 복사는 앞으로 DB 타입에 생길 칸까지 따라 나간다).
// 글(이름·요약·증거·보고서·URL·헤더·note)은 가리지 않는다: 제품 기록은 내부 담당자만 보므로 대상 응답과 시험 계정
// 자격·세션 값을 가리지 않는다(CLAUDE.md 절대규칙 2, 2026-11-26 DLP 폐기 ⑥-2a — 공유용 사본 없음). 참조·버전·길이·
// HTTP 상태·시각은 검사해 어긋나면 막는다. 판정이 쓰는 원본 증거와 화면은 바꾸지 않는다.
func ProjectFindings(in []*db.DBFinding) ([]*db.DBFinding, error) {
	if len(in) > MaxFindings {
		return nil, ErrExportBlocked
	}
	out := make([]*db.DBFinding, 0, len(in))
	bindings, assets := 0, 0
	for _, f := range in {
		if f == nil || f.ID < 0 || f.EvidenceVersion < 0 || f.ReportEvidenceVersion < 0 || !validExportTime(f.CreatedAt) {
			return nil, ErrExportBlocked
		}
		bindings += len(f.TrafficBindings)
		assets += len(f.AssetIDs)
		if bindings > maxExportBindings || assets > maxExportAssets {
			return nil, ErrExportBlocked
		}
		v := &db.DBFinding{
			ID: f.ID, EvidenceVersion: f.EvidenceVersion, ReportEvidenceVersion: f.ReportEvidenceVersion,
			VulnClass: f.VulnClass, Name: f.Name, Severity: f.Severity,
			Summary: f.Summary, Evidence: f.Evidence, Report: f.Report,
			Status: f.Status, TaskDescription: f.TaskDescription, CreatedAt: f.CreatedAt.UTC(),
		}
		if f.TaskID != nil {
			id := *f.TaskID
			if id < 0 {
				return nil, ErrExportBlocked
			}
			v.TaskID = &id
		}
		if f.NodeID != nil {
			id := *f.NodeID
			if id < 0 {
				return nil, ErrExportBlocked
			}
			v.NodeID = &id
		}
		for _, id := range f.AssetIDs {
			if id < 0 {
				return nil, ErrExportBlocked
			}
			v.AssetIDs = append(v.AssetIDs, id)
		}
		for _, b := range f.TrafficBindings {
			s := b.Snapshot
			if b.ID < 0 || b.FindingID < 0 || (b.FindingID != 0 && b.FindingID != f.ID) || b.Position < 0 ||
				s.CapturedAt < 0 || s.ReqLen < 0 || s.RespLen < 0 || (s.Status != 0 && (s.Status < 100 || s.Status > 599)) ||
				!validExportTime(b.CreatedAt) || !validExportTime(s.CreatedAt) {
				return nil, ErrExportBlocked
			}
			v.TrafficBindings = append(v.TrafficBindings, db.FindingTrafficBinding{
				ID: b.ID, FindingID: b.FindingID, SnapshotID: b.SnapshotID,
				Role: b.Role, Note: b.Note, Position: b.Position, CreatedAt: b.CreatedAt.UTC(),
				Snapshot: db.TrafficEvidenceSnapshot{
					ID: s.ID, SourceTrafficID: s.SourceTrafficID, CapturedAt: s.CapturedAt,
					URL: s.URL, Method: s.Method, Status: s.Status,
					ContentType: s.ContentType, ReqHead: s.ReqHead, RespHead: s.RespHead,
					ReqHash: s.ReqHash, RespHash: s.RespHash, ReqLen: s.ReqLen, RespLen: s.RespLen,
					CreatedAt: s.CreatedAt.UTC(),
				},
			})
		}
		v.TrafficCount = len(v.TrafficBindings)
		out = append(out, v)
	}
	return out, nil
}

// severityKey는 정렬·집계·파일 이름에 쓰는 심각도다. 정해진 값이 아니면 미분류("")로 센다(글은 그대로 싣는다).
func severityKey(s string) string {
	if db.ValidSeverity(s) || s == "info" {
		return s
	}
	return ""
}

// severityRank는 심각한 것부터 작은 값이다. 미분류는 맨 뒤다.
func severityRank(s string) int {
	if rank, ok := sevRank[severityKey(s)]; ok {
		return rank
	}
	return sevRank[""]
}

func validExportTime(t time.Time) bool {
	return t.UTC().Year() >= 0 && t.UTC().Year() <= 9999
}

func exportAssetCounts(in map[string]int) (map[string]int, error) {
	if len(in) > maxExportAssets {
		return nil, ErrExportBlocked
	}
	out := make(map[string]int)
	for name, count := range in {
		if count < 0 || count > maxExportCount {
			return nil, ErrExportBlocked
		}
		switch name {
		case "root_domain", "ip", "subdomain", "app", "service", "endpoint", "host", "url":
		default:
			name = "other"
		}
		if out[name] > maxExportCount-count {
			return nil, ErrExportBlocked
		}
		out[name] += count
	}
	return out, nil
}

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/remediation"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/reproduction"
)

type diagnosticRemediationDTO struct {
	ID        int64               `json:"id"`
	EntryID   string              `json:"entry_id"`
	CreatedAt time.Time           `json:"created_at"`
	Stale     bool                `json:"stale"`
	Bundle    *remediation.Bundle `json:"bundle,omitempty"`
}
type diagnosticRemediationEntryDTO struct {
	VulnClass         string                    `json:"vuln_class"`
	SeveritySource    string                    `json:"severity_source,omitempty"`
	SeverityRationale string                    `json:"severity_rationale,omitempty"`
	Severity          string                    `json:"severity"`
	Steps             []reproduction.Step       `json:"steps,omitempty"`
	SourceLoadFailed  bool                      `json:"source_load_failed,omitempty"`
	Truncated         bool                      `json:"truncated,omitempty"`
	StepsTruncated    bool                      `json:"steps_truncated,omitempty"`
	Context           *remediation.Context      `json:"context,omitempty"`
	Technologies      []remediation.Technology  `json:"technologies,omitempty"`
	EntryID           string                    `json:"entry_id"`
	Title             string                    `json:"title"`
	Outcome           string                    `json:"outcome"`
	Status            string                    `json:"status"`
	Verification      string                    `json:"verification"`
	EvidenceVersion   int64                     `json:"evidence_version"`
	SourceDigest      string                    `json:"source_digest"`
	EvidenceDigest    string                    `json:"evidence_digest"`
	ReportVersion     string                    `json:"report_version"`
	Available         bool                      `json:"available"`
	UnavailableReason string                    `json:"unavailable_reason"`
	Summary           string                    `json:"summary"`
	Evidence          string                    `json:"evidence"`
	Report            string                    `json:"report"`
	Remediation       string                    `json:"remediation"`
	Run               string                    `json:"run"`
	IntentID          int64                     `json:"intent_id"`
	ObservedAt        time.Time                 `json:"observed_at"`
	Record            *diagnosticRemediationDTO `json:"record,omitempty"`
}

func attachDiagnosticRemediations(ctx context.Context, tx *sql.Tx, taskID int64, out *report.DiagnosticReport, includeMissing bool) error {
	records, err := db.ListDiagnosticRemediationRecords(ctx, tx, taskID, report.MaxFindings+1)
	if err != nil {
		return err
	}
	if len(records) > report.MaxFindings {
		return report.ErrExportBlocked
	}
	entries := map[string]int{}
	for i := range out.Entries {
		entries[out.Entries[i].ID] = i
	}
	for _, record := range records {
		index, exists := entries[record.EntryID]
		if !exists {
			// 제품 E③ 판정은 별도 ProductConfirmed 영역이다. 일반 발견 항목으로 복제하지 않는다.
			if strings.HasPrefix(record.EntryID, "product-verdict-") {
				continue
			}
			if includeMissing {
				if len(out.Entries) >= report.MaxFindings {
					return report.ErrExportBlocked
				}
				out.Entries = append(out.Entries, report.DiagnosticEntry{ID: record.EntryID, Title: "원래 조치 근거 확인 불가", RemediationArtifactID: record.ID, SourceLoadFailed: true})
			}
			continue
		}
		entry := &out.Entries[index]
		entry.RemediationArtifactID = record.ID
		entry.RemediationCreatedAt = record.CreatedAt
		entry.RemediationStale = record.Stale
		if record.Stale {
			continue
		}
		bundle, source := record.Bundle, record.Source
		entry.RemediationBundle = &bundle
		entry.RemediationSource = &source
	}
	return nil
}

// remediationScope는 조치 자료의 작업 ID다. 공개 범위는 내부 상세 하나다(shared는 errDiagnosticAudienceShared).
func remediationScope(r *http.Request) (int64, error) {
	if err := diagnosticAudience(r.URL.Query().Get("audience")); err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("task"), 10, 64)
	if err != nil || id <= 0 || r.URL.Query().Get("run") != "" {
		return 0, errDiagnosticReportScope
	}
	return id, nil
}

// remediationScopeError는 범위 오류를 고정 400으로 쓴다. 공유용 사본 요청은 따로 안내한다.
func remediationScopeError(w http.ResponseWriter, err error) {
	if errors.Is(err, errDiagnosticAudienceShared) {
		writeErr(w, 400, diagnosticAudienceSharedText)
		return
	}
	writeErr(w, 400, "명시적인 작업과 공개 범위를 선택하세요.")
}
func remediationError(w http.ResponseWriter, err error) {
	code := diagnosticReadFailureCode(err)
	if errors.Is(err, db.ErrDiagnosticRemediationStale) {
		code = 409
	}
	writeErr(w, code, "조치 자료의 범위·버전·입력을 확인할 수 없습니다. 새로고침 후 확인하세요.")
}
func writeRemediationJSON(w http.ResponseWriter, value any) {
	payload, err := json.Marshal(value)
	if err != nil || len(payload) > report.MaxDiagnosticReportBytes {
		writeErr(w, 422, "조치 자료가 출력 한도를 넘었습니다.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(payload)
}

// 조치 자료는 내부 상세 하나다. 글은 가리지 않는다(제품 기록은 내부 담당자만 봄, DLP 폐기 ⑥-2a).
func (s *Server) listDiagnosticRemediation(w http.ResponseWriter, r *http.Request) {
	taskID, err := remediationScope(r)
	if err != nil {
		remediationScopeError(w, err)
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "보고서 저장소를 사용할 수 없습니다.")
		return
	}
	tx, err := s.m.pg.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		remediationError(w, err)
		return
	}
	defer tx.Rollback()
	data, err := readDiagnosticReportWithCaptures(r.Context(), tx, taskID, time.Now(), false)
	if err != nil {
		remediationError(w, err)
		return
	}
	product, err := loadDiagnosticProductSnapshot(r.Context(), tx, taskID, len(data.Entries))
	if err != nil {
		remediationError(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		remediationError(w, err)
		return
	}
	if err = product.addToReport(r.Context(), &data); err != nil {
		remediationError(w, err)
		return
	}

	entries := make([]diagnosticRemediationEntryDTO, 0, len(data.Entries))
	for _, e := range data.Entries {
		dto := diagnosticRemediationEntryDTO{EntryID: e.ID, VulnClass: e.VulnClass, Severity: e.Severity, Title: e.Title, Outcome: e.Outcome, Status: e.Status,
			Verification: e.Verification, EvidenceVersion: e.EvidenceVersion, Summary: e.Summary, Evidence: e.Evidence, Report: e.Report,
			Remediation: e.Remediation, Run: e.Run, IntentID: e.IntentID, ObservedAt: e.ObservedAt,
			SourceLoadFailed: e.SourceLoadFailed, Truncated: e.Truncated, Steps: e.Steps, StepsTruncated: e.StepsTruncated,
			SeveritySource: e.SeveritySource, SeverityRationale: e.SeverityRationale}
		if e.RemediationArtifactID > 0 {
			dto.Record = &diagnosticRemediationDTO{ID: e.RemediationArtifactID, EntryID: e.ID, CreatedAt: e.RemediationCreatedAt, Stale: e.RemediationStale}
			if !e.RemediationStale && e.RemediationBundle != nil {
				// 화면용 사본의 관측 행에만 실제 요청 경로 원문을 넣는다(저장본·입력 해시는 그대로).
				bundle := *e.RemediationBundle
				if e.CurrentSource != nil {
					bundle.Context = bundle.Context.WithObservedPaths(e.CurrentSource.ObservedPaths)
				}
				dto.Record.Bundle = &bundle
			}
		}
		if e.CurrentSource == nil {
			dto.UnavailableReason = "근거 불러오기 실패. 현재 증거 결속을 확인하세요."
			entries = append(entries, dto)
			continue
		}
		source := *e.CurrentSource
		context := source.Context
		dto.Context = &context
		dto.SourceDigest = source.SourceDigest
		dto.ReportVersion = source.ReportVersion
		dto.EvidenceDigest = source.EvidenceDigest
		preview, buildErr := remediation.Build(source)
		if buildErr == nil {
			dto.Technologies = preview.Technologies
			dto.Context = &preview.Context
		}
		// 표시용 맥락에만 실제 요청 경로 원문을 넣는다. 조치 생성은 source_digest로 서버가 다시 읽어 쓰므로 영향이 없다.
		shown := dto.Context.WithObservedPaths(source.ObservedPaths)
		dto.Context = &shown
		dto.Available = buildErr == nil
		if !dto.Available {
			dto.UnavailableReason = "현재 근거로 조치를 생성할 수 없습니다. 검증된 증거 스냅샷을 확인하세요."
		}
		entries = append(entries, dto)
	}
	for _, product := range data.ProductConfirmed {
		entryID := "product-verdict-" + product.VerdictID
		source, sourceErr := db.LoadDiagnosticRemediationSource(r.Context(), s.m.pg.DB, taskID, entryID)
		if sourceErr != nil {
			remediationError(w, sourceErr)
			return
		}
		preview, buildErr := remediation.Build(source)
		dto := diagnosticRemediationEntryDTO{EntryID: entryID, Title: product.ResourceType, VulnClass: source.VulnClass,
			Outcome: source.Status, Status: source.Status, SourceDigest: source.SourceDigest, ReportVersion: source.ReportVersion,
			EvidenceDigest: source.EvidenceDigest, Context: &source.Context, Available: buildErr == nil}
		if buildErr == nil {
			dto.Technologies = preview.Technologies
		} else {
			dto.UnavailableReason = "현재 근거로 조치를 생성할 수 없습니다. 검증된 증거 스냅샷을 확인하세요."
		}
		record, readErr := db.GetDiagnosticRemediationRecord(r.Context(), s.m.pg.DB, taskID, entryID)
		if readErr != nil {
			remediationError(w, readErr)
			return
		}
		if record != nil {
			dto.Record = &diagnosticRemediationDTO{ID: record.ID, EntryID: entryID, CreatedAt: record.CreatedAt, Stale: record.Stale}
			if !record.Stale {
				bundle := record.Bundle
				dto.Record.Bundle = &bundle
			}
		}
		entries = append(entries, dto)
	}
	writeRemediationJSON(w, struct {
		SourceFailures int                             `json:"source_failures"`
		TaskID         int64                           `json:"task_id"`
		Entries        []diagnosticRemediationEntryDTO `json:"entries"`
	}{data.SourceFailures, taskID, entries})
}
func (s *Server) createDiagnosticRemediation(w http.ResponseWriter, r *http.Request) {
	taskID, err := remediationScope(r)
	if err != nil {
		remediationScopeError(w, err)
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "보고서 저장소를 사용할 수 없습니다.")
		return
	}
	var input struct {
		EntryID              string                   `json:"entry_id"`
		ExpectedSourceDigest string                   `json:"expected_source_digest"`
		Technologies         []remediation.Technology `json:"technologies"`
		Context              *remediation.Context     `json:"context"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&input); err != nil {
		writeErr(w, 400, "조치 입력 형식이 올바르지 않습니다.")
		return
	}
	var extra any
	if err = dec.Decode(&extra); err != io.EOF || len(input.Technologies) > 32 {
		writeErr(w, 400, "조치 입력 형식이 올바르지 않습니다.")
		return
	}
	for i := range input.Technologies {
		input.Technologies[i].Source = "user_provided"
		input.Technologies[i].EvidenceRef = ""
		input.Technologies[i].ObservedAt = ""
	}
	var contexts []remediation.Context
	if input.Context != nil {
		// 관측 출처와 단계 귀속은 저장 원본만 발급한다. 사용자 보완은 상단 문자열만 받는다.
		input.Context.Source = "user_provided"
		input.Context.Observations = nil
		input.Context.ObservationsTruncated = false
		contexts = append(contexts, *input.Context)
	}
	if strings.HasPrefix(input.EntryID, "product-verdict-") {
		// 제품 E③ 원본은 정본 DB 행만으로 확정하지 않는다. 보고서와 같은 동결 정책·봉인
		// 검증을 통과한 판정만 조치 입력으로 허용한다.
		data, readErr := loadDiagnosticReportWithCaptures(r.Context(), s.m.pg, taskID, time.Now(), false)
		if readErr != nil {
			remediationError(w, readErr)
			return
		}
		verified := false
		for _, row := range data.ProductConfirmed {
			if input.EntryID == "product-verdict-"+row.VerdictID {
				verified = true
				break
			}
		}
		if !verified {
			remediationError(w, db.ErrDiagnosticRemediation)
			return
		}
	}
	record, err := s.m.pg.SaveDiagnosticRemediation(r.Context(), taskID, input.EntryID, input.ExpectedSourceDigest, input.Technologies, contexts...)
	if err != nil {
		remediationError(w, err)
		return
	}
	writeRemediationJSON(w, diagnosticRemediationDTO{ID: record.ID, EntryID: record.EntryID, CreatedAt: record.CreatedAt, Bundle: &record.Bundle})
}
func (s *Server) copyDiagnosticRemediation(w http.ResponseWriter, r *http.Request) {
	taskID, err := remediationScope(r)
	if err != nil {
		remediationScopeError(w, err)
		return
	}
	recordID, err := strconv.ParseInt(r.URL.Query().Get("record"), 10, 64)
	if err != nil || recordID <= 0 || r.URL.Query().Get("entry") == "" || r.URL.Query().Get("digest") == "" {
		writeErr(w, 400, "복사할 조치의 버전을 지정하세요.")
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "보고서 저장소를 사용할 수 없습니다.")
		return
	}
	tx, err := s.m.pg.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		remediationError(w, err)
		return
	}
	defer tx.Rollback()
	record, err := db.GetDiagnosticRemediationRecord(r.Context(), tx, taskID, r.URL.Query().Get("entry"))
	if err != nil {
		remediationError(w, err)
		return
	}
	if record == nil {
		remediationError(w, sql.ErrNoRows)
		return
	}
	if record.Stale || record.ID != recordID || record.Bundle.InputDigest != r.URL.Query().Get("digest") {
		remediationError(w, db.ErrDiagnosticRemediationStale)
		return
	}
	if err = tx.Commit(); err != nil {
		remediationError(w, err)
		return
	}
	writeRemediationJSON(w, struct {
		EntryID     string `json:"entry_id"`
		RecordID    int64  `json:"record_id"`
		InputDigest string `json:"input_digest"`
		AIPrompt    string `json:"ai_prompt"`
	}{record.EntryID, record.ID, record.Bundle.InputDigest, record.Bundle.AIPrompt})
}

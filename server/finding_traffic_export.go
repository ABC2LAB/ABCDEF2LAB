package server

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/evidence"
	"github.com/Autumn-27/artex/report"
)

// writeFindingsEvidenceZip은 취약점마다 Markdown과 증거별 요청·응답 원문(.http 머리+본문, .bin 본문)을 묶는다. stage는
// 내보내기 시작 때 증거 결속을 굳히며 본문을 복사해 둔 개인 디렉터리다. 원문은 가리지 않는다(제품 기록은 내부 담당자만
// 봄, DLP 폐기 ⑥-2a). 본문 해시·길이가 맞지 않으면 실패한다(evidence.Store.OpenBody).
func writeFindingsEvidenceZip(out io.Writer, findings []*db.DBFinding, stage string, now time.Time) error {
	findings, err := report.ProjectFindings(findings)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	if err := writeFindingsZipEntries(zw, findings, stage, now); err != nil {
		return errors.Join(err, zw.Close())
	}
	return zw.Close()
}

func writeFindingsZipEntries(zw *zip.Writer, findings []*db.DBFinding, stage string, now time.Time) error {
	store := evidence.New(nil, nil, stage) // 내보내기용 개인 사본(GC 대상 아님)
	used := map[string]int{}
	for _, f := range findings {
		base := report.FindingFilename(f)
		name := base
		if n := used[base]; n > 0 {
			name = fmt.Sprintf("%s-%d.md", strings.TrimSuffix(base, ".md"), n+1)
		}
		used[base]++
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err = io.WriteString(w, report.SingleFindingMarkdown(f, now)); err != nil {
			return err
		}
		for _, b := range f.TrafficBindings {
			prefix := fmt.Sprintf("evidence/%d/%d/", f.ID, b.ID)
			w, err := zw.Create(prefix + "manifest.json")
			if err != nil {
				return err
			}
			if err = json.NewEncoder(w).Encode(b); err != nil {
				return err
			}
			for _, side := range []string{"request", "response"} {
				if err := writeEvidenceSide(zw, store, prefix, b.Snapshot, side); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func writeEvidenceSide(zw *zip.Writer, store *evidence.Store, prefix string, snapshot db.TrafficEvidenceSnapshot, side string) error {
	body, _, err := store.OpenBody(snapshot, side)
	if err != nil {
		return err
	}
	defer body.Close()
	w, err := zw.Create(prefix + side + ".http")
	if err != nil {
		return err
	}
	head := snapshot.ReqHead
	if side == "response" {
		head = snapshot.RespHead
	}
	if _, err = io.WriteString(w, strings.TrimRight(head, "\r\n")+"\n\n"); err != nil {
		return err
	}
	if _, err = io.Copy(w, body); err != nil {
		return err
	}
	if _, err = body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w, err = zw.Create(prefix + side + ".bin")
	if err != nil {
		return err
	}
	_, err = io.Copy(w, body)
	return err
}

func buildFindingsEvidenceZip(path string, findings []*db.DBFinding, stage string, now time.Time) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	writeErr := writeFindingsEvidenceZip(f, findings, stage, now)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	// Re-read every compressed entry to validate the finished ZIP, including CRCs,
	// before the caller starts an HTTP download response.
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		r, err := entry.Open()
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, r)
		if err := errors.Join(readErr, r.Close()); err != nil {
			return err
		}
	}
	return nil
}

package report

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
)

func TestWorkflowReportTaskBindingAndEscaping(t *testing.T) {
	in := diagnosticFixture()
	in.Workflow = &diagnosisflow.Snapshot{Format: diagnosisflow.Version, TaskID: "7", Mode: diagnosisflow.Manual, Stage: "completed", Endpoints: []diagnosisflow.Endpoint{{Path: "/owned/<script>alert(1)</script>", Method: "GET", Visited: true, Selected: true, Status: 200}}}
	in.WorkflowApprovals = []WorkflowApproval{{Method: "POST", Path: "/private-write", State: "denied", ExecutionState: "not_sent", Attempt: "owned-attempt"}}
	internal, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(internal), "denied") || strings.Contains(string(internal), "<script>alert") || !strings.Contains(string(internal), "&lt;script&gt;") ||
		!strings.Contains(string(internal), "/private-write") {
		t.Fatal("workflow evidence missing or unescaped", err)
	}
	if in.Workflow.Endpoints[0].Path != "/owned/<script>alert(1)</script>" {
		t.Fatal("report mutated stored source")
	}
	in.Workflow.TaskID = "8"
	if _, err = DiagnosticHTML(in); err == nil {
		t.Fatal("cross-task workflow attached")
	}
}

func TestWorkflowReportEndpointLimits(t *testing.T) {
	for _, count := range []int{58, diagnosisflow.MaxWorkflowEndpoints} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			in := diagnosticFixture()
			in.Workflow = &diagnosisflow.Snapshot{Format: diagnosisflow.Version, TaskID: "7", Mode: diagnosisflow.Manual, Stage: "completed"}
			for i := 1; i <= count; i++ {
				in.Workflow.Endpoints = append(in.Workflow.Endpoints, diagnosisflow.Endpoint{
					Method: "GET", Path: fmt.Sprintf("/stored-endpoint-%03d", i),
				})
			}

			html, err := DiagnosticHTML(in)
			if err != nil {
				t.Fatalf("HTML: %v", err)
			}
			docx, err := DiagnosticDOCX(in)
			if err != nil {
				t.Fatalf("DOCX: %v", err)
			}
			word := readWord(t, docx)["word/document.xml"]
			row := "/stored-endpoint-"
			if got := strings.Count(string(html), row); got != count {
				t.Errorf("HTML shows %d endpoint rows, want %d", got, count)
			}
			if got := strings.Count(string(word), row); got != count {
				t.Errorf("DOCX shows %d endpoint rows, want %d", got, count)
			}
		})
	}

	in := diagnosticFixture()
	in.Workflow = &diagnosisflow.Snapshot{
		Format: diagnosisflow.Version, TaskID: "7",
		Endpoints: make([]diagnosisflow.Endpoint, diagnosisflow.MaxWorkflowEndpoints+1),
	}
	if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
		t.Fatalf("above installation limit: %v", err)
	}
}

func TestWorkflowReportShowsTruncatedApprovalHistory(t *testing.T) {
	in := diagnosticFixture()
	for i := 1; i <= MaxWorkflowApprovals; i++ {
		in.WorkflowApprovals = append(in.WorkflowApprovals, WorkflowApproval{
			Method: "POST", Path: fmt.Sprintf("/historical-approval-%03d", i), State: "denied", ExecutionState: "not_sent",
		})
	}
	const summary = "승인 이력 101건 중 앞 100건을 표시합니다."
	for _, total := range []int64{MaxWorkflowApprovals, MaxWorkflowApprovals + 1} {
		in.WorkflowApprovalTotal = total
		html, err := DiagnosticHTML(in)
		if err != nil {
			t.Fatal(err)
		}
		docx, err := DiagnosticDOCX(in)
		if err != nil {
			t.Fatal(err)
		}
		for format, output := range map[string][]byte{"HTML": html, "DOCX": readWord(t, docx)["word/document.xml"]} {
			mark := "/historical-approval-"
			if strings.Count(string(output), mark) != MaxWorkflowApprovals || strings.Contains(string(output), summary) != (total > MaxWorkflowApprovals) {
				t.Fatalf("%s total=%d: wrong approval rows or truncation summary", format, total)
			}
		}
	}
}

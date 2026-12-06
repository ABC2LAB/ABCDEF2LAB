package db

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

func TestRemediationFollowupProductVerdictBinding(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	digest := strings.Repeat("d", 64)
	request := func(key string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
			VALUES($1,'ARTEX',$2) RETURNING id`, f.taskID, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	tryVerdict := func(kind string, verdict oracle.VerdictValue, key string) error {
		t.Helper()
		stored, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "followup-product-"+kind, kind, verdict))
		if err != nil {
			t.Fatal(err)
		}
		entry := "product-verdict-" + strconv.FormatInt(stored.VerdictID, 10)
		payload := `{"diagnostic_remediation_v1":{"task_id":` + strconv.FormatInt(f.taskID, 10) + `,"entry_id":"` + entry + `","bundle":{"input_digest":"` + digest + `"}}}`
		var record int64
		if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
			VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, f.explorationID, payload).Scan(&record); err != nil {
			t.Fatal(err)
		}
		_, err = d.Exec(`INSERT INTO remediation_followup_execution_items
			(request_id,position,record_id,entry_id,original_digest) VALUES($1,1,$2,$3,$4)`, request(key), record, entry, digest)
		return err
	}
	if err := tryVerdict("book", oracle.Confirmed, "product-confirmed"); err != nil {
		t.Fatal("confirmed product verdict rejected:", err)
	}
	if err := tryVerdict("note", oracle.Undecidable, "product-undecidable"); err == nil {
		t.Fatal("undecidable product verdict accepted for automatic followup")
	}
}

func TestRemediationFollowupExecutionHistoryBinding(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	original, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, "followup-history-run", "book", oracle.Confirmed))
	if err != nil {
		t.Fatal(err)
	}
	entry := "product-verdict-" + strconv.FormatInt(original.VerdictID, 10)
	b, err := d.CreateTask("synthetic other source", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	var record int64
	if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, f.explorationID,
		`{"diagnostic_remediation_v1":{"task_id":`+strconv.FormatInt(f.taskID, 10)+`,"entry_id":"`+entry+`","bundle":{"input_digest":"`+digest+`"}}}`).Scan(&record); err != nil {
		t.Fatal(err)
	}
	request := func(taskID int64, key string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
			VALUES($1,'ARTEX',$2) RETURNING id`, taskID, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	good := request(f.taskID, "followup-good")
	foreign := request(b.ID, "followup-foreign")
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
		VALUES($1,'ARTEX','followup-good')`, f.taskID); err == nil {
		t.Fatal("same request key created a second execution")
	}
	insertItem := func(id int64, position int, original string) error {
		_, err := d.Exec(`INSERT INTO remediation_followup_execution_items
			(request_id,position,record_id,entry_id,original_digest) VALUES($1,$2,$3,$4,$5)`, id, position, record, entry, original)
		return err
	}
	if err := insertItem(good, 1, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_items
		(request_id,position,record_id,entry_id,original_digest) VALUES($1,2,$2,'verdict-1',$3)`, good, record, digest); err == nil {
		t.Fatal("evaluation verdict accepted as product followup source")
	}
	if err := insertItem(foreign, 1, digest); err == nil {
		t.Fatal("other task reused original record")
	}
	var unissuedProductRecord int64
	if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, f.explorationID,
		`{"diagnostic_remediation_v1":{"task_id":`+strconv.FormatInt(f.taskID, 10)+`,"entry_id":"product-verdict-999","bundle":{"input_digest":"`+digest+`"}}}`).Scan(&unissuedProductRecord); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_items
		(request_id,position,record_id,entry_id,original_digest)
		VALUES($1,2,$2,'product-verdict-999',$3)`, good, unissuedProductRecord, digest); err == nil {
		t.Fatal("unissued product verdict accepted as confirmed source")
	}
	// 후보 항목은 그 후보를 고른 후속 검토의 제품 확정 판정으로 이을 수 있을 때만 원본이다(작업 16). 고르지 않은 후보는 거부한다.
	var unreviewedCandidateRecord int64
	if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, f.explorationID,
		`{"diagnostic_remediation_v1":{"task_id":`+strconv.FormatInt(f.taskID, 10)+`,"entry_id":"candidate-999","bundle":{"input_digest":"`+digest+`"}}}`).Scan(&unreviewedCandidateRecord); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_items
		(request_id,position,record_id,entry_id,original_digest)
		VALUES($1,2,$2,'candidate-999',$3)`, good, unreviewedCandidateRecord, digest); err == nil {
		t.Fatal("unreviewed candidate accepted as confirmed source")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_items
		(request_id,position,record_id,entry_id,original_digest)
		VALUES($1,2,$2,'finding-1',$3)`, good, unreviewedCandidateRecord, digest); err == nil {
		t.Fatal("finding entry accepted as product followup source")
	}
	if err := insertItem(good, 2, strings.Repeat("b", 64)); err == nil {
		t.Fatal("changed original digest accepted")
	}
	if err := insertItem(good, 9, digest); err == nil {
		t.Fatal("more than eight selections accepted")
	}
	if _, err := d.Exec(`UPDATE remediation_followup_execution_requests SET requester='other' WHERE id=$1`, good); err == nil {
		t.Fatal("original request modified")
	}
	if _, err := d.Exec(`UPDATE remediation_followup_execution_items SET original_digest=$2 WHERE request_id=$1`, good, strings.Repeat("c", 64)); err == nil {
		t.Fatal("original item modified")
	}
	event := func(step int, state, approval string, task *int64) error {
		_, err := d.Exec(`INSERT INTO remediation_followup_execution_events
			(request_id,step,state,reason,plan_digest,approval_ref,execution_task,run_ref)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, good, step, state, state,
			func() any {
				if step == 1 {
					return nil
				}
				return digest
			}(), approval, task,
			func() string {
				if task == nil {
					return ""
				}
				return "followup-" + strconv.FormatInt(good, 10)
			}())
		return err
	}
	if err := event(1, "requested", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := event(2, "running", "forged", &b.ID); err == nil {
		t.Fatal("execution started without plan and approval")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_results
		(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'inconclusive','object_missing','remediation-followup-program/v1',$2)`, good, digest); err == nil {
		t.Fatal("result stored without running execution")
	}
	if err := event(2, "planned", "", nil); err == nil {
		t.Fatal("plan event without stored immutable plan")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_plans
		(request_id,plan_digest,scope_digest,max_requests,request_timeout_ms,expires_at)
		VALUES($1,$2,$2,10,10000,clock_timestamp()+interval '1 hour')`, good, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE remediation_followup_execution_plans SET max_requests=80 WHERE request_id=$1`, good); err == nil {
		t.Fatal("approved plan mutated")
	}
	for _, state := range []string{"planned", "awaiting_approval", "approved"} {
		step := map[string]int{"planned": 2, "awaiting_approval": 3, "approved": 4}[state]
		approval := ""
		if state == "approved" {
			approval = "synthetic-approval"
		}
		if err := event(step, state, approval, nil); err != nil {
			t.Fatalf("%s: %v", state, err)
		}
	}
	var laterRecord int64
	if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','diagnostic_remediation_v1',$2::jsonb) RETURNING id`, f.explorationID,
		`{"diagnostic_remediation_v1":{"task_id":`+strconv.FormatInt(f.taskID, 10)+`,"entry_id":"`+entry+`","bundle":{"input_digest":"`+digest+`"}}}`).Scan(&laterRecord); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_items
		(request_id,position,record_id,entry_id,original_digest) VALUES($1,2,$2,$3,$4)`, good, laterRecord, entry, digest); err == nil {
		t.Fatal("selection enlarged after plan")
	}
	if err := event(5, "running", "synthetic-approval", &f.taskID); err == nil {
		t.Fatal("original task reused as followup execution")
	}
	if err := event(5, "running", "synthetic-approval", &b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_results
		(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'fixed','cross_read_exposed','remediation-followup-program/v1',$2)`, good, digest); err == nil {
		t.Fatal("wrong fixed reason accepted")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_results
		(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'fixed','cross_read_denied','remediation-followup-program/v1',$2)`, good, digest); err == nil {
		t.Fatal("fixed result accepted without audit references")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_results
		(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'inconclusive','invented_reason','remediation-followup-program/v1',$2)`, good, digest); err == nil {
		t.Fatal("uncontracted result reason accepted")
	}
	if _, err := d.Exec(`INSERT INTO remediation_followup_execution_results
		(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'inconclusive','object_missing','remediation-followup-program/v1',$2)`, good, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE remediation_followup_execution_results SET reason='target_error' WHERE request_id=$1`, good); err == nil {
		t.Fatal("program result modified")
	}
	if err := event(6, "completed", "synthetic-approval", &b.ID); err != nil {
		t.Fatal(err)
	}
	if err := event(7, "running", "synthetic-approval", &b.ID); err == nil {
		t.Fatal("terminal execution reopened")
	}
}

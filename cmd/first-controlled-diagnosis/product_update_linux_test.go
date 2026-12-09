//go:build linux

package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestProductUpdateDatabaseDoesNotExposeAdminPassword(t *testing.T) {
	const secret = "update-test-secret"
	err := productUpdateDatabase(context.Background(), "host=127.0.0.1 port=invalid password='"+secret+"' dbname=artex_product", "artex_product", false)
	if err == nil || err.Error() != "schema" || strings.Contains(err.Error(), secret) {
		t.Fatalf("스키마 실패 사유에 비밀번호 노출: %v", err)
	}
}

// 설치 서비스가 기존 제품을 만나도 DB 스키마 갱신 실패를 성공으로 보고하지 않는다.
func TestProductInstallExistingInstallationPropagatesUpdateFailure(t *testing.T) {
	f := newURLNegativeFixture(t)
	root := filepath.Dir(f.path)
	config := filepath.Join(root, "config")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	f.path = filepath.Join(config, "installation.json")
	f.config.APILaunch.File = filepath.Join(config, "api-launch.json")
	f.config.Profiles[0].Launch.File = filepath.Join(config, "local_only-launch.json")
	f.write()
	model := f.config.Profiles[0]
	f.config.Profiles = nil
	policyPath := filepath.Join(config, "targets-policy.json")
	policy := productTargetPolicy{Format: "abc2lab.product-target-policy/v1", AllowedPorts: []int{443},
		PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: 4, MaxTargets: 32}
	f.config.Product = &urlProductInstallation{Format: "abc2lab.product-runtime/v2",
		TargetPolicy: urlProtectedPin{File: policyPath, SHA256: urlNegativeWrite(t, policyPath, policy)},
		Models:       []urlPreparationProfile{model}}
	urlNegativeWrite(t, f.path, f.config)
	for _, name := range []string{"config/api.dsn", "config/model-writer.dsn", "keys/jwt.key"} {
		if err := productWrite(filepath.Join(root, name), []byte("owned-synthetic-"+name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := productPrepareAPIProjection(root); err != nil {
		t.Fatalf("API projection fixture: %v", err)
	}
	var stdout, stderr strings.Builder
	code := runProductInstall(t.Context(), []string{"-input", f.path, "-root", root}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "product_update_failed: runtime_dsn_unreadable") ||
		strings.Contains(stdout.String(), "product_already_installed") {
		t.Fatalf("update failure hidden: exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	f.assertNoConnections()
}

// 이미 설치된 제품의 갱신(#1237). 옛 이미지로 설치된 DB에 기존 행이 있는 상태를 만든다. 옛 DB는 12/02 전 이행점검 항목 검사를 쓰고,
// 나중에 생긴 칸·표가 없다. 갱신 경로가 지금 스키마를 적용하면 새 값 저장을 받아야 하고, 기존 행은 그대로 남아야 하며, 새 표에도
// 런타임 역할 권한이 다시 걸려야 한다. 신규 DB에서 도는 CI는 이 경로를 검증하지 않는다(#1232 리뷰).
//
// 기존 표의 검사를 바꾸는 다음 변경(예: #1232의 이행점검 결과 사유)은 updateChecks에 옛 정의와 새 값 한 줄을 더해 같은 경로로
// 확인한다.
func TestProductUpdateAppliesSchemaToInstalledDatabasePostgres(t *testing.T) {
	roles := newProductRoleDB(t, "product_update")
	ctx, installer := t.Context(), roles.installer
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := installer.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	// 기존 행: 이행점검 요청 하나, 옛 검사에 맞는 항목 하나와 그 결과 하나.
	task, err := installer.CreateTask("synthetic product update", "stored rows only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node := func() int64 {
		t.Helper()
		var id int64
		if err := installer.QueryRowContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
			VALUES($1,'fact','confirmed','product_update_test','{}'::jsonb) RETURNING id`, task.ExplorationID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	var request int64
	if err := installer.QueryRowContext(ctx, `INSERT INTO remediation_followup_execution_requests(source_task,requester,request_key)
		VALUES($1,'operator','update-regression-1') RETURNING id`, task.ID).Scan(&request); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	// 항목·결과의 결속 트리거(확정 판정·실행 중 사건 확인)는 이 시험의 몫이 아니라 복제 모드로 건너뛴다. 검사(CHECK)는 그대로 걸린다.
	replicaInsert := func(query string, args ...any) error {
		t.Helper()
		tx, err := installer.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
		return tx.Commit()
	}
	const itemInsert = `INSERT INTO remediation_followup_execution_items(request_id,position,record_id,entry_id,original_digest) VALUES($1,$2,$3,$4,$5)`
	if err := replicaInsert(itemInsert, request, 1, node(), "product-verdict-1", digest); err != nil {
		t.Fatal(err)
	}
	if err := replicaInsert(`INSERT INTO remediation_followup_execution_results(request_id,position,outcome,reason,rule_version,evidence_digest)
		VALUES($1,1,'inconclusive','audit_incomplete','followup-v1',$2)`, request, digest); err != nil {
		t.Fatal(err)
	}

	// 옛 설치 흉내. 항목 검사는 6f265e91(12/02) 전 정의 그대로다. 행을 넣은 뒤 칸·표를 지워 옛 모양으로 만든다.
	updateChecks := []struct {
		table, constraint, old string
		insert                 func() error
	}{
		{"remediation_followup_execution_items", "remediation_followup_execution_items_entry_id_check",
			`CHECK (entry_id ~ '^product-verdict-[1-9][0-9]{0,18}$')`,
			func() error { return replicaInsert(itemInsert, request, 2, node(), "candidate-7", digest) }},
		// #1232: 인증 없이 열림 확정의 이행점검 재현됨 사유. 옛 검사는 재현됨을 cross_read_exposed 하나만 받았다.
		{"remediation_followup_execution_results", "remediation_followup_execution_results_check",
			`CHECK ((outcome='fixed' AND reason='cross_read_denied' AND jsonb_array_length(audit_refs)>0) OR
			(outcome='reproduced' AND reason='cross_read_exposed' AND jsonb_array_length(audit_refs)>0) OR
			(outcome='inconclusive' AND reason IN ('original_request_unavailable','original_not_read_only','class_not_supported',
			'account_changed','login_method_unverified','account_login_failed','account_identity_unverified','object_missing',
			'owner_read_failed','cross_response_ambiguous','protected_data_uncomparable','scope_changed','budget_exhausted',
			'request_not_sent','result_unknown','response_truncated','target_error','audit_incomplete')))`,
			func() error {
				return replicaInsert(`INSERT INTO remediation_followup_execution_results(request_id,position,outcome,reason,rule_version,evidence_digest,audit_refs)
					VALUES($1,2,'reproduced','anonymous_read_exposed','followup-v1',$2,'[{"call_ref":"c","attempt_ref":"a"}]'::jsonb)`, request, digest)
			}},
	}
	for _, c := range updateChecks {
		exec(`ALTER TABLE ` + c.table + ` DROP CONSTRAINT ` + c.constraint)
		exec(`ALTER TABLE ` + c.table + ` ADD CONSTRAINT ` + c.constraint + ` ` + c.old)
	}
	exec(`ALTER TABLE tasks DROP COLUMN pinned_at`)
	exec(`DROP TABLE e3_seal_checks`)                 // pgdb.Open 스키마(e3_finding_schema.sql)가 만드는 표
	exec(`DROP TABLE llm_records`)                    // 설치 마이그레이션(EnsureLLMRecordsTable)이 만드는 표
	exec(`DROP TABLE diagnosis_workflow_log_entries`) // 옛 흐름 설치에는 새 사건 원장 표가 없다.
	// 갱신 전에는 옛 검사가 새 값을 거부한다(이슈가 말한 저장 실패).
	for _, c := range updateChecks {
		var pgErr *pgconn.PgError
		if err := c.insert(); !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != c.constraint {
			t.Fatalf("갱신 전 %s 새 값: %v", c.constraint, err)
		}
	}

	var name string
	if err := installer.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	adminDSN := productUpdateTestAdminDSN(t, name)
	for round := 1; round <= 2; round++ { // 두 번째는 멱등 확인: 다시 갱신해도 실패하지 않고 행을 바꾸지 않는다.
		if err := productUpdateDatabase(ctx, adminDSN, name, true); err != nil {
			t.Fatalf("갱신 %d회: %v", round, err)
		}
		if round == 1 {
			for _, c := range updateChecks {
				if err := c.insert(); err != nil {
					t.Fatalf("갱신 뒤 %s 새 값: %v", c.constraint, err)
				}
			}
		}
		var entry, kept, outcome, reason string
		var items, results int
		if err := installer.QueryRowContext(ctx, `SELECT entry_id, original_digest FROM remediation_followup_execution_items
			WHERE request_id=$1 AND position=1`, request).Scan(&entry, &kept); err != nil || entry != "product-verdict-1" || kept != digest {
			t.Fatalf("갱신 %d회 기존 항목: %q %v", round, entry, err)
		}
		if err := installer.QueryRowContext(ctx, `SELECT outcome, reason FROM remediation_followup_execution_results
			WHERE request_id=$1 AND position=1`, request).Scan(&outcome, &reason); err != nil || outcome != "inconclusive" || reason != "audit_incomplete" {
			t.Fatalf("갱신 %d회 기존 결과: %q %q %v", round, outcome, reason, err)
		}
		if err := installer.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM remediation_followup_execution_items WHERE request_id=$1),
			(SELECT count(*) FROM remediation_followup_execution_results WHERE request_id=$1)`, request).Scan(&items, &results); err != nil || items != 2 || results != 2 {
			t.Fatalf("갱신 %d회 행 수: 항목 %d 결과 %d %v", round, items, results, err)
		}
	}

	// 지운 칸은 다시 생기고 기존 작업 행은 그대로다.
	var description string
	var pinnedNull bool
	if err := installer.QueryRowContext(ctx, `SELECT description, pinned_at IS NULL FROM tasks WHERE id=$1`, task.ID).Scan(&description, &pinnedNull); err != nil ||
		description != "synthetic product update" || !pinnedNull {
		t.Fatalf("기존 작업 행: %q %v %v", description, pinnedNull, err)
	}
	// 지운 표는 다시 생기고, 설치 때와 같은 권한이 다시 걸린다. 실제 로그인 역할로도 읽힌다.
	var runtimeInsert, apiSelect, recordsInsert bool
	if err := installer.QueryRowContext(ctx, `SELECT has_table_privilege('product_runtime','e3_seal_checks','INSERT'),
		has_table_privilege('product_api','e3_seal_checks','SELECT'), has_table_privilege('product_runtime','llm_records','INSERT')`).Scan(
		&runtimeInsert, &apiSelect, &recordsInsert); err != nil || !runtimeInsert || !apiSelect || !recordsInsert {
		t.Fatalf("새 표 권한: e3_seal_checks runtime INSERT %v·api SELECT %v, llm_records runtime INSERT %v, %v", runtimeInsert, apiSelect, recordsInsert, err)
	}
	var workflowLogInsert bool
	if err := installer.QueryRowContext(ctx, `SELECT has_table_privilege('product_runtime','diagnosis_workflow_log_entries','INSERT')`).Scan(&workflowLogInsert); err != nil || !workflowLogInsert {
		t.Fatalf("흐름 원장 복구·권한: INSERT %v %v", workflowLogInsert, err)
	}
	var seals int
	if err := roles.runtime.QueryRowContext(ctx, `SELECT count(*) FROM e3_seal_checks`).Scan(&seals); err != nil || seals != 0 {
		t.Fatalf("product_runtime 새 표 읽기: %d %v", seals, err)
	}
	if err := roles.api.QueryRowContext(ctx, `SELECT count(*) FROM e3_seal_checks`).Scan(&seals); err != nil || seals != 0 {
		t.Fatalf("product_api 새 표 읽기: %d %v", seals, err)
	}
	if err := roles.runtime.QueryRowContext(ctx, `SELECT count(*) FROM llm_records`).Scan(&seals); err != nil || seals != 0 {
		t.Fatalf("product_runtime 마이그레이션 표 읽기: %d %v", seals, err)
	}
}

// productUpdateTestAdminDSN은 시험 PostgreSQL DSN의 DB 이름만 바꾼 관리자 DSN이다(newProductRoleDB의 설치 연결과 같은 모양).
func productUpdateTestAdminDSN(t *testing.T, name string) string {
	t.Helper()
	u, err := url.Parse(os.Getenv("ARTEX_FIRST_DIAGNOSIS_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	u.Path, u.RawPath = "/"+name, ""
	q := u.Query()
	q.Del("search_path")
	u.RawQuery = q.Encode()
	return u.String()
}

// 갱신은 설치 입력을 다시 읽지 않고 설치 기록에서 DB 위치와 흐름 사용 여부를 읽는다. 지문이 어긋나거나 DSN 모양이 설치가 만든 것과
// 다르면 거부한다(갱신이 엉뚱한 DB에 스키마를 적용하지 않게).
func TestProductInstalledDatabaseReadsInstallationRecord(t *testing.T) {
	f := newURLNegativeFixture(t)
	completeProductTemplateForTest(f)
	model := f.config.Profiles[0]
	f.config.Profiles = nil
	dir := filepath.Dir(f.path)
	policyPath := filepath.Join(dir, "targets-policy.json")
	dsnPath := filepath.Join(dir, "runtime.dsn")
	write := func(workflow bool, dsn string) {
		t.Helper()
		policy := productTargetPolicy{Format: "abc2lab.product-target-policy/v1", AllowedPorts: []int{443}, PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: 4, MaxTargets: 32}
		if workflow {
			policy.Workflow = &diagnosisflow.Limits{}
		}
		digest := urlNegativeWrite(t, policyPath, policy)
		f.config.Product = &urlProductInstallation{Format: "abc2lab.product-runtime/v2", TargetPolicy: urlProtectedPin{File: policyPath, SHA256: digest}, Models: []urlPreparationProfile{model}}
		urlNegativeWrite(t, f.path, f.config)
		if err := os.WriteFile(dsnPath, []byte(dsn), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runtimeDSN := productDSN("172.31.252.10", "artex_product", "product_runtime", "synthetic-runtime-password")
	for _, workflow := range []bool{true, false} {
		write(workflow, runtimeDSN)
		host, name, gotWorkflow, err := productInstalledDatabase(f.path, dsnPath)
		if err != nil || host != "172.31.252.10" || name != "artex_product" || gotWorkflow != workflow {
			t.Fatalf("흐름 %v: %q %q %v %v", workflow, host, name, gotWorkflow, err)
		}
	}

	for label, tc := range map[string]struct {
		dsn    string
		mutate func()
		want   string
	}{
		"호스트 이름":      {dsn: productDSN("postgres", "artex_product", "product_runtime", "x"), want: "runtime_dsn_invalid"},
		"관리 참조 아닌 이름": {dsn: productDSN("172.31.252.10", "artex product", "product_runtime", "x"), want: "runtime_dsn_invalid"},
		"DSN 아님":      {dsn: "host=172.31.252.10 port=notaport", want: "runtime_dsn_invalid"},
		"정책 지문 어긋남": {dsn: runtimeDSN, want: "target_policy_unreadable", mutate: func() {
			if err := os.WriteFile(policyPath, []byte(`{"format":"abc2lab.product-target-policy/v1"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"DSN 파일 없음": {dsn: runtimeDSN, want: "runtime_dsn_unreadable", mutate: func() {
			if err := os.Remove(dsnPath); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		write(true, tc.dsn)
		if tc.mutate != nil {
			tc.mutate()
		}
		if _, _, _, err := productInstalledDatabase(f.path, dsnPath); err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, 기대 %s", label, err, tc.want)
		}
	}
	if _, _, _, err := productInstalledDatabase(filepath.Join(dir, "missing.json"), dsnPath); err == nil || err.Error() != "installation_unreadable" {
		t.Errorf("설치 기록 없음: %v", err)
	}
	// 제품 블록이 없는 설치 기록(제품이 아닌 준비 설치)은 갱신할 제품 DB가 없다.
	write(true, runtimeDSN)
	f.config.Product, f.config.Profiles = nil, []urlPreparationProfile{model}
	urlNegativeWrite(t, f.path, f.config)
	if _, _, _, err := productInstalledDatabase(f.path, dsnPath); err == nil || err.Error() != "installation_unreadable" {
		t.Errorf("제품 블록 없음: %v", err)
	}
}

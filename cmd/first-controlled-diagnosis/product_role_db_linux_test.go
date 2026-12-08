//go:build linux

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/auditcheckpoint"
	"github.com/Autumn-27/artex/auditkeys"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/evidencerevision"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// productRoleDB는 설치와 같은 GRANT(productGrantRoles)를 적용한 1회용 DB와, 설치 역할(product_api·
// product_runtime·product_model_writer)로 접속한 pool이다. 각 pool은 SQL 오류를 단계·역할별로 모은다.
// 소유자 역할로 도는 시험은 트리거의 소유자 예외와 표 소유 권한 때문에 실제 설치의 권한 빠짐을 보지 못한다.
type productRoleDB struct {
	installer *db.DB
	api       *sql.DB
	runtime   *sql.DB
	writer    *sql.DB
	trace     *productRoleTrace
	// dsn은 역할별 접속 문자열이다. 설치 DSN 파일로만 DB를 여는 경로(candidateDatabase 등)를 실제로 돌리는 시험이 쓴다.
	dsn map[string]string
}

// productRoleFailure는 설치 역할로 실행한 SQL이 PostgreSQL 오류로 끝난 한 건이다.
type productRoleFailure struct {
	Step    string
	Role    string
	Code    string
	Message string
	SQL     string
}

type productRoleTrace struct {
	mu       sync.Mutex
	step     string
	failures []productRoleFailure
	// expected는 단계마다 의도한 거절(예: 같은 원본 동시 승인을 막는 트리거)의 SQLSTATE다. 표에서 따로 센다.
	expected map[string]string
	// counts는 단계·역할별로 실행한 SQL 수다. 응답 코드만으로는 경로가 SQL까지 닿았는지 알 수 없어서 센다.
	counts map[string]map[string]int
}

func (r *productRoleTrace) count(role string) {
	r.mu.Lock()
	if r.counts == nil {
		r.counts = map[string]map[string]int{}
	}
	if r.counts[r.step] == nil {
		r.counts[r.step] = map[string]int{}
	}
	r.counts[r.step][role]++
	r.mu.Unlock()
}

// statements는 그 단계에서 역할별로 실행한 SQL 수다.
func (r *productRoleTrace) statements(step string) map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for role, n := range r.counts[step] {
		out[role] = n
	}
	return out
}

// expect는 이 단계에서 code로 끝나는 SQL 오류가 의도한 거절이라고 적는다.
func (r *productRoleTrace) expect(step, code string) {
	r.mu.Lock()
	if r.expected == nil {
		r.expected = map[string]string{}
	}
	r.expected[step] = code
	r.mu.Unlock()
}

func (r *productRoleTrace) setStep(step string) {
	r.mu.Lock()
	r.step = step
	r.mu.Unlock()
}

var productRoleSpace = regexp.MustCompile(`\s+`)

func (r *productRoleTrace) add(role string, err error, statement string) {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return
	}
	statement = strings.TrimSpace(productRoleSpace.ReplaceAllString(statement, " "))
	if len(statement) > 240 {
		statement = statement[:240] + "…"
	}
	r.mu.Lock()
	r.failures = append(r.failures, productRoleFailure{Step: r.step, Role: role, Code: pg.Code, Message: pg.Message, SQL: statement})
	r.mu.Unlock()
}

// snapshot은 의도하지 않은 SQL 오류와 의도한 거절을 나눠 돌려준다.
func (r *productRoleTrace) snapshot() (unexpected, expected []productRoleFailure) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range r.failures {
		if code, ok := r.expected[f.Step]; ok && code == f.Code {
			expected = append(expected, f)
			continue
		}
		unexpected = append(unexpected, f)
	}
	return unexpected, expected
}

type productRoleSQLKey struct{}

// productRoleTracer는 실행(Exec·Query)과 준비(Prepare) 양쪽의 PostgreSQL 오류를 기록한다. 권한 검사는 실행 때,
// 열·표 이름 검사는 준비 때 나므로 둘 다 본다.
type productRoleTracer struct {
	role  string
	trace *productRoleTrace
}

func (t productRoleTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, productRoleSQLKey{}, data.SQL)
}

func (t productRoleTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	t.trace.count(t.role)
	if data.Err != nil {
		statement, _ := ctx.Value(productRoleSQLKey{}).(string)
		t.trace.add(t.role, data.Err, statement)
	}
}

func (t productRoleTracer) TracePrepareStart(ctx context.Context, _ *pgx.Conn, data pgx.TracePrepareStartData) context.Context {
	return context.WithValue(ctx, productRoleSQLKey{}, data.SQL)
}

func (t productRoleTracer) TracePrepareEnd(ctx context.Context, _ *pgx.Conn, data pgx.TracePrepareEndData) {
	if data.Err != nil {
		statement, _ := ctx.Value(productRoleSQLKey{}).(string)
		t.trace.add(t.role, data.Err, statement)
	}
}

// newProductRoleDB는 설치처럼 표를 만들고 역할을 만든 뒤 productGrantRoles(워크플로 포함)를 그대로 적용한다.
// 전용 PostgreSQL(ARTEX_FIRST_DIAGNOSIS_TEST_DSN + 소유 확인)이 있어야 한다. 끝나면 DB와 역할을 지운다.
func newProductRoleDB(t *testing.T, prefix string) *productRoleDB {
	t.Helper()
	dsn := os.Getenv("ARTEX_FIRST_DIAGNOSIS_TEST_DSN")
	if dsn == "" {
		t.Skip("전용 PostgreSQL DSN이 제공되지 않음")
	}
	if os.Getenv("ARTEX_FINALIZATION_SCOPE_TEST_OWNED") != "1" {
		t.Fatal("전용 DB 소유 확인 필요")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := prefix + "_" + productRandom(8)
	ident := func(s string) string { return pgx.Identifier{s}.Sanitize() }
	out := &productRoleDB{trace: &productRoleTrace{}, dsn: map[string]string{}}
	created := []string{}
	t.Cleanup(func() {
		for _, pool := range []*sql.DB{out.api, out.runtime, out.writer} {
			if pool != nil {
				pool.Close()
			}
		}
		if out.installer != nil {
			out.installer.Close()
		}
		if _, err := admin.Exec("DROP DATABASE IF EXISTS " + ident(name) + " WITH (FORCE)"); err != nil {
			t.Error(err)
		}
		for i := len(created) - 1; i >= 0; i-- {
			if _, err := admin.Exec("DROP ROLE " + ident(created[i])); err != nil {
				t.Error(err)
			}
		}
		admin.Close()
	})
	if _, err := admin.Exec("CREATE DATABASE " + ident(name) + " TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	u.Path, u.RawPath = "/"+name, ""
	q := u.Query()
	q.Del("search_path")
	u.RawQuery = q.Encode()
	out.installer, err = db.Open(u.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []func(context.Context, *sql.DB) error{auditcheckpoint.Migrate, auditkeys.Migrate, evidencerevision.Migrate, e2checkpoint.Migrate, diagnosisflow.Migrate} {
		if err := m(t.Context(), out.installer.DB); err != nil {
			t.Fatal(err)
		}
	}
	if out.installer.EnsureLLMUsageTable() != nil || out.installer.EnsureLLMRecordsTable() != nil {
		t.Fatal("제품 설치 표 준비 실패")
	}
	password := "synthetic-role-" + productRandom(8)
	for _, role := range []string{"product_runtime", "product_api", "product_model_writer"} {
		if _, err := admin.Exec("CREATE ROLE " + ident(role) + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '" + password + "'"); err != nil {
			t.Fatal(err)
		}
		created = append(created, role)
	}
	if _, err := admin.Exec("CREATE ROLE product_e2_head_writer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"); err != nil {
		t.Fatal(err)
	}
	created = append(created, "product_e2_head_writer")
	if err := productGrantRoles(t.Context(), out.installer.DB, name, true); err != nil {
		t.Fatal("제품 설치 GRANT 실패", err)
	}
	// CI 소켓 DSN의 query user/password가 역할 userinfo를 덮어쓰지 않게 한다.
	roleQuery := u.Query()
	for _, key := range []string{"user", "password", "dbname", "database"} {
		roleQuery.Del(key)
	}
	u.RawQuery = roleQuery.Encode()
	open := func(role string) *sql.DB {
		v := *u
		v.User = url.UserPassword(role, password)
		out.dsn[role] = v.String()
		cfg, err := pgx.ParseConfig(v.String())
		if err != nil {
			t.Fatal(err)
		}
		cfg.Tracer = productRoleTracer{role: role, trace: out.trace}
		pool := stdlib.OpenDB(*cfg)
		var current string
		if err := pool.QueryRowContext(t.Context(), `SELECT current_user`).Scan(&current); err != nil || current != role {
			t.Fatalf("%s 접속 실패: %q %v", role, current, err)
		}
		return pool
	}
	out.api, out.runtime, out.writer = open("product_api"), open("product_runtime"), open("product_model_writer")
	return out
}

// requireNoRoleFailures는 모은 SQL 오류를 단계·역할·코드·SQL 표로 남기고, 하나라도 있으면 실패한다.
func (p *productRoleDB) requireNoRoleFailures(t *testing.T) {
	t.Helper()
	failures, expected := p.trace.snapshot()
	for _, f := range expected {
		t.Logf("의도한 거절: %s | %s | %s | %s", f.Step, f.Role, f.Code, f.Message)
	}
	if len(failures) == 0 {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "설치 역할 SQL 오류 %d건\n| 단계 | 역할 | SQLSTATE | 메시지 | SQL |\n|---|---|---|---|---|\n", len(failures))
	for _, f := range failures {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | `%s` |\n", f.Step, f.Role, f.Code, f.Message, f.SQL)
	}
	if path := os.Getenv("ARTEX_ROLE_FLOW_REPORT"); path != "" {
		_ = os.WriteFile(path, []byte(b.String()), 0o600)
	}
	t.Error(b.String())
}

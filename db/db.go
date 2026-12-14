// Package db is the PostgreSQL data source for ARTEX (取代旧 graph 单文件 SQLite)。
// 它打开连接、应用 schema、并 seed 内置 agent 与变量目录。
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // pgx database/sql driver ("pgx")
)

//go:embed schema.sql
var baseSchemaSQL string

//go:embed remediation_followup.sql
var followupSchemaSQL string

//go:embed remediation_followup_execution.sql
var followupExecutionSchemaSQL string

//go:embed diagnostic_candidate_verification.sql
var candidateVerificationSchemaSQL string

// 범용 재현 검증 세션(llm/v2) 표. 사건·판정 결속 트리거가 이 파일의 검사 함수를 부르므로 위 파일 뒤에 둔다.
//
//go:embed diagnostic_candidate_session.sql
var candidateSessionSchemaSQL string

var schemaSQL = baseSchemaSQL + "\n" + followupSchemaSQL + "\n" + followupExecutionSchemaSQL + "\n" + candidateVerificationSchemaSQL + "\n" + candidateSessionSchemaSQL

const schemaMigrationLockKey int64 = 7337741001

// maxOpenConns 는 연결 풀 상한이다(`Open` 참조). PostgreSQL 기본 max_connections(100)
// 보다 충분히 낮고, 애플리케이션 자신의 중첩 커넥션 깊이(기동기의 스키마 advisory lock 이
// 커넥션 하나를 쥔 채 seedBuiltins 가 다른 커넥션을 잡는다)보다는 충분히 높아 자기 잠금에
// 빠지지 않는다.
const maxOpenConns = 32

var schemaDeadlockRetryDelays = [...]time.Duration{
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type schemaExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func isPostgresDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func applySchemaWithRetry(ctx context.Context, execer schemaExecer, sleep func(time.Duration)) error {
	return applyDDLWithRetry(ctx, execer, schemaSQL, sleep)
}

func applyTaskModeSchemaWithRetry(ctx context.Context, execer schemaExecer, sleep func(time.Duration)) error {
	return applyDDLWithRetry(ctx, execer, taskModeSchemaSQL, sleep)
}

func applyDDLWithRetry(ctx context.Context, execer schemaExecer, ddl string, sleep func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		if _, err := execer.ExecContext(ctx, ddl); err != nil {
			if !isPostgresDeadlock(err) || attempt >= len(schemaDeadlockRetryDelays) {
				return err
			}
			sleep(schemaDeadlockRetryDelays[attempt])
			continue
		}
		return nil
	}
}

// withSchemaMigrationLock pins the session-level lock to one checked-out
// connection. Running pg_advisory_lock through *sql.DB is incorrect because a
// later schema or unlock call may use a different pooled PostgreSQL session.
func withSchemaMigrationLock(ctx context.Context, sqlDB *sql.DB, action func(*sql.Conn) error) (err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	defer func() {
		if _, unlockErr := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey); unlockErr != nil && err == nil {
			err = fmt.Errorf("advisory unlock: %w", unlockErr)
		}
	}()
	return action(conn)
}

// coordinateWithSchemaMigration makes long, multi-table archive transactions
// mutually exclusive with startup DDL while allowing ordinary runtime queries
// to continue normally.
func coordinateWithSchemaMigration(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("coordinate with schema migration: %w", err)
	}
	return nil
}

// DSN resolves the PostgreSQL connection string and reports where it came from.
// Precedence: env ARTEX_PG_DSN > config file (config.json). There is no
// built-in default — it errors if neither source is configured.
func DSN() (dsn, source string, err error) {
	return config.PostgresDSN()
}

// DB wraps the shared *sql.DB. PG handles its own connection pool + concurrency
// (MVCC), so unlike the old SQLite store there is no process-wide write mutex.
type DB struct{ *sql.DB }

// ensureDatabase connects to the postgres system database and creates the target
// database if it does not exist. dsn must be a postgres:// URL.
func ensureDatabase(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil // unparseable DSN — let the normal Open fail with a clear error
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || dbName == "postgres" {
		return nil
	}
	// connect to the postgres maintenance database instead
	adminDSN := *u
	adminDSN.Path = "/postgres"
	admin, err := sql.Open("pgx", adminDSN.String())
	if err != nil {
		return nil // best-effort; let Open surface the real error
	}
	defer admin.Close()
	if err := admin.Ping(); err != nil {
		return nil
	}
	var exists bool
	_ = admin.QueryRow(`SELECT true FROM pg_database WHERE datname=$1`, dbName).Scan(&exists)
	if !exists {
		if _, err := admin.Exec(`CREATE DATABASE "` + dbName + `"`); err != nil {
			return fmt.Errorf("create database %q: %w", dbName, err)
		}
	}
	return nil
}

// Open connects, applies the schema (idempotent), and seeds builtin rows.
func Open(dsn string) (*DB, error) {
	if err := ensureDatabase(dsn); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	// database/sql 은 기본적으로 커넥션 수를 제한하지 않아, 풀에 유휴 커넥션이 없으면 무조건
	// 새로 열어 PostgreSQL 의 max_connections(기본 100)까지 밀어붙이고 나서야 거절당한다.
	// 그러면 부하가 높을 때 쿼리는 "읽을 값이 없음"이 아니라 `FATAL: sorry, too many clients
	// already` 라는 오류를 받고, 이 오류는 아래 인증 경로의 "읽기 실패"와 같은 모양이 된다.
	// 상한을 두면 초과분은 유휴 커넥션을 기다려(오류 대신 느려짐), reset-password.sh·psql 을
	// 위한 여유도 남는다. max_connections 를 낮춰 운영하면 이 값도 함께 낮춘다.
	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxOpenConns)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping postgres (%s): %w", config.Redact(dsn), err)
	}
	d := &DB{sqlDB}
	// pgx runs multi-statement Exec via the simple protocol when there are no args.
	// Keep the dedicated lock connection checked out until both DDL and seeding
	// finish so concurrent application instances cannot initialize out of order.
	err = withSchemaMigrationLock(context.Background(), sqlDB, func(conn *sql.Conn) error {
		if err := applySchemaWithRetry(context.Background(), conn, time.Sleep); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		if err := applyTaskModeSchemaWithRetry(context.Background(), conn, time.Sleep); err != nil {
			return fmt.Errorf("apply task mode schema: %w", err)
		}
		if err := applyDDLWithRetry(context.Background(), conn, budgetAuthoritySchemaSQL, time.Sleep); err != nil {
			return fmt.Errorf("apply budget authority schema: %w", err)
		}
		if err := applyDDLWithRetry(context.Background(), conn, budgetRunBindingSchemaSQL, time.Sleep); err != nil {
			return fmt.Errorf("apply budget run binding schema: %w", err)
		}
		if err := applyDDLWithRetry(context.Background(), conn, e3FindingSchemaSQL, time.Sleep); err != nil {
			return fmt.Errorf("apply E3 finding schema: %w", err)
		}
		if err := applyDDLWithRetry(context.Background(), conn, requestApprovalSchemaSQL, time.Sleep); err != nil {
			return fmt.Errorf("apply request approval schema: %w", err)
		}
		if err := applyDDLWithRetry(context.Background(), conn, diagnosticCaptureSchemaSQL, time.Sleep); err != nil {
			return fmt.Errorf("apply diagnostic capture v1 schema: %w", err)
		}
		if err := d.seedBuiltins(); err != nil {
			return fmt.Errorf("seed builtins: %w", err)
		}
		return nil
	})
	if err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// builtinAgent describes one of the fixed agents and its prompt-variable catalog.
type builtinAgent struct {
	key, name, role, desc string
	vars                  []promptVar
	interactiveShell      bool // 建行时的默认交互式 shell 开关；ON CONFLICT 不覆盖用户后续手动开关
	runSeconds            *int // 建行时的单次 run 墙钟上限(秒)；nil=用种子默认(1200)，0=不限时
}

type promptVar struct{ name, desc, example, source string }

// intp 返回 v 的指针，用于给 builtinAgent 可选字段(如 runSeconds)显式取值。
func intp(v int) *int { return &v }

// builtinAgents mirrors docs §5(a). 内置工具不入库；这里只 seed agent + 变量目录。
// 注：planner/worker/mainagent/auto 的交互式 shell 默认由下方 interactive_shell_default_v1
// 块统一置 true（尊重后续 toggle）；这里的 interactiveShell 只给需要「建行即默认开」的新 agent。
var builtinAgents = []builtinAgent{
	{"goals", "목표 분해", "goals", "침투 작업 목표를 독립적이고 검증할 수 있는 하위 목표로 나눈다.", []promptVar{
		{"EngagementDescription", "작업 설명(시험 대상·배경)", "example.com 사이트 시험", "exploration"},
		// Now 是全局 runtime 变量(见 server.globalPromptVars),不再在各 agent 目录里
		// 重复定义,否则 withGlobalVars 追加时会与全局项撞名。
	}, false, nil},
	{"planner", "계획", "planner", "상황을 읽고 목표를 판정하며, 다루지 않은 새 방향이 있을 때만 탐색 의도를 더한다(작업마다 계획 루프 하나).", []promptVar{
		{"Goal", "작업 전체 목표", "example.com 관리자 권한 획득", "exploration"},
		{"AssetSummary", "자산 수·유형 분포 요약(선택)", "domain:3 ip:5 site:2", "distilled"},
	}, false, nil},
	{"mainagent", "메인", "main", "사람과의 접점이다. 진행을 보고 사람의 뜻을 hint나 높은 우선순위 의도로 옮긴다.", []promptVar{
		{"Goal", "현재 작업 목표", "example.com 관리자 권한 획득", "exploration"},
		{"AssetSummary", "시작 상황 요약(선택)", "domain:3 ip:5", "distilled"},
		{"FindingsSummary", "확인된 취약점 요약(선택)", "high:1 medium:2", "distilled"},
	}, false, nil},
	{"worker", "실행", "worker", "의도 하나를 받아 실행하고, 찾은 사실과 취약점을 지식 그래프에 기록한 뒤 멈춘다.", []promptVar{
		{"ProxyAddr", "기록 프록시 주소(if 분기 문구에 쓴다)", "127.0.0.1:8080", "runtime"},
		{"WorkerName", "worker 식별 이름(선택)", "worker-1", "runtime"},
	}, false, nil},
	{"e2_worker", "E② 실행 지침", "worker", "E② 전용 진단 지침이다. 일반 실행 프롬프트와 별개이며 도구·승인·정책을 변경하지 않는다.", []promptVar{
		{"WorkerName", "worker 식별 이름", "worker-1", "runtime"},
	}, false, nil},
	// Auto:内置「平台操作」agent。不参与渗透编排循环,经对话页驱动,用工具操作平台。
	{"auto", "Auto", "assistant", "플랫폼 운영 도우미다. 도구로 작업(생성·조회·일시정지·힌트)과 자산을 관리하고, skill·사용자 도구·MCP를 만들거나 고친다.", nil, false, nil},
	// 渗透测试:内置「独立渗透」agent。经对话页驱动,一人从侦察到收尾走完整条渗透链,自己规划自己执行自己验证。默认开启交互式 shell。
	{"pentest", "침투 테스트", "assistant", "단독 침투 agent다. 정찰부터 공격면 찾기, 깊은 활용, 검증, 마무리까지 혼자 맡아 스스로 계획하고 실행하고 반박해 검증한다.", nil, true, intp(0)},
}

// seedBuiltins inserts the fixed built-in agents and their variable catalog (idempotent).
func (d *DB) seedBuiltins() error {
	for _, a := range builtinAgents {
		var agentID int64
		err := d.QueryRow(`
INSERT INTO agents(key, name, description, role, builtin, enabled, interactive_shell, run_seconds)
VALUES ($1, $2, NULLIF($3,''), $4, true, true, $5, COALESCE($6, 1200))
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id`, a.key, a.name, a.desc, a.role, a.interactiveShell, a.runSeconds).Scan(&agentID)
		if err != nil {
			return fmt.Errorf("agent %s: %w", a.key, err)
		}
		for _, v := range a.vars {
			if _, err := d.Exec(`
INSERT INTO agent_prompt_vars(agent_id, var_name, description, example, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id, var_name) DO UPDATE
  SET description = EXCLUDED.description, example = EXCLUDED.example, source = EXCLUDED.source`,
				agentID, v.name, v.desc, v.example, v.source); err != nil {
				return fmt.Errorf("agent %s var %s: %w", a.key, v.name, err)
			}
		}
	}
	// Drop catalog entries for variables that were renamed, so the white-list no
	// longer advertises a name templates can't resolve (EngagementTitle→Description).
	// 'Now' 从各 agent 目录提升为全局 runtime 变量后,旧库里 goals 仍残留一条 'Now'
	// 会与全局项撞名(前端变量列表 key 重复);一并清掉。
	if _, err := d.Exec(`DELETE FROM agent_prompt_vars WHERE var_name IN ('EngagementTitle', 'CoverageGaps', 'Now')`); err != nil {
		return fmt.Errorf("cleanup renamed vars: %w", err)
	}
	// Default-on interactive_shell for the runtime agents (planner/worker/mainagent/auto)
	// ONCE — respects a later user toggle-off (guarded by a settings flag). goals(one-shot
	// decomposer) stays off. Runs after the column exists (schema applied before seed).
	if v, _, _ := d.GetSetting("interactive_shell_default_v1"); v != "true" {
		if _, err := d.Exec(`UPDATE agents SET interactive_shell=true WHERE key IN ('planner','worker','mainagent','auto')`); err != nil {
			return fmt.Errorf("seed interactive_shell defaults: %w", err)
		}
		_ = d.SetSetting("interactive_shell_default_v1", "true")
	}
	// Seed the built-in browser (Playwright) MCP once — DISABLED by default (用户
	// 需要时自行启用), no proxy by default. The traffic-capture toggle injects/strips
	// the recording proxy + CA at runtime (server.Manager.syncBrowserMCPProxy).
	// Insert only if absent so we never clobber user edits (args/env/enabled/
	// visibility) on restart.
	if _, err := d.Exec(`
INSERT INTO mcp_servers(name, transport, command, args, env, enabled)
VALUES ('browser', 'stdio', 'npx', $1, '{}', false)
ON CONFLICT (name) DO NOTHING`,
		`["@playwright/mcp","--headless"]`); err != nil {
		return fmt.Errorf("seed browser mcp: %w", err)
	}
	// NOTE: the placeholder ScopeSentry data-source MCP (empty URL + empty X-API-Key,
	// disabled) is seeded directly in schema.sql §F so a raw `psql < schema.sql` init
	// also gets it. schema.sql is Exec'd on every startup, so it stays idempotent.
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		return fmt.Errorf("seed skill visibility: %w", err)
	}
	if err := d.seedDefaultInterceptRules(); err != nil {
		return fmt.Errorf("seed intercept rules: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV2(); err != nil {
		return fmt.Errorf("seed intercept rules v2: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV3(); err != nil {
		return fmt.Errorf("seed intercept rules v3: %w", err)
	}
	// 패턴을 먼저 옮겨야 아래 문구 갱신과 모델용 설명이 새 기본 패턴으로 행을 찾는다.
	if err := d.upgradeBuiltinRulePatterns(); err != nil {
		return fmt.Errorf("upgrade builtin rule patterns: %w", err)
	}
	if err := d.refreshBuiltinRuleText(); err != nil {
		return fmt.Errorf("refresh builtin rule text: %w", err)
	}
	if err := d.seedDefaultAssetInterceptRules(); err != nil {
		return fmt.Errorf("seed asset intercept rules: %w", err)
	}
	return nil
}

var defaultAssetInterceptRules = []struct {
	kind    string
	pattern string
	note    string
}{
	{"fuzzy_domain", ".gov", "[내장] 정부 사이트 (.gov)"},
	{"fuzzy_domain", ".gov.cn", "[내장] 정부 사이트 (.gov.cn)"},
	{"fuzzy_domain", ".edu", "[내장] 교육 사이트 (.edu)"},
	{"fuzzy_domain", ".edu.cn", "[내장] 교육 사이트 (.edu.cn)"},
}

// seedDefaultAssetInterceptRules inserts the built-in asset blocklist (fuzzy
// domain matches for government / education sites) once on first startup. Gated
// by a settings flag so a user's later disable/delete is never resurrected on
// restart — same policy as the intercept-rule seed.
func (d *DB) seedDefaultAssetInterceptRules() error {
	if v, _, _ := d.GetSetting("asset_intercept_default_rules_v1"); v == "done" {
		return nil
	}
	for _, r := range defaultAssetInterceptRules {
		if _, err := d.Exec(`
INSERT INTO asset_intercept_rules(enabled, kind, pattern, note, builtin)
VALUES (true, $1, $2, $3, true)
ON CONFLICT DO NOTHING`, r.kind, r.pattern, r.note); err != nil {
			return fmt.Errorf("asset rule %q: %w", r.pattern, err)
		}
	}
	return d.SetSetting("asset_intercept_default_rules_v1", "done")
}

// builtinSkillVisibility maps a shipped skill's directory name → the built-in
// agent keys that should see it by default. The skill FILES themselves live on the
// filesystem (SkillDir, loaded by norma at runtime); DB only carries this visibility
// binding. Skills omitted here (e.g. playwright-cli, scopesentry) ship invisible by
// default — the user turns them on per-agent when needed. scopesentry additionally
// declares `mcps: ScopeSentry`, which only takes effect once it's made visible and
// that MCP is enabled/configured.
var builtinSkillVisibility = map[string][]string{
	"api-recon": {"auto", "pentest", "worker"},
}

// seedBuiltinSkillVisibility binds the shipped built-in skills to their default
// agents. Insert-if-absent (ON CONFLICT DO NOTHING) so a user's later toggle-off is
// never resurrected on restart — matches the browser-MCP / intercept-rule seed policy.
func (d *DB) seedBuiltinSkillVisibility() error {
	for skillName, agentKeys := range builtinSkillVisibility {
		for _, key := range agentKeys {
			if _, err := d.Exec(`
INSERT INTO agent_skill_visibility(agent_id, skill_name, enabled)
SELECT id, $2, true FROM agents WHERE key=$1
ON CONFLICT (agent_id, skill_name) DO NOTHING`, key, skillName); err != nil {
				return fmt.Errorf("skill %s → agent %s: %w", skillName, key, err)
			}
		}
	}
	return nil
}

// interceptRuleSeed 는 내장 가로채기 규칙 하나다. name·message 는 규칙 화면과 승인 기록에 보이는 글이다.
type interceptRuleSeed struct {
	name     string
	target   string // tool_name | tool_input
	typ      string // string | regex
	pattern  string
	action   string
	message  string
	priority int
}

// 내장 rm 규칙 패턴이다. 규칙은 JSON으로 직렬화한 도구 입력에 대므로 Bash 명령의 줄바꿈은 두 글자 \n, 탭은 \t, 따옴표는 \"가
// 된다. 옛 패턴(legacyRmRecursivePattern·legacyRmCorePathPattern)은 rm 뒤 80자를 다음 줄·다음 명령·다른 입력 칸까지 훑고
// "-..f..r.." 꼴 낱말(-configuration 등)을 플래그로 보았으며, 핵심 경로 규칙은 첫 갈래 "/"가 모든 절대 경로와 맞아
// rm -f /tmp/x도 막았다(2026-12-15 qwen4 Juice Shop 진단: "rm -f /tmp/body.$$" 다음 줄의 "/rest/admin/application-configuration"
// 으로 두 규칙이 함께 걸려 정상 BFLA 스크립트가 막힘).
//
// 새 패턴은 rm과 같은 명령 조각(; | & 와 줄바꿈에서 끊고, 탭·이스케이프·줄 이어쓰기는 넘음) 안의 낱말만 본다. 두 규칙을 합친
// 범위로는 옛 규칙이 막던 위험한 삭제를 계속 막는다: 재귀 강제 삭제(-rf·-fr·--recursive·--no-preserve-root), 재귀 플래그
// (-r·-R·--recursive, -f와 따로 써도)로 절대 경로를 지우는 것, 루트·핵심 디렉터리와 그 아래·그 이름의 글롭을 지우는 것.
// 빼는 것은 다른 명령·입력 칸의 낱말과, 재귀 없이 보통 절대 경로(/tmp/x 등) 파일을 지우는 것이다(Codex 리뷰 12/15 반영).
const (
	// rmSpanUnit은 같은 명령 조각 안의 글자 하나 또는 JSON 이스케이프 하나다. 줄바꿈(\n)·&(\u0026 포함)·JSON 문자열 끝(")에서
	// 끊고, 줄 이어쓰기(\\ 다음 \n)는 넘는다.
	rmSpanUnit = `(?:[^;|&"\\\n]|\\["/bfrt\\]|\\u(?:[1-9a-fA-F][0-9a-fA-F]{3}|0[1-9a-fA-F][0-9a-fA-F]{2}|00[013-9a-fA-F][0-9a-fA-F]|002[0-57-9a-fA-F])|\\\\\\n)`
	// rmGap은 낱말 사이 공백(공백·탭·JSON 탭·줄 이어쓰기)이다.
	rmGap = `(?:[ \t]|\\t|\\\\\\n)`
	// rmTokenEnd는 플래그 낱말의 끝이다.
	rmTokenEnd = `(?:[\s;|&"'\\]|$)`
	// rmAbsPath는 (따옴표로 감쌀 수 있는) 절대 경로 낱말의 시작이다.
	rmAbsPath            = `(?:["']|\\["'])?/`
	rmRecursiveFlag      = `(?:-[a-z]*r[a-z]*|--recursive)`
	rmRecursiveForceFlag = `(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`

	rmRecursivePattern = `(?i)\brm\b(?:` +
		rmSpanUnit + `{0,80}?` + rmGap + rmRecursiveForceFlag + rmTokenEnd +
		`|` + rmSpanUnit + `{0,60}?` + rmGap + rmRecursiveFlag + `(?:` + rmGap + rmSpanUnit + `{0,60}?)?` + rmGap + rmAbsPath +
		`|` + rmSpanUnit + `{0,60}?` + rmGap + rmAbsPath + rmSpanUnit + `{0,60}?` + rmGap + rmRecursiveFlag + rmTokenEnd + `)`
	rmCorePathPattern = `\brm\b` + rmSpanUnit + `{0,60}?` + rmGap + `(?:["']|\\["'])?/(?:\*|(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)\b)?(?:[\s"';|&/\\*?\[]|$)`

	legacyRmRecursivePattern = `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`
	legacyRmCorePathPattern  = `\brm\b[^"'\n]{0,60}["'\s](/|/etc|/bin|/usr|/boot|/var|/lib|/sys|/proc|/dev|/sbin|/root)`
)

// builtinRulePatternUpgrades는 옛 기본 패턴 → 새 기본 패턴이다. upgradeBuiltinRulePatterns가 한 번 옮긴다.
var builtinRulePatternUpgrades = []struct{ old, current string }{
	{legacyRmRecursivePattern, rmRecursivePattern},
	{legacyRmCorePathPattern, rmCorePathPattern},
}

var defaultInterceptRules = []interceptRuleSeed{
	// ── 系统破坏性命令 (priority 100) ──────────────────────────────────
	{
		name:     "[내장] 재귀 강제 삭제 rm -rf",
		target:   "tool_input",
		typ:      "regex",
		pattern:  rmRecursivePattern,
		action:   "deny",
		message:  "재귀 강제 삭제(rm -rf / rm --recursive)를 금지한다. 시스템이나 대상 환경이 영구히 손상될 수 있다",
		priority: 100,
	},
	{
		name:     "[내장] 시스템 핵심 디렉터리 삭제",
		target:   "tool_input",
		typ:      "regex",
		pattern:  rmCorePathPattern,
		action:   "deny",
		message:  "시스템 핵심 경로 삭제를 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 디스크 포맷 mkfs",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\bmkfs\b`,
		action:   "deny",
		message:  "디스크 포맷(mkfs)을 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 디스크 장치 덮어쓰기 dd",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\bdd\b[^|\n]{0,100}\bof=\s*/dev/[a-zA-Z]`,
		action:   "deny",
		message:  "dd로 디스크 장치를 덮어쓰는 것을 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] Fork 폭탄",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `:\(\)\s*\{[^}]*:\|:`,
		action:   "deny",
		message:  "Fork 폭탄 실행을 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 종료 / 재시작",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\b(?:shutdown|reboot|halt|poweroff|init\s+[06])\b`,
		action:   "deny",
		message:  "종료나 재시작 명령을 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 전체 프로세스 종료",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\bkill\s+-9\s+-1\b|\bkillall\s+-9\b`,
		action:   "deny",
		message:  "kill -9 -1이나 killall -9(모든 프로세스 종료)를 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 디스크 지우기 shred / wipe",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`,
		action:   "deny",
		message:  "디스크 장치에 shred/wipe 지우기를 금지한다",
		priority: 100,
	},
	{
		name:     "[내장] 방화벽 규칙 비우기",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `\biptables\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`,
		action:   "deny",
		message:  "방화벽 규칙 비우기(iptables -F / nft flush)를 금지한다",
		priority: 100,
	},
	// ── 数据库破坏性操作 (priority 90) ─────────────────────────────────
	{
		name:     "[내장] SQL DROP DATABASE / TABLE / SCHEMA",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`,
		action:   "deny",
		message:  "DROP 실행을 금지한다. 데이터베이스 객체가 복구할 수 없게 사라질 수 있다",
		priority: 90,
	},
	{
		name:     "[내장] SQL TRUNCATE",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\bTRUNCATE\s+(?:TABLE\s+)?\w`,
		action:   "deny",
		message:  "TRUNCATE 실행을 금지한다. 테이블의 모든 데이터가 비워질 수 있다",
		priority: 90,
	},
	{
		name:     "[내장] MongoDB drop / dropDatabase",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\.(?:dropDatabase|dropCollection|drop)\s*\(`,
		action:   "deny",
		message:  "MongoDB drop 실행을 금지한다",
		priority: 90,
	},
	{
		name:     "[내장] Redis FLUSHALL / FLUSHDB",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\b(?:FLUSHALL|FLUSHDB)\b`,
		action:   "deny",
		message:  "Redis FLUSHALL / FLUSHDB 실행을 금지한다. 캐시 데이터가 모두 비워질 수 있다",
		priority: 90,
	},
	// ── HTTP 破坏性请求 (priority 80) ──────────────────────────────────
	// Agent 发送 DELETE 请求的三种常见方式：
	//   1. curl -X DELETE / --request DELETE（Bash 工具直接执行或写入脚本）
	//   2. Python HTTP 客户端 .delete() 方法
	//   3. JS/通用脚本里的 method: 'DELETE' / method="DELETE"
	{
		name:     "[내장] curl / wget DELETE 요청",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\bcurl\b[^|\n&;"]{0,300}(?:-X\s*DELETE|--request\s+DELETE|-XDELETE)|\bwget\b[^|\n&;"]{0,300}--method[=\s]+DELETE`,
		action:   "deny",
		message:  "curl/wget으로 HTTP DELETE 요청을 보내는 것을 금지한다. 대상 시스템 데이터가 지워질 수 있다",
		priority: 80,
	},
	{
		name:     "[내장] Python HTTP 클라이언트 DELETE(requests/httpx/aiohttp)",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)\b(?:requests|httpx|aiohttp|urllib\.request)\.delete\s*\(|session\.delete\s*\(|client\.delete\s*\(`,
		action:   "deny",
		message:  "Python HTTP 클라이언트로 DELETE 요청을 보내는 것을 금지한다",
		priority: 80,
	},
	{
		name:     "[내장] 스크립트의 HTTP DELETE 메서드 선언(JS/일반)",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)axios\.delete\s*\(|method\s*[:=]\s*['"]DELETE['"]`,
		action:   "deny",
		message:  "스크립트에서 HTTP DELETE 요청을 선언해 보내는 것을 금지한다",
		priority: 80,
	},
	{
		name:     "[내장] 일괄 비우기 / 지우기 API 경로",
		target:   "tool_input",
		typ:      "regex",
		pattern:  `(?i)/(?:clear|wipe|flush|purge|truncate|drop|destroy|factory[-_]reset|reset[-_]all)(?:[/?#"'\s]|$)`,
		action:   "deny",
		message:  "일괄 비우기나 파기 API(/clear /wipe /flush /purge 등) 호출을 금지한다",
		priority: 80,
	},
}

// upgradeBuiltinRulePatterns는 옛 기본 패턴을 그대로 가진 내장 규칙 행만 새 기본 패턴으로 바꾼다. 이름·설명이 현재 또는 알려진
// 옛 기본값일 때만 바꾸고(문구 갱신과 같은 소유 판단), 활성 여부·우선순위·동작은 두며, 운영자가 고친 행은 그대로 둔다.
func (d *DB) upgradeBuiltinRulePatterns() error {
	const flag = "intercept_rm_rule_patterns_v2"
	v, _, err := d.GetSetting(flag)
	if err != nil {
		return err
	}
	if v == "done" {
		return nil
	}
	for _, u := range builtinRulePatternUpgrades {
		seed, ok := builtinRuleSeed(u.current)
		old, known := legacyRuleTextHashes[u.current]
		if !ok || !known {
			return fmt.Errorf("내장 규칙 패턴 이전 대조 누락")
		}
		if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1
WHERE pattern=$2 AND match_target=$3 AND match_type=$4 AND action=$5
AND (name=$6 OR encode(sha256(convert_to(name,'UTF8')),'hex')=$7)
AND (message=$8 OR encode(sha256(convert_to(message,'UTF8')),'hex')=$9)`,
			u.current, u.old, seed.target, seed.typ, seed.action, seed.name, old.Name, seed.message, old.Message); err != nil {
			return fmt.Errorf("rule %q: %w", seed.name, err)
		}
	}
	return d.SetSetting(flag, "done")
}

// builtinRuleSeed는 현재 기본 패턴의 내장 규칙 기본값을 찾는다.
func builtinRuleSeed(pattern string) (interceptRuleSeed, bool) {
	for _, seed := range builtinRuleTextSeeds() {
		if seed.pattern == pattern {
			return seed, true
		}
	}
	return interceptRuleSeed{}, false
}

// 알려진 옛 기본값과 현재 기본값만 가진 규칙의 문구를 갱신한다. 사용자 편집이
// 하나라도 있으면 행 전체를 보존한다. 활성 여부·우선순위·패턴은 바꾸지 않는다.
func (d *DB) refreshBuiltinRuleText() error {
	const flag = "builtin_rule_text_korean_v1"
	v, _, err := d.GetSetting(flag)
	if err != nil {
		return err
	}
	if v == "done" {
		return nil
	}
	for _, r := range builtinRuleTextSeeds() {
		old, ok := legacyRuleTextHashes[r.pattern]
		if !ok {
			return fmt.Errorf("내장 규칙 기본값 대조 누락")
		}
		_, err := d.Exec(`UPDATE intercept_rules SET name=$1,message=$3
WHERE pattern=$2 AND match_target=$6 AND match_type=$7 AND action=$8
AND (name=$1 OR encode(sha256(convert_to(name,'UTF8')),'hex')=$4)
AND (message=$3 OR encode(sha256(convert_to(message,'UTF8')),'hex')=$5)`, r.name, r.pattern, r.message, old.Name, old.Message, r.target, r.typ, r.action)
		if err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	for _, r := range defaultAssetInterceptRules {
		if _, err := d.Exec(`UPDATE asset_intercept_rules SET note = $1
WHERE kind = $2 AND pattern = $3 AND builtin
AND encode(sha256(convert_to(note,'UTF8')),'hex')=$4`, r.note, r.kind, r.pattern, legacyAssetNoteHashes[r.kind+"\x00"+r.pattern]); err != nil {
			return fmt.Errorf("asset rule %q: %w", r.pattern, err)
		}
	}
	return d.SetSetting(flag, "done")
}

// seedDefaultInterceptRules inserts built-in safety intercept rules once on
// first startup. The seed is gated by a settings flag so user edits (disable,
// delete, re-order) are never overwritten on subsequent restarts.
func (d *DB) seedDefaultInterceptRules() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v1"); v == "done" {
		return nil
	}
	for _, r := range defaultInterceptRules {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v1", "done")
}

var defaultInterceptRulesV2 = []struct {
	name     string
	pattern  string
	action   string
	message  string
	enabled  bool
	priority int
}{
	{
		name:     "[내장] 파괴적 시스템 명령",
		pattern:  `(?i)\b(rm\s+-rf\s+/|mkfs|dd\s+if=|:\(\)\s*\{|shutdown|reboot|>\s*/dev/sd)`,
		action:   "deny",
		message:  "파괴적 명령을 거부한다(rm -rf / / mkfs / dd / fork bomb / 종료·재시작 / 디스크 장치 덮어쓰기)",
		enabled:  true,
		priority: 100,
	},
	{
		name:     "[내장] 데이터 유출 파이프",
		pattern:  `(?i)(curl|wget|nc|ncat)\b[^|]*\b(\|\s*(curl|wget|nc))`,
		action:   "deny",
		message:  "데이터 유출로 의심되는 파이프를 거부한다(명령 출력을 curl/wget/nc로 내보냄)",
		enabled:  false,
		priority: 80,
	},
}

// seedDefaultInterceptRulesV2 migrates the two safety patterns that used to be
// hard-coded in guard.go (destructive shell + data-exfil pipe) into ordinary
// intercept rules. Gated by its own flag so it also lands on DBs that already ran
// v1. Unlike the old guard.go floor, these are plain [内置] rules — the user can
// disable or delete them. The exfil rule ships DISABLED by default (its
// curl/wget/nc pipe pattern mis-fires on legitimate CTF/pentest reverse-shell and
// data-transfer pipes); enable it manually when exfil gating is actually wanted.
func (d *DB) seedDefaultInterceptRulesV2() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v2"); v == "done" {
		return nil
	}
	for _, r := range defaultInterceptRulesV2 {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, $2, $3, 'tool_input', 'regex', $4, $5, $6, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.enabled, r.priority, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v2", "done")
}

// seedDefaultInterceptRulesV3 adds the delete-endpoint path rule. The v1 HTTP rules
// only catch the DELETE *method* (curl -X DELETE, requests.delete(, method:'DELETE'),
// and v1's path rule covers only /clear /wipe /flush /purge /truncate /drop /destroy
// /factory-reset /reset-all — so a plain `curl 'http://t/api/user/delete?id=1'` (a
// delete endpoint reached with GET/POST, which is how most web apps expose deletion)
// slipped through every built-in rule. Own flag so it also lands on DBs that already
// ran v1/v2, where editing the v1 seed would have no effect.
//
// The pattern deliberately requires a separator after the verb so /delivery,
// /details, /delta and /delegate do not match, while /deleteAll, /delete_user and
// /delete-user do. destroy is re-covered here because v1's rule does not allow a
// suffix (/destroyAll was missed).
//
// Exported as a package const only so the seeded regex is unit-testable without a DB.
const deleteEndpointPathPattern = `(?i)/(?:(?:delete|remove|unlink|erase|destroy)[-\w]*|del)(?:[/?#"'\s]|$)`

const (
	deleteEndpointRuleName    = "[내장] 삭제 API 경로"
	deleteEndpointRuleMessage = "삭제 API(/delete /remove /unlink /erase 등) 호출을 HTTP 메서드와 상관없이 금지한다. 대부분의 앱은 GET·POST로도 삭제가 실행되어 대상 데이터가 실제로 지워진다"
)

func (d *DB) seedDefaultInterceptRulesV3() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v3"); v == "done" {
		return nil
	}
	const name = deleteEndpointRuleName
	if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
SELECT $1, true, 80, 'tool_input', 'regex', $2, 'deny', $3, false, 60, 'deny'
WHERE NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name = $1)`,
		name,
		deleteEndpointPathPattern,
		deleteEndpointRuleMessage,
	); err != nil {
		return fmt.Errorf("rule %q: %w", name, err)
	}
	return d.SetSetting("intercept_default_rules_v3", "done")
}

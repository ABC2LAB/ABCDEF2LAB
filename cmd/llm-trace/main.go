// Command llm-trace는 회차(task) 하나의 모델 호출 기록(llm_records)을 읽기 전용으로 읽어, 모델이 무엇을 보고
// 무엇을 했는지(새 입력·추론·답 글·도구 호출)를 세션별 흐름과 표시(반복·오류 등)로 정리한 분석 파일을 만든다.
// 기록은 설치 입력 llm_records로 켠 설치에만 있다. 결과물에는 대상 응답·시험 계정 값이 그대로 들어가므로
// 저장소 밖에만 쓴다.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	dsnEnvironment = "ARTEX_LLM_TRACE_DSN"
	// 기록은 회차당 1 GiB까지라 읽는 데 오래 걸릴 수 있다.
	defaultTimeout = 5 * time.Minute
	maximumTimeout = 30 * time.Minute
	// listLimit은 --list가 보여 주는 최근 회차 수다.
	listLimit = 50
)

type failure string

func (e failure) Error() string { return string(e) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(parent context.Context, args []string, getenv func(string) string, out, errOut io.Writer) int {
	fail := func(reason string) int {
		_ = json.NewEncoder(errOut).Encode(struct {
			Error string `json:"error"`
		}{reason})
		return 1
	}
	flags := flag.NewFlagSet("llm-trace", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var list bool
	var taskID, outDir string
	var timeout time.Duration
	flags.BoolVar(&list, "list", false, "기록이 있는 최근 회차 목록")
	flags.StringVar(&taskID, "task-id", "", "분석할 회차(task) ID")
	flags.StringVar(&outDir, "out", "", "결과를 쓸 새 디렉터리(저장소 밖, 없어야 함)")
	flags.DurationVar(&timeout, "timeout", defaultTimeout, "연결·조회 전체 시간 상한")
	if flags.Parse(args) != nil || flags.NArg() != 0 || timeout <= 0 || timeout > maximumTimeout {
		return fail("invalid_arguments")
	}
	taskID = strings.TrimSpace(taskID)
	if list == (taskID != "") || list == (outDir != "") {
		return fail("invalid_arguments")
	}
	dsn := getenv(dsnEnvironment)
	if strings.TrimSpace(dsn) == "" {
		return fail("dsn_required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return fail("connection_configuration_failed")
	}
	// 고정된 public 표와 pg_catalog만 보게 해 연결의 search_path로 다른 함수·연산자가 끼어들지 않게 한다.
	cfg.RuntimeParams["search_path"] = "pg_catalog"
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var result any
	var runErr error
	if list {
		result, runErr = listTasks(ctx, db)
	} else {
		result, runErr = trace(ctx, db, taskID, outDir)
	}
	closeErr := db.Close()
	if runErr != nil {
		var known failure
		if errors.As(runErr, &known) {
			return fail(string(known))
		}
		return fail(queryFailure(ctx).Error())
	}
	if closeErr != nil {
		return fail("connection_close_failed")
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return fail("report_encoding_failed")
	}
	if _, err = out.Write(append(encoded, '\n')); err != nil {
		return fail("output_failed")
	}
	return 0
}

func queryFailure(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return failure("timeout")
	}
	if ctx.Err() != nil {
		return failure("cancelled")
	}
	return failure("query_failed")
}

type taskListing struct {
	TaskID string    `json:"task_id"`
	Calls  int64     `json:"calls"`
	First  time.Time `json:"first"`
	Last   time.Time `json:"last"`
}

func listTasks(ctx context.Context, db *sql.DB) ([]taskListing, error) {
	rows, err := db.QueryContext(ctx, listSQL, listLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []taskListing{}
	for rows.Next() {
		var item taskListing
		if err := rows.Scan(&item.TaskID, &item.Calls, &item.First, &item.Last); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type traceSummary struct {
	TaskID   string         `json:"task_id"`
	Calls    int            `json:"calls"`
	Sessions int            `json:"sessions"`
	Flags    map[string]int `json:"flags"`
	Out      string         `json:"out"`
}

// trace는 한 회차의 행을 id 순서로 읽어 분석 파일을 임시 디렉터리에 다 쓴 뒤에만 --out 이름으로 옮긴다
// (실패하면 반쯤 쓴 결과가 남지 않는다).
func trace(ctx context.Context, db *sql.DB, taskID, outDir string) (traceSummary, error) {
	target, err := checkOutputDir(outDir)
	if err != nil {
		return traceSummary{}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return traceSummary{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var count int64
	if err := tx.QueryRowContext(ctx, countSQL, taskID).Scan(&count); err != nil {
		return traceSummary{}, err
	}
	if count == 0 {
		return traceSummary{}, failure("no_records")
	}
	work, err := os.MkdirTemp(parentDir(target), ".llm-trace-")
	if err != nil {
		return traceSummary{}, failure("output_failed")
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(work)
		}
	}()
	rep, err := newReport(taskID, work)
	if err != nil {
		return traceSummary{}, failure("output_failed")
	}
	rows, err := tx.QueryContext(ctx, recordsSQL, taskID)
	if err != nil {
		rep.close()
		return traceSummary{}, err
	}
	for rows.Next() {
		var row recordRow
		if err := rows.Scan(&row.ID, &row.Time, &row.Model, &row.Profile, &row.Session, &row.Worker, &row.LatencyMs,
			&row.InputTokens, &row.OutputTokens, &row.Status, &row.Error, &row.Request, &row.Response); err != nil {
			rows.Close()
			rep.close()
			return traceSummary{}, err
		}
		if err := rep.add(parseCall(row)); err != nil {
			rows.Close()
			rep.close()
			return traceSummary{}, failure("output_failed")
		}
	}
	if err := rows.Err(); err != nil {
		rep.close()
		return traceSummary{}, err
	}
	rows.Close()
	if err := rep.finish(); err != nil {
		return traceSummary{}, failure("output_failed")
	}
	if err := publishOutput(work, target); err != nil {
		return traceSummary{}, err
	}
	done = true
	return traceSummary{TaskID: taskID, Calls: rep.calls, Sessions: len(rep.sessions), Flags: rep.flagCounts, Out: target}, nil
}

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/loginattempt"
)

// E2HTTPLoginAttemptsFile은 회차 상태 디렉터리의 로그인 시도 기록 파일이다(계약 §6, 0600, 덧붙이기). 탐색·진단 단계가 같은
// 파일에 쓰고, 진단 단계는 시작 때 앞 단계 행으로 연속 실패 수를 잇는다(§5 회차당).
const E2HTTPLoginAttemptsFile = "login-attempts.jsonl"

// E2HTTPLoginHistoryUnavailableFile은 앞 단계(탐색)의 로그인 기록 인계가 확인되지 않았다는 표지(0600)다. 탐색이 경계를 열기
// 전에 쓰고 인계가 확인될 때만 지운다. 있으면 진단 단계는 회차 공통 연속 실패 상한을 지킬 수 없으므로 로그인 시도만 보내지
// 않는다(계약 §5, #969 동찬 리뷰 P2 두 번: 인계 뒤 기록·표지 저장이 모두 실패해도 표지가 남는다).
const E2HTTPLoginHistoryUnavailableFile = "login-attempts.unavailable"

// maxLoginAttemptRowBytes는 기록 한 줄 상한이다. 넘는 줄은 읽지 않는다(행은 칸 이름·상한 있는 목록뿐이라 닿지 않는다).
const maxLoginAttemptRowBytes = 64 << 10

// E2HTTPLoginAttemptLimits는 모델 직접 로그인 판정 설정이다(계약 §4·§5). 제품 발급이 값을 정하고 코드에 박지 않는다.
type E2HTTPLoginAttemptLimits struct {
	// MaxConsecutiveFailures는 아이디별 연속 실패 상한이다(사용자 결정 2026-11-26, 기본 3).
	MaxConsecutiveFailures int `json:"max_consecutive_failures"`
	// MaxContrastProbes는 시도마다 보내는 프로그램 대조 요청 URL 수 상한이다(계약 §4, 기본 3).
	MaxContrastProbes int `json:"max_contrast_probes"`
	// TokenMinBytes는 응답 JSON·헤더 값을 세션 토큰 후보로 볼 최소 길이다(계약 §3).
	TokenMinBytes int `json:"token_min_bytes"`
}

func (l *E2HTTPLoginAttemptLimits) valid() bool {
	return l != nil && l.MaxConsecutiveFailures > 0 && l.MaxContrastProbes >= 0 && l.TokenMinBytes > 0
}

var errLoginAttempts = errors.New("server: login attempt tracker unavailable")

// validE2HTTPLoginAttempts는 판정 설정이 있으면 맞는 값인지, 모델 로그인 인증 칸에 판정 설정이 있는지 본다(상한 없이 로그인이
// 나가지 않게). 정책 문서 검증과 실행 정책 읽기가 같이 쓴다.
func validE2HTTPLoginAttempts(policy E2HTTPFilePolicy) bool {
	if policy.LoginAttempts != nil && !policy.LoginAttempts.valid() {
		return false
	}
	return policy.Auth == nil || !policy.Auth.ModelLogin || policy.LoginAttempts != nil || policy.FollowupOnly && policy.LoginAttempts == nil
}

// newE2HTTPLoginAttempts는 모델 직접 로그인 회차의 진단 단계 판정기를 만든다. 성공한 등록 계정 로그인의 세션은 세션
// 저장소에 넣어 확정 단계 계정 결속(E③)과 보낸 요청의 계정 귀속에 쓴다. 기록 파일의 앞 단계 행으로 연속 실패 수를 잇는다.
// onLocked는 등록 계정이 새로 잠길 때 부른다(없어도 된다, E2HTTPRequest.OnAccountLocked).
func newE2HTTPLoginAttempts(ctx context.Context, policy E2HTTPFilePolicy, credentials []agent.E2HTTPAccountCredential, store *e2HTTPSessionStore, prober *loginContrastProber, onLocked func()) (*loginattempt.Tracker, error) {
	if !policy.LoginAttempts.valid() || store == nil {
		return nil, errLoginAttempts
	}
	// 판정 기준 origin: 대상 승인 origin(모델 요청 규칙). 로그인 방식(9칸) 없이 결속한 정책에도 같다(9칸-1).
	u, err := url.Parse(e2HTTPApprovedOrigin(policy))
	if err != nil || u.Host == "" || prober == nil {
		return nil, errLoginAttempts
	}
	prober.origin = u
	accounts := make([]loginattempt.Account, 0, len(credentials))
	for _, c := range credentials {
		accounts = append(accounts, loginattempt.Account{Label: c.Label, Username: c.Username, Password: c.Password})
	}
	path := filepath.Join(policy.StateDir, E2HTTPLoginAttemptsFile)
	seed, complete, err := readLoginAttemptRows(path)
	if err != nil {
		return nil, err
	}
	unavailable := !complete
	if _, statErr := os.Lstat(filepath.Join(policy.StateDir, E2HTTPLoginHistoryUnavailableFile)); statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
		unavailable = true
	}
	if unavailable {
		log.Print("[e2-http] 앞 단계 로그인 기록을 넘겨받지 못함: 이 실행은 로그인 시도를 보내지 않음(일반 요청은 계속)")
	}
	limits := policy.LoginAttempts
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: policy.RunRef, Stage: loginattempt.StageDiagnosis, Origin: u, Accounts: accounts,
		MaxConsecutiveFailures: limits.MaxConsecutiveFailures, MaxContrastProbes: limits.MaxContrastProbes, TokenMinBytes: limits.TokenMinBytes,
		Sink:        func(row loginattempt.Row) { appendLoginAttemptRow(ctx, path, row) },
		OnSucceeded: func(label string, session http.Header) { store.replace(label, session) },
		OnProbe:     prober.notify, HistoryUnavailable: unavailable, OnAccountLocked: onLocked})
	if err != nil {
		return nil, errLoginAttempts
	}
	tracker.Seed(seed)
	return tracker, nil
}

// e2HTTPExplorationLearnedLogins는 같은 회차 탐색 단계에서 판정기가 성공으로 본 등록 계정 로그인의 모양을 계정마다 하나(마지막
// 성공) 고른다(경로·메서드·형식·칸 이름, 값 없음). 진단 Worker 지침에 넣는다(계약 §6-4, 사용자 결정 2026-12-01: 12/1 NodeGoat
// 4회차는 탐색에서 user1로 로그인했는데 진단은 아이디 칸 이름을 짐작해 모두 틀렸다). 행은 결과가 바뀔 때마다 다시 남으므로
// 시도(attempt_ref)마다 마지막 행을 본다. 읽지 못하거나 성공이 없으면 빈 목록이다.
func e2HTTPExplorationLearnedLogins(stateDir string, credentials []agent.E2HTTPAccountCredential) []agent.E2HTTPLearnedLogin {
	if len(credentials) == 0 {
		return nil
	}
	// 인계가 불완전하면(손상된 줄을 건너뛰었거나 인계 불가 표지가 남음) 그 성공이 마지막 판정인지 알 수 없다. 판정기가 이때
	// 로그인 송신을 막는 것(newE2HTTPLoginAttempts)과 같은 기준으로 아무것도 넘기지 않는다(#1062 이동찬 리뷰 P2).
	rows, complete, err := readLoginAttemptRows(filepath.Join(stateDir, E2HTTPLoginAttemptsFile))
	if err != nil || !complete || len(rows) == 0 {
		return nil
	}
	if _, statErr := os.Lstat(filepath.Join(stateDir, E2HTTPLoginHistoryUnavailableFile)); statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	registered := map[string]bool{}
	for _, c := range credentials {
		registered[c.Label] = true
	}
	latest := map[string]loginattempt.Row{}
	var order []string
	for _, row := range rows {
		if row.Stage != loginattempt.StageExploration || row.AttemptRef == "" {
			continue
		}
		if _, seen := latest[row.AttemptRef]; !seen {
			order = append(order, row.AttemptRef)
		}
		latest[row.AttemptRef] = row
	}
	byAccount := map[string]agent.E2HTTPLearnedLogin{}
	for _, ref := range order {
		row := latest[ref]
		if row.Outcome != loginattempt.OutcomeSucceeded || !registered[row.AccountLabel] || row.IdentifierField == "" || row.PasswordField == "" {
			continue
		}
		byAccount[row.AccountLabel] = agent.E2HTTPLearnedLogin{Account: row.AccountLabel, Method: row.Method, Path: row.Path, Format: row.Format,
			IdentifierField: row.IdentifierField, PasswordField: row.PasswordField,
			OtherFields: append([]string(nil), row.OtherFields...), FieldsFromResponse: append([]string(nil), row.FieldsFromResponse...)}
	}
	out := make([]agent.E2HTTPLearnedLogin, 0, len(byAccount))
	for _, l := range byAccount {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Account < out[j].Account })
	return out
}

// readLoginAttemptRows는 앞 단계가 남긴 행을 읽는다. 파일이 없으면 빈 목록이다. 형식이 틀린 줄이 있으면 그 줄은 건너뛰고
// complete를 거짓으로 돌려준다(빠진 행이 있으면 연속 실패 수를 알 수 없다). 파일을 읽지 못하면 오류다.
func readLoginAttemptRows(path string) (rows []loginattempt.Row, complete bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, nil
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 4096), maxLoginAttemptRowBytes)
	skipped := 0
	for scanner.Scan() {
		var row loginattempt.Row
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row.Schema != loginattempt.Schema {
			skipped++
			continue
		}
		rows = append(rows, row)
	}
	if scanner.Err() != nil {
		return rows, false, nil
	}
	if skipped > 0 {
		log.Printf("[e2-http] 로그인 시도 기록에서 읽지 못한 줄 %d개를 건너뜀", skipped)
	}
	return rows, skipped == 0, nil
}

// MarkLoginHistoryUnavailable은 앞 단계 로그인 기록 인계가 확인되지 않았다고 남긴다(표지 파일, 0600). 쓰지 못하면 오류다.
func MarkLoginHistoryUnavailable(stateDir string) error {
	if stateDir == "" {
		return errLoginAttempts
	}
	return os.WriteFile(filepath.Join(stateDir, E2HTTPLoginHistoryUnavailableFile), []byte("unavailable\n"), 0o600)
}

// ClearLoginHistoryUnavailable은 앞 단계 로그인 기록 인계가 확인됐을 때 표지를 지운다. 이미 없으면 성공이다. 지우지 못하면
// 오류다(표지가 남아 진단 단계가 로그인 시도를 보내지 않는다).
func ClearLoginHistoryUnavailable(stateDir string) error {
	if stateDir == "" {
		return errLoginAttempts
	}
	if err := os.Remove(filepath.Join(stateDir, E2HTTPLoginHistoryUnavailableFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// appendLoginAttemptRow는 행 하나를 덧붙인다. 쓰지 못해도 송신은 멈추지 않는다(감사 기록이 아님). 로그와 진단 사건만 남긴다.
func appendLoginAttemptRow(ctx context.Context, path string, row loginattempt.Row) {
	b, err := json.Marshal(row)
	if err == nil {
		var f *os.File
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err == nil {
			_, err = f.Write(append(b, '\n'))
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		log.Print("[e2-http] 로그인 시도 기록을 쓰지 못함")
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "login_attempt_record_failed", Stage: "execution", Status: "failed", RunRef: row.RunRef})
	}
}

// AppendLoginAttemptRows는 앞 단계(탐색 경계)의 로그인 시도 행을 회차 상태 디렉터리 기록에 덧붙인다(0600). 진단 단계 판정기가
// 실행을 잡을 때 이 행으로 연속 실패 수를 잇는다.
func AppendLoginAttemptRows(stateDir string, rows []loginattempt.Row) error {
	if stateDir == "" {
		return errLoginAttempts
	}
	if len(rows) == 0 {
		return nil
	}
	var buf []byte
	for _, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			return errLoginAttempts
		}
		buf = append(append(buf, b...), '\n')
	}
	f, err := os.OpenFile(filepath.Join(stateDir, E2HTTPLoginAttemptsFile), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return errLoginAttempts
	}
	_, err = f.Write(buf)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

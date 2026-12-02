package server

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/modelguard"
)

// NewFirstDiagnosisReportHandler는 이미 저장된 한 작업만 제공한다.
// pool은 호출자가 소유하며 HTTP drain 뒤 닫는다. 실행·복구·모델·migration·seed는 시작하지 않는다.
func NewFirstDiagnosisReportHandler(ctx context.Context, pool *sql.DB, keyDir, dataDir string, taskID int64) (http.Handler, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || taskID <= 0 || CheckFirstDiagnosisReportDatabase(ctx, pool) != nil {
		return nil, ErrControlledReadHostConfiguration
	}
	var explorationID int64
	if pool.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&explorationID) != nil || explorationID <= 0 {
		return nil, ErrControlledReadHostConfiguration
	}
	key, err := readControlledReadAssemblyJWTKey(keyDir, dataDir)
	if err != nil {
		return nil, ErrControlledReadHostConfiguration
	}
	guard := modelguard.NewList()
	if guard.Add(modelguard.SourceJWTKey, key) != nil || guard.AddOptional(modelguard.SourceAdminPasswordEnv, []byte(os.Getenv(adminPasswordEnv))) != nil {
		clear(key)
		return nil, ErrControlledReadHostConfiguration
	}
	// 전체 Server 생성자는 기존 실행을 복구할 수 있으므로 보고서와 인증이 쓰는 DB만 제공한다.
	s := &Server{ctx: ctx, m: &Manager{pg: &db.DB{DB: pool}}, jwtKey: key, modelGuard: guard}
	if s.bootstrapFirstDiagnosisAuth() != nil || ctx.Err() != nil {
		clear(key)
		return nil, ErrControlledReadHostConfiguration
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tasks/{id}/saved-request-approvals", s.serveSavedRequestApprovals)
	mux.HandleFunc("GET /api/tasks/{id}/saved-request-approvals/{approvalID}", s.serveSavedRequestApprovals)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", func(w http.ResponseWriter, r *http.Request) { s.serveCoverageGraph(w, r, taskID) })
	mux.HandleFunc("GET /api/tasks/{id}/diagnosis-run", func(w http.ResponseWriter, r *http.Request) { s.serveDiagnosisRun(w, r, taskID) })
	mux.HandleFunc("GET /api/tasks/{id}/access-map", func(w http.ResponseWriter, r *http.Request) { s.serveAccessMap(w, r, taskID) })
	// 끝난 회차의 에이전트 활동(계약 public-activity §끝난 회차): 저장된 활동 목록만 읽는다. 이력 · 스트림 · 상세는 열지 않는다.
	mux.HandleFunc("GET "+savedActivityPath, func(w http.ResponseWriter, r *http.Request) { s.serveSavedActivity(w, r, explorationID) })
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/login", s.authLoginWithRefresh)
	mux.HandleFunc("POST /api/auth/refresh", s.authRefresh)
	mux.HandleFunc("POST /api/auth/logout", s.authLogout)
	mux.HandleFunc("GET /api/report/diagnostic", s.diagnosticReport)
	mux.HandleFunc("GET /api/report/diagnostic/image", s.diagnosticCaptureImage)
	mux.HandleFunc("GET /api/report/diagnostic/remediation", s.listDiagnosticRemediation)
	mux.HandleFunc("POST /api/report/diagnostic/remediation", s.createDiagnosticRemediation)
	mux.HandleFunc("GET /api/report/diagnostic/remediation/prompt", s.copyDiagnosticRemediation)
	scoped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil {
			writeErr(w, http.StatusServiceUnavailable, "저장 보고서 서비스가 종료되었습니다")
			return
		}
		switch r.URL.Path {
		case "/api/health", "/api/auth/status", "/api/auth/login", "/api/auth/refresh", "/api/auth/logout":
		case savedActivityPath:
			if requested, ok := savedActivityRequestTask(r); !ok || requested != taskID {
				writeErr(w, http.StatusForbidden, "선택한 작업의 저장 활동만 사용할 수 있습니다")
				return
			}
		default:
			requested, ok := firstDiagnosisReportRequestTask(r)
			if !ok || requested != taskID {
				writeErr(w, http.StatusForbidden, "선택한 작업의 저장 보고서만 사용할 수 있습니다")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
	return cors(s.requireAuth(scoped)), nil
}

const (
	savedActivityPath = "/api/exploration/activity"
	// 저장 활동 한 쪽의 기본 · 최대 줄 수(실행 중 활동 조회의 기본값과 화면의 쪽 크기)
	savedActivityDefaultLimit = 300
	savedActivityMaxLimit     = 500
)

// savedActivityRequestTask는 저장 활동 조회의 task 번호다. 읽기(GET)만, task · since · limit 하나씩 정규 자연수만 받는다.
// intent · session 등 다른 질의는 받지 않는다(실행 중 공개 활동 조회 managementOperationsTask와 같은 범위).
func savedActivityRequestTask(r *http.Request) (int64, bool) {
	if r.Method != http.MethodGet || r.URL.Path != savedActivityPath || r.URL.RawPath != "" {
		return 0, false
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, false
	}
	for key, values := range query {
		if (key != "task" && key != "since" && key != "limit") || len(values) != 1 || !canonicalNatural(values[0]) {
			return 0, false
		}
	}
	task, err := strconv.ParseInt(query.Get("task"), 10, 64)
	return task, err == nil && task > 0
}

// serveSavedActivity는 끝난 회차의 저장된 활동을 순번 오름차순으로 준다(실행 중 Server.activity와 같은 모양: items · cursor).
// 요약 · 도구 이름은 이 서버의 보호 값 목록(관리 API 서명 키 · 관리자 비밀번호)과 대조한다 — 실행이 끝나 그 회차의 목록
// (모델 키 · E② 키 · E③ 표식)은 없고, 그 값들은 기록할 때의 가림이 막는다(계약 public-activity §보호 값).
func (s *Server) serveSavedActivity(w http.ResponseWriter, r *http.Request, explorationID int64) {
	query := r.URL.Query()
	since, _ := strconv.ParseInt(query.Get("since"), 10, 64)
	limit := savedActivityDefaultLimit
	if raw := query.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, savedActivityMaxLimit)
		}
	}
	items, cursor, err := s.m.pg.Exploration(explorationID).ActivityList(nil, since, limit)
	if err != nil {
		log.Printf("[report] 저장 활동 조회 실패")
		writeErr(w, http.StatusServiceUnavailable, "저장 활동을 읽을 수 없습니다")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"items": s.taskActivityDTOs(items), "cursor": cursor})
}

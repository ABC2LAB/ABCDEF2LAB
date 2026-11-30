package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 데이터 소스 오류를 대조군으로 써 뒤쪽 JWT 거부가 Bearer 전용 가드를 가리지 않게 한다.
func TestDiagnosisRunRejectsNonBearerBeforeStorage(t *testing.T) {
	pool, err := sql.Open("pgx", "postgres:///synthetic-unused")
	if err != nil {
		t.Fatal(err)
	}
	if err = pool.Close(); err != nil {
		t.Fatal(err)
	}
	s := &Server{m: &Manager{pg: &db.DB{DB: pool}}}
	for _, mode := range []string{"missing", "cookie", "query", "empty-bearer", "basic", "bearer-storage-control"} {
		t.Run(mode, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/tasks/7/diagnosis-run", nil)
			switch mode {
			case "cookie":
				r.AddCookie(&http.Cookie{Name: "artex_token", Value: "synthetic-session"})
			case "query":
				r.URL.RawQuery = "token=synthetic-session"
			case "empty-bearer":
				r.Header.Set("Authorization", "Bearer ")
			case "basic":
				r.Header.Set("Authorization", "Basic synthetic-session")
			case "bearer-storage-control":
				r.Header.Set("Authorization", "Bearer synthetic-session")
			}
			w := httptest.NewRecorder()
			s.serveDiagnosisRun(w, r, 7)
			want := http.StatusUnauthorized
			if mode == "bearer-storage-control" {
				want = http.StatusServiceUnavailable
			}
			if w.Code != want {
				t.Fatalf("authentication/storage ordering: status=%d want=%d", w.Code, want)
			}
		})
	}
}

func TestDiagnosisRunPersistsClosureFailureOwnedPostgres(t *testing.T) {
	pg := approvalTestDB(t)
	for _, failed := range []bool{false, true} {
		name := "complete"
		if failed {
			name = "closure-failed"
		}
		t.Run(name, func(t *testing.T) {
			task, err := pg.CreateTask("synthetic run outcome", "fixture", nil, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := pg.DeleteTask(task.ID); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			service := newRequestApprovalService(nil)
			if err = service.admitRun(ctx, task.ID, "synthetic-run", cancel); err != nil {
				t.Fatal(err)
			}
			service.runStarted(task.ID)
			if service.runFinished(task.ID, nil, false) {
				t.Fatal("unexpected stop")
			}
			supervisor := &FirstDiagnosisSupervisor{m: &Manager{pg: pg}, server: &Server{requestApprovals: service}, runStarted: true, runTask: strconv.FormatInt(task.ID, 10)}
			var closureErr error
			if failed {
				closureErr = errors.New("synthetic close failure")
			}
			saved, saveErr := supervisor.PersistRunOutcomeStored(t.Context(), closureErr)
			if saveErr != nil || !saved {
				t.Fatalf("actual save not confirmed: stored=%v err=%v", saved, saveErr)
			}
			saved, saveErr = supervisor.PersistRunOutcomeStored(t.Context(), closureErr)
			if saveErr != nil || !saved {
				t.Fatalf("same canonical stored run not confirmed: stored=%v err=%v", saved, saveErr)
			}
			var raw []byte
			if err = pg.QueryRowContext(t.Context(), `SELECT payload FROM exploration_nodes WHERE exploration_id=$1 AND origin=$2`, task.ExplorationID, diagnosisRunOrigin).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var stored diagnosisRunRecord
			if err = json.Unmarshal(raw, &stored); err != nil {
				t.Fatal(err)
			}
			wantPhase := "closed"
			if failed {
				wantPhase = "failed"
			}
			if stored.TaskID != task.ID || stored.Run.Phase != wantPhase || stored.Run.ClosureFailed != failed || stored.Run.DrainComplete == failed || stored.Run.Outcome != "completed" {
				t.Fatalf("closure outcome misreported: %+v", stored.Run)
			}
		})
	}
}

// 외곽 라우터가 아니라 실제 저장 결과 핸들러의 task 결속을 검증한다.
func TestDiagnosisRunBoundTaskRejectsOtherwiseReadableResult(t *testing.T) {
	pg := approvalTestDB(t)
	var tasks []int64
	for i := 0; i < 2; i++ {
		task, err := pg.CreateTask("synthetic bound run", "fixture", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task.ID)
		t.Cleanup(func() {
			if err := pg.DeleteTask(task.ID); err != nil {
				t.Error(err)
			}
		})
		if err = saveDiagnosisRun(t.Context(), pg.DB, task.ID, requestApprovalRunState{Phase: "closed", Outcome: "completed", RunRef: "synthetic-bound-run", DrainComplete: true}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{m: &Manager{pg: pg}, jwtKey: []byte("synthetic-bound-run-signing-key-material")}
	hash, err := s.reloadPassHash()
	if err != nil {
		t.Fatal(err)
	}
	token, err := signJWT(s.signingKey(hash))
	if err != nil {
		t.Fatal(err)
	}
	request := func(bound int64) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/tasks/"+strconv.FormatInt(tasks[1], 10)+"/diagnosis-run", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.serveDiagnosisRun(w, r, bound)
		return w
	}
	control := request(tasks[1])
	var stored diagnosisRunRecord
	if control.Code != http.StatusOK || json.Unmarshal(control.Body.Bytes(), &stored) != nil || stored.TaskID != tasks[1] {
		t.Fatal("authorized control failed", control.Code)
	}
	denied := request(tasks[0])
	if denied.Code != http.StatusForbidden {
		t.Fatal("foreign stored run became readable", denied.Code)
	}
}

func TestDiagnosisRunOutcomeWhitelistIndependently(t *testing.T) {
	valid := requestApprovalRunState{Phase: "closed", Outcome: "completed", RunRef: "synthetic-outcome", DrainComplete: true}
	if !validDiagnosisRun(valid) {
		t.Fatal("valid completed control rejected")
	}
	for _, outcome := range []string{"", "running", "unknown", "safe", "unregistered"} {
		t.Run(outcome, func(t *testing.T) {
			state := valid
			state.Outcome = outcome
			if validDiagnosisRun(state) {
				t.Fatalf("unregistered outcome %q accepted", outcome)
			}
		})
	}
}

// 문맥 취소로 끝난 실행은 호출자가 운영자 중지로 확인했을 때만 cancelled로 저장한다(#454 재상 지적). 설치·위임
// 검사 실패 같은 다른 문맥 취소는 failed 그대로이고, 마감 실패면 운영자 중지라도 failed다. 보내기 전 검사가 끊은 회차
// (protectedValueStopError)는 초안처럼 cancelled이고, 막힌 모델 요청 오류만 있고 회차를 끊지 않았으면 failed다(2026-11-30).
func TestDiagnosisRunStoresContextCancelAsStopOnlyForOperatorOwnedPostgres(t *testing.T) {
	pg := approvalTestDB(t)
	for _, tc := range []struct {
		name         string
		operatorStop bool
		runErr       error
		closureErr   error
		wantPhase    string
		wantOutcome  string
	}{
		{"operator-stop", true, firstDiagnosisFailure(context.Canceled), nil, "closed", "cancelled"},
		{"other-cancel", false, firstDiagnosisFailure(context.Canceled), nil, "failed", "failed"},
		{"operator-stop-closure-failed", true, firstDiagnosisFailure(context.Canceled), errors.New("synthetic close failure"), "failed", "failed"},
		{"protected-value-stop", false, protectedValueStopError(protectedStopContext(t), firstDiagnosisFailure(errors.New("planning refused"))), nil, "closed", "cancelled"},
		{"protected-value-stop-closure-failed", false, protectedValueStopError(protectedStopContext(t), firstDiagnosisFailure(errors.New("planning refused"))), errors.New("synthetic close failure"), "failed", "failed"},
		{"refused-call-without-stop", false, firstDiagnosisFailure(ErrModelInputProtectedValue), nil, "failed", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, err := pg.CreateTask("synthetic cancelled run", "fixture", nil, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := pg.DeleteTask(task.ID); err != nil {
					t.Error(err)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			service := newRequestApprovalService(nil)
			if err = service.admitRun(ctx, task.ID, "synthetic-run", cancel); err != nil {
				t.Fatal(err)
			}
			service.runStarted(task.ID)
			runErr := tc.runErr
			if service.runFinished(task.ID, runErr, false) {
				t.Fatal("unexpected stop request")
			}
			supervisor := &FirstDiagnosisSupervisor{m: &Manager{pg: pg}, server: &Server{requestApprovals: service}, runStarted: true, runTask: strconv.FormatInt(task.ID, 10), runErr: runErr}
			if saved, saveErr := supervisor.PersistRunOutcomeStoredStop(t.Context(), tc.closureErr, tc.operatorStop); saveErr != nil || !saved {
				t.Fatalf("save: stored=%v err=%v", saved, saveErr)
			}
			var raw []byte
			if err = pg.QueryRowContext(t.Context(), `SELECT payload FROM exploration_nodes WHERE exploration_id=$1 AND origin=$2`, task.ExplorationID, diagnosisRunOrigin).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var stored diagnosisRunRecord
			if err = json.Unmarshal(raw, &stored); err != nil || stored.Run.Phase != tc.wantPhase || stored.Run.Outcome != tc.wantOutcome {
				t.Fatalf("stored run: %+v err=%v", stored.Run, err)
			}
		})
	}
}

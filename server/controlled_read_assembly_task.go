package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	pgdb "github.com/Autumn-27/artex/db"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type FirstDiagnosisPreparedTask struct {
	TaskID        int64 `json:"task_id"`
	ExplorationID int64 `json:"exploration_id"`
}

// 실제 DB ID를 발급받되 intent, 모델 호출, 엔진 실행은 시작하지 않는다.
// 생성과 paused 표시는 같은 트랜잭션이며 부분 task가 admission에 노출되지 않는다.
// MaxFirstDiagnosisTaskSeconds는 첫 진단 task 시간(회차 실행 시간)의 코드 상한이다. 설치 runtime_limits.run_seconds가
// 이보다 크면 설치를 거부한다(C32, 2026-11-14 900초에서 3600초로, 2026-12-11 7200초로 올림: 넓은 대상(crAPI)이 3600초
// 시간 상한으로 먼저 닫혀 진단을 끝내지 못했다. 권한 구간·E③ 확정 몫은 이 값에서 계산되므로 같이 따라간다).
const MaxFirstDiagnosisTaskSeconds = 7200

// MaxFirstDiagnosisShutdownSeconds는 launch 정리 시간(shutdown_timeout_seconds)의 상한이다.
const MaxFirstDiagnosisShutdownSeconds = 60

// MaxFirstDiagnosisHTTPAuthority는 일반 HTTP 회차 권한(authority)의 최대 구간이다. 권한은 회차 실행 시간 + 정리 시간 동안
// 유효해야 하므로 두 상한을 더한 값이다. 그래서 설치가 고를 수 있는 가장 긴 회차도 권한 안에서 끝난다(2026-11-14 15분에서
// 올림: 실행 시간 상한을 3600초로 올린 뒤 약 880초를 넘는 회차가 권한 발급에서 실패했다).
const MaxFirstDiagnosisHTTPAuthority = time.Duration(MaxFirstDiagnosisTaskSeconds+MaxFirstDiagnosisShutdownSeconds) * time.Second

// FirstDiagnosisRunTimeout은 감독자 Run 하나의 뒷받침 기한이다. 회차 실행 시간은 호출자 문맥(URL 실행의 실행 시간)과
// 시간 상한 마감이 정하므로, 이 기한은 가장 긴 회차(권한 구간과 같은 값)보다 먼저 끊지 않아야 한다(이전 30분 고정은
// 실행 시간 약 1950초를 넘는 회차를 시간 상한 마감 전에 실패로 끊었다, #581 윤재상 리뷰).
const FirstDiagnosisRunTimeout = MaxFirstDiagnosisHTTPAuthority

func PrepareFirstDiagnosisTask(ctx context.Context, pool *sql.DB, description, goal string, profileID int64, timeoutSeconds int) (FirstDiagnosisPreparedTask, error) {
	refuse := func() (FirstDiagnosisPreparedTask, error) {
		return FirstDiagnosisPreparedTask{}, ErrControlledReadHostConfiguration
	}
	if ctx == nil || ctx.Err() != nil || pool == nil || !validControlledPreparationText(description, 16<<10) || !validControlledPreparationText(goal, 16<<10) || profileID <= 0 || timeoutSeconds < 1 || timeoutSeconds > MaxFirstDiagnosisTaskSeconds {
		return refuse()
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(bounded, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return refuse()
	}
	defer tx.Rollback()
	var id int64
	if tx.QueryRowContext(bounded, `SELECT id FROM llm_profiles WHERE id=$1`, profileID).Scan(&id) != nil || id != profileID {
		return refuse()
	}
	var out FirstDiagnosisPreparedTask
	if tx.QueryRowContext(bounded, `INSERT INTO explorations(description,goal) VALUES($1,$2) RETURNING id`, description, goal).Scan(&out.ExplorationID) != nil {
		return refuse()
	}
	payload, _ := json.Marshal(map[string]string{"summary": "Task origin: " + description + "; goal: " + goal, "description": description, "goal": goal})
	if _, err = tx.ExecContext(bounded, `INSERT INTO exploration_nodes(exploration_id,kind,payload,priority,state,origin) VALUES($1,'fact',$2,0,'origin','system')`, out.ExplorationID, string(payload)); err != nil {
		return refuse()
	}
	if tx.QueryRowContext(bounded, `INSERT INTO tasks(description,goal,exploration_id,llm_profile_id,active_llm_profile_id,paused,queued,timeout_seconds,plan_heartbeat_seconds,coverage_enabled) VALUES($1,$2,$3,$4,$4,true,false,$5,$6,false) RETURNING id`, description, goal, out.ExplorationID, profileID, timeoutSeconds, pgdb.MinPlanHeartbeatSeconds).Scan(&out.TaskID) != nil {
		return refuse()
	}
	if _, err = tx.ExecContext(bounded, `INSERT INTO task_llm_profiles(task_id,profile_id,position) VALUES($1,$2,0)`, out.TaskID, profileID); err != nil {
		return refuse()
	}
	if bounded.Err() != nil || tx.Commit() != nil {
		return refuse()
	}
	return out, nil
}

// FirstDiagnosisBoundTask는 준비 서비스가 URL 진단 회차에 결속한 작업이다(제품 실행기가 보호 상태 디렉터리에 남긴 기록).
type FirstDiagnosisBoundTask struct {
	TaskID        int64
	ExplorationID int64
}

// FirstDiagnosisInterruptedOrigin은 끊긴 실행의 고정 사유 표지(exploration_nodes fact)의 origin이다. 실행 종료 기록
// (first_diagnosis_run_v1)과 같은 자리에 두어 보고서가 종료 기록 대신 읽는다.
const FirstDiagnosisInterruptedOrigin = "first_diagnosis_interrupted_v1"

// FirstDiagnosisInterruptedReason은 표지의 고정 사유다. 준비 서비스가 실행 도중 끝나 마감하지 못했다는 사실만 적는다.
const FirstDiagnosisInterruptedReason = "preparation_service_stopped"

type firstDiagnosisInterruptedRecord struct {
	Version    int       `json:"version"`
	TaskID     int64     `json:"task_id"`
	Reason     string    `json:"reason"`
	RecordedAt time.Time `json:"recorded_at"`
}

// ReleaseInterruptedFirstDiagnosisTasks는 이전 URL 진단 회차가 결속했지만 마감하지 못한 작업을, 정상 마감
// (FirstDiagnosisSupervisor.drainTask)과 같은 일시정지 상태(paused=true, queued=false)로 돌리고 고정 사유 표지를 남긴다.
// 돌린 수를 돌려준다.
//
// 준비 서버는 시작할 때 끝나지 않았는데 일시정지도 아닌 작업이 있으면 다른 실행을 자동 복원하지 않으려고 시작을
// 거부한다(newServerConfiguredWithOptions). 준비 서비스가 drainTask 전에 죽으면 그 작업이 paused=false로 남아, 볼륨을
// 지우기 전까지 같은 설치의 모든 새 점검이 task_binding/preparation_server_failed로 실패했다(#912 러너 재현, 11/25).
//
// 대상은 previous뿐이다: 제품 실행기가 이 준비 서비스의 회차가 결속한 작업으로 기록했고, 그 회차의 Execute가 돌아오지
// 못해 기록이 남은 작업이다. 준비 서비스는 이전 회차가 돌아왔거나 자원 마감이 확인된 뒤에만 새 시작을 받으므로
// (diagnosisprep blocksStart) 그 회차는 끝났다. 기록에 없는 작업(다른 실행·대기 작업)은 건드리지 않아 준비 서버의 거부가
// 그대로 남는다(#927 이동찬 P1). 결과는 추정하지 않는다: status·intent·기록은 그대로 두고 일시정지·대기 칸만 바꾼다.
func ReleaseInterruptedFirstDiagnosisTasks(ctx context.Context, pool *sql.DB, current int64, previous []FirstDiagnosisBoundTask) (int64, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || current <= 0 {
		return 0, ErrControlledReadHostConfiguration
	}
	for _, p := range previous {
		if p.TaskID <= 0 || p.ExplorationID <= 0 || p.TaskID == current {
			return 0, ErrControlledReadHostConfiguration
		}
	}
	if len(previous) == 0 {
		return 0, nil
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(bounded, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, ErrControlledReadHostConfiguration
	}
	defer tx.Rollback()
	var released int64
	for _, p := range previous {
		// 조건은 준비 서버 시작 검사의 거부 조건(!Paused || Queued)과 끝난 상태(pgdb.IsTerminal)를 그대로 옮긴 것이다.
		var id int64
		err := tx.QueryRowContext(bounded, `UPDATE tasks SET paused=true,queued=false
 WHERE id=$1 AND exploration_id=$2 AND deleted_at IS NULL AND status NOT IN ('done','failed','timeout') AND (paused=false OR queued=true)
 RETURNING id`, p.TaskID, p.ExplorationID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil || id != p.TaskID {
			return 0, ErrControlledReadHostConfiguration
		}
		payload, err := json.Marshal(firstDiagnosisInterruptedRecord{Version: 1, TaskID: p.TaskID, Reason: FirstDiagnosisInterruptedReason, RecordedAt: time.Now().UTC()})
		if err != nil {
			return 0, ErrControlledReadHostConfiguration
		}
		if _, err := tx.ExecContext(bounded, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'fact','confirmed',$2,$3::jsonb)`, p.ExplorationID, FirstDiagnosisInterruptedOrigin, string(payload)); err != nil {
			return 0, ErrControlledReadHostConfiguration
		}
		released++
	}
	if bounded.Err() != nil || tx.Commit() != nil {
		return 0, ErrControlledReadHostConfiguration
	}
	return released, nil
}

// SeedFirstDiagnosisTarget은 원본 작업 시작의 대상 자산 등록(seed)을 첫 진단 준비에서 한다(C24, 루프 복원 결정안
// §9-5). 진단 Planner의 list_assets·list_untested_assets가 대상에서 시작하게 한다. 작업 설명 글을 파싱하지 않고,
// 승인 범위로 검사한 대상 URL의 origin 하나만 등록한다. 실행 역할의 자산 쓰기 권한(#481)이 필요하다.
func SeedFirstDiagnosisTarget(ctx context.Context, pool *sql.DB, prepared FirstDiagnosisPreparedTask, targetURL string) error {
	if ctx == nil || ctx.Err() != nil || pool == nil || prepared.TaskID <= 0 || prepared.ExplorationID <= 0 {
		return ErrControlledReadHostConfiguration
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ErrControlledReadHostConfiguration
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if raw := u.Port(); raw != "" {
		if port, err = strconv.Atoi(raw); err != nil || port < 1 || port > 65535 {
			return ErrControlledReadHostConfiguration
		}
	}
	store := &pgdb.DB{DB: pool}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	// 원본 서비스 upsert는 그 호스트의 루트 도메인 자산도 작업에 붙인다. 승인 대상 호스트만 붙게 한다(#481과 같음).
	assets := store.Assets().WithHostLinkFilter(func(name string) bool { return strings.TrimSuffix(strings.ToLower(name), ".") == host })
	if _, err := seedTargetAsset(assets, store.Exploration(prepared.ExplorationID), prepared.TaskID, u.Scheme, host, port); err != nil {
		return errors.Join(ErrControlledReadHostConfiguration, err)
	}
	return nil
}

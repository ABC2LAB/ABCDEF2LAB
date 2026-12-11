package server

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
)

type fakeWorkflowAssetStore struct {
	upserts []db.UpsertEndpointReq
	scopes  []string
	failURL string
}

func (f *fakeWorkflowAssetStore) UpsertEndpoint(req db.UpsertEndpointReq) (int64, error) {
	f.upserts = append(f.upserts, req)
	if req.URL == f.failURL {
		return 0, errors.New("synthetic upsert failure")
	}
	return int64(len(f.upserts)), nil
}

func (f *fakeWorkflowAssetStore) AddAutoScope(taskID int64, assetType, domain, rawURL, ip string) error {
	f.scopes = append(f.scopes, fmt.Sprintf("%d|%s|%s|%s|%s", taskID, assetType, domain, rawURL, ip))
	return nil
}

// 고른 끝점은 작업 자산으로 한 번만 올리고(요청 모양 이름은 파라미터로), IP 주소 대상은 IP 칸에도 넣는다. 실패한 끝점은
// 다음 라운드에 다시 올리고, 다른 작업은 따로 센다(작업 68).
func TestRegisterWorkflowEndpointsOncePerTask(t *testing.T) {
	r := &E2HTTPRuntime{}
	store := &fakeWorkflowAssetStore{failURL: "http://10.0.0.5:8080/api/fail"}
	endpoints := []diagnosisflow.CoverageEndpoint{
		{ID: "endpoint-a", Method: "POST", URL: "http://10.0.0.5:8080/api/coupon", QueryKeys: []string{"page"}, BodyKeys: []string{"coupon_code"}},
		{ID: "endpoint-b", Method: "GET", URL: "http://10.0.0.5:8080/api/fail"},
	}
	if r.registerWorkflowEndpoints("7", 7, store, endpoints) {
		t.Fatal("registration failure must withhold the planner round")
	}
	if len(store.upserts) != 2 || len(store.scopes) != 1 {
		t.Fatalf("first round upserts=%d scopes=%v", len(store.upserts), store.scopes)
	}
	first := store.upserts[0]
	wantParams := []map[string]any{{"location": "query", "name": "page"}, {"location": "body", "name": "coupon_code"}}
	if first.URL != endpoints[0].URL || first.Method != "POST" || first.TaskID != 7 || first.IP != "10.0.0.5" || !reflect.DeepEqual(first.Params, wantParams) {
		t.Fatalf("upsert = %+v", first)
	}
	if store.scopes[0] != "7|endpoint||http://10.0.0.5:8080/api/coupon|10.0.0.5" {
		t.Fatalf("scope = %q", store.scopes[0])
	}

	// 다음 라운드: 올린 끝점은 다시 쓰지 않고, 실패한 끝점만 다시 시도한다.
	store.failURL = ""
	if !r.registerWorkflowEndpoints("7", 7, store, endpoints) {
		t.Fatal("registration retry must succeed")
	}
	if len(store.upserts) != 3 || store.upserts[2].URL != endpoints[1].URL || len(store.scopes) != 2 {
		t.Fatalf("second round upserts=%+v scopes=%v", store.upserts, store.scopes)
	}
	r.registerWorkflowEndpoints("7", 7, store, endpoints)
	if len(store.upserts) != 3 {
		t.Fatalf("registered endpoints must not be rewritten: %d", len(store.upserts))
	}
	// 뒤 라운드에 선택된 끝점이 늘면 기존 자산은 다시 쓰지 않고 새 끝점만 올린다.
	later := append(append([]diagnosisflow.CoverageEndpoint(nil), endpoints...), diagnosisflow.CoverageEndpoint{ID: "endpoint-c", Method: "GET", URL: "http://10.0.0.5:8080/api/later"})
	if !r.registerWorkflowEndpoints("7", 7, store, later) {
		t.Fatal("later selected endpoint must register")
	}
	if len(store.upserts) != 4 || store.upserts[3].URL != later[2].URL || len(store.scopes) != 3 {
		t.Fatalf("later selection upserts=%+v scopes=%v", store.upserts, store.scopes)
	}

	// 다른 작업은 따로 올리고, 도메인 대상은 IP 칸을 비운다.
	r.registerWorkflowEndpoints("8", 8, store, []diagnosisflow.CoverageEndpoint{{ID: "endpoint-a", Method: "GET", URL: "https://app.example.test/api"}})
	if len(store.upserts) != 5 || store.upserts[4].TaskID != 8 || store.upserts[4].IP != "" || store.upserts[4].Params != nil {
		t.Fatalf("other task upsert = %+v", store.upserts[4])
	}

	// 경로 틀 자산(작업 74)은 값 조각 이름을 path 위치로 먼저 싣는다.
	r.registerWorkflowEndpoints("8", 8, store, []diagnosisflow.CoverageEndpoint{{ID: "endpoint-t", Method: "PUT", URL: "https://app.example.test/api/users/{username}/email", PathParams: []string{"username"}, BodyKeys: []string{"email"}}})
	if want := []map[string]any{{"location": "path", "name": "username"}, {"location": "body", "name": "email"}}; len(store.upserts) != 6 || !reflect.DeepEqual(store.upserts[5].Params, want) {
		t.Fatalf("template upsert = %+v", store.upserts[len(store.upserts)-1])
	}

	// 작업 번호·저장소·끝점이 없으면 하지 않는다.
	if r.registerWorkflowEndpoints("9", 0, store, endpoints) || r.registerWorkflowEndpoints("9", 9, nil, endpoints) {
		t.Fatal("missing task number or store must withhold the planner round")
	}
	r.registerWorkflowEndpoints("9", 9, store, nil)
	var none *E2HTTPRuntime
	none.registerWorkflowEndpoints("9", 9, store, endpoints)
	if len(store.upserts) != 6 {
		t.Fatalf("no-op calls wrote %d upserts", len(store.upserts)-6)
	}
}

// 실제 PostgreSQL에서: 올린 끝점이 그 밖 유형 목표가 보는 작업 범위 endpoint 자산(TaskEndpointAssets)에 들어간다. 도메인
// 대상과 IP 주소 대상 모두다. Worker가 먼저 올린 같은 끝점은 한 자산으로 합쳐지고 그 출처(agent)가 남는다.
func TestRegisterWorkflowEndpointsJoinsCoverageInventoryPG(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("workflow coverage assets", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	suffix := time.Now().UnixNano()
	host := fmt.Sprintf("workflow-coverage-%d.example.test", suffix)
	ip := fmt.Sprintf("198.18.%d.%d", (suffix/250)%250, suffix%250+1)
	as := d.Assets()

	// Worker가 먼저 올린 끝점(출처 agent).
	workerURL := "https://" + host + "/api/orders"
	workerID, err := as.UpsertEndpoint(db.UpsertEndpointReq{URL: workerURL, Method: "GET", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := as.SetTaskAssetSource(task.ID, workerID, "agent", "Worker 의도에서 insert_assets로 등록했다", nil); err != nil {
		t.Fatal(err)
	}
	if err := as.AddAutoScope(task.ID, "endpoint", "", workerURL, ""); err != nil {
		t.Fatal(err)
	}
	before, _, err := as.TaskEndpointAssets(task.ID, 100)
	if err != nil || len(before) != 1 {
		t.Fatalf("worker-only inventory = %+v err=%v", before, err)
	}

	r := &E2HTTPRuntime{}
	r.registerWorkflowEndpoints(fmt.Sprint(task.ID), task.ID, as, []diagnosisflow.CoverageEndpoint{
		{ID: "endpoint-orders", Method: "GET", URL: workerURL},
		{ID: "endpoint-coupon", Method: "POST", URL: "https://" + host + "/api/coupon", BodyKeys: []string{"coupon_code"}},
		{ID: "endpoint-ip", Method: "GET", URL: "http://" + ip + ":8888/api/report"},
		{ID: "endpoint-template", Method: "GET", URL: "https://" + host + "/api/users/{username}", PathParams: []string{"username"}, QueryKeys: []string{"expand"}},
	})
	after, _, err := as.TaskEndpointAssets(task.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, e := range after {
		got[e.Method+" "+e.URL] = e.ID
	}
	for _, want := range []string{"GET " + workerURL, "POST https://" + host + "/api/coupon", "GET http://" + ip + ":8888/api/report", "GET https://" + host + "/api/users/%7Busername%7D"} {
		if got[want] == 0 {
			t.Fatalf("coverage inventory misses %q: %+v", want, after)
		}
	}
	// 시험 범위가 입력 있는 표면을 가리도록 자산 params의 위치·이름이 그대로 읽힌다(작업 74).
	for _, e := range after {
		var want []db.EndpointAssetParam
		switch e.Method + " " + e.URL {
		case "POST https://" + host + "/api/coupon":
			want = []db.EndpointAssetParam{{Location: "body", Name: "coupon_code"}}
		case "GET https://" + host + "/api/users/%7Busername%7D": // 자산 URL은 틀 괄호를 이스케이프해 저장한다
			want = []db.EndpointAssetParam{{Location: "path", Name: "username"}, {Location: "query", Name: "expand"}}
		}
		if !reflect.DeepEqual(e.Params, want) {
			t.Fatalf("params of %s %s = %+v, want %+v", e.Method, e.URL, e.Params, want)
		}
	}
	if len(after) != 4 || got["GET "+workerURL] != workerID {
		t.Fatalf("same endpoint must stay one asset: %+v", after)
	}
	var source string
	if err := d.QueryRow("SELECT source FROM task_asset_links WHERE task_id=$1 AND asset_id=$2", task.ID, workerID).Scan(&source); err != nil || source != "agent" {
		t.Fatalf("worker provenance = %q err=%v", source, err)
	}
}

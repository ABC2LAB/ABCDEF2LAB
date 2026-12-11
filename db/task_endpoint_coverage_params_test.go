package db

import (
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"
)

// 자산 params는 Worker insert_assets가 쓴 자유 모양일 수 있다. 객체가 아니거나 이름이 문자열이 아니거나 비면 그 항목만 빼고, 위치는
// 소문자로 읽는다. 배열 자체가 깨졌으면 오류다(작업 74).
func TestEndpointAssetParamsSkipsMalformedItems(t *testing.T) {
	got, err := endpointAssetParams(`["x", 5, null, {"name": 7}, {"name": "  "}, {"location": "query"}, {"name": "id", "location": " PATH "}, {"name": "q"}, {"name": "title", "location": "body", "type": "string"}]`)
	want := []EndpointAssetParam{{Location: "path", Name: "id"}, {Location: "", Name: "q"}, {Location: "body", Name: "title"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("params = %+v err=%v, want %+v", got, err, want)
	}
	if got, err := endpointAssetParams(`[]`); err != nil || got != nil {
		t.Fatalf("empty params = %+v err=%v", got, err)
	}
	if _, err := endpointAssetParams(`{"name":"id"}`); err == nil {
		t.Fatal("a broken params array must be an error")
	}
}

// 실제 PostgreSQL에서: TaskEndpointAssets가 자산 params(JSONB 배열)의 위치·이름을 읽고, 모양이 다른 항목은 그 항목만 뺀다.
func TestTaskEndpointAssetsReadsParamsPG(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	t.Cleanup(func() { d.Close() })
	task, err := d.CreateTask("endpoint params", "synthetic", nil, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteTask(task.ID); err != nil {
			t.Error("fixture cleanup failed")
		}
	})
	as := d.Assets()
	host := fmt.Sprintf("endpoint-params-%d.example.test", time.Now().UnixNano())
	withParams := "https://" + host + "/api/users/%7Busername%7D"
	plain := "https://" + host + "/api/me"
	id, err := as.UpsertEndpoint(UpsertEndpointReq{URL: withParams, Method: "get", TaskID: task.ID, Params: []map[string]any{
		{"location": "path", "name": "username"}, {"location": "QUERY", "name": "expand"}, {"name": 3}, {"location": "body"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := as.UpsertEndpoint(UpsertEndpointReq{URL: plain, Method: "GET", TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	// 객체가 아닌 항목도 그 항목만 뺀다.
	if _, err := d.Exec(`UPDATE assets SET params = params || ARRAY['"loose"'::jsonb] WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{withParams, plain} {
		if err := as.AddAutoScope(task.ID, "endpoint", "", u, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := as.TaskEndpointAssets(task.ID, 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("endpoint assets = %+v err=%v", got, err)
	}
	for _, e := range got {
		var want []EndpointAssetParam
		if e.URL == withParams {
			want = []EndpointAssetParam{{Location: "path", Name: "username"}, {Location: "query", Name: "expand"}}
		}
		if e.Method != "GET" || !reflect.DeepEqual(e.Params, want) {
			t.Fatalf("asset %s %s params = %+v, want %+v", e.Method, e.URL, e.Params, want)
		}
	}
}

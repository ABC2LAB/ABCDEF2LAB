//go:build linux

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"golang.org/x/crypto/bcrypt"
)

// 끝난 회차의 에이전트 활동: 저장 보고서 서버가 그 작업의 저장된 활동 목록만 읽어 준다(계약 public-activity §끝난 회차).
// 실제 설치 인증 · 보고서 전용 DB 역할로 본다. 다른 작업 · 다른 질의 · 이력 · 스트림 · 상세 · 쓰기는 열지 않는다.
func TestSavedActivityReportHandlerOwnedPostgres(t *testing.T) {
	f := newControlledLocalDatabaseFixture(t)
	store := &db.DB{DB: f.Installer}
	if err := CheckFirstDiagnosisReportDatabase(t.Context(), f.Runtime); err != nil {
		t.Fatal("보고서 전용 역할이 거부됨", err)
	}
	task, err := store.CreateTask("saved activity", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateTask("other saved activity", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	const jwtMaterial = "synthetic-saved-activity-key-material"
	exploration := store.Exploration(task.ExplorationID)
	intent, err := exploration.AddIntent(map[string]any{"summary": "합성 의도"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := exploration.AppendActivity(db.Activity{Worker: "planner", Kind: "round", Summary: "계획 1회차"})
	if err != nil {
		t.Fatal(err)
	}
	toolID, err := exploration.AppendActivity(db.Activity{NodeID: &intent, Worker: "work#1", Kind: "tool_use", Tool: "E2HTTP",
		Summary: `E2HTTP {"method":"GET","path":"/api/orders/1012"}`, Detail: "저장된 합성 도구 인자 원문"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exploration.AppendActivity(db.Activity{NodeID: &intent, Worker: "work#1", Kind: "thinking", Summary: "저장된 합성 추론"}); err != nil {
		t.Fatal(err)
	}
	protectedID, err := exploration.AppendActivity(db.Activity{Worker: "planner", Kind: "text", Summary: "본 값 " + jwtMaterial})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Exploration(other.ExplorationID).AppendActivity(db.Activity{Worker: "planner", Kind: "text", Summary: "다른 작업의 합성 활동"}); err != nil {
		t.Fatal(err)
	}
	password := "synthetic-saved-activity-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil || store.SetSetting(authPassKey, string(hash)) != nil {
		t.Fatal("인증 준비 실패")
	}
	keyDir, dataDir := t.TempDir(), t.TempDir()
	if os.Chmod(keyDir, 0700) != nil || os.Chmod(dataDir, 0700) != nil {
		t.Fatal("비공개 디렉터리 준비 실패")
	}
	if err := os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte(jwtMaterial), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := NewFirstDiagnosisReportHandler(t.Context(), f.Runtime, keyDir, dataDir, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var token string
	request := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	base := fmt.Sprintf("/api/exploration/activity?task=%d", task.ID)
	if w := request("GET", base); w.Code != http.StatusUnauthorized {
		t.Fatalf("인증 없는 조회=%d", w.Code)
	}
	login := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(fmt.Sprintf(`{"username":"ABC2LAB","password":%q}`, password)))
	login.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, login)
	var session struct {
		Token string `json:"token"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("보고서 로그인 실패")
	}
	token = session.Token
	type row struct {
		Seq       int64  `json:"seq"`
		Worker    string `json:"worker"`
		IntentID  string `json:"intent_id"`
		Kind      string `json:"kind"`
		Tool      string `json:"tool"`
		Summary   string `json:"summary"`
		Protected bool   `json:"protected"`
	}
	read := func(path string) ([]row, int64) {
		t.Helper()
		w := request("GET", path)
		var page struct {
			Items  []row `json:"items"`
			Cursor int64 `json:"cursor"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "저장된 합성 도구 인자 원문") || strings.Contains(w.Body.String(), "다른 작업의 합성 활동") {
			t.Fatalf("%s: 상세 원문 또는 다른 작업의 활동이 실림", path)
		}
		return page.Items, page.Cursor
	}
	// 순번 오름차순, 내부 추론 행은 없고, 요약에 이 서버의 보호 값이 걸린 줄에만 표시
	items, cursor := read(base + "&limit=500")
	if len(items) != 3 || items[0].Seq != firstID || items[0].Kind != "round" || items[0].Protected ||
		items[1].Seq != toolID || items[1].Worker != "work#1" || items[1].IntentID != fmt.Sprint(intent) || items[1].Tool != "E2HTTP" ||
		items[1].Summary != `E2HTTP {"method":"GET","path":"/api/orders/1012"}` || items[1].Protected ||
		items[2].Seq != protectedID || !items[2].Protected || cursor != protectedID {
		t.Fatalf("저장 활동 모양이 다름: %+v cursor=%d", items, cursor)
	}
	// since 뒤만, limit 만큼만(커서는 받은 마지막 줄)
	if items, cursor := read(fmt.Sprintf("%s&since=%d", base, firstID)); len(items) != 2 || items[0].Seq != toolID || cursor != protectedID {
		t.Fatalf("since 뒤 조회가 다름: %+v cursor=%d", items, cursor)
	}
	if items, cursor := read(base + "&limit=1"); len(items) != 1 || items[0].Seq != firstID || cursor != firstID {
		t.Fatalf("limit 조회가 다름: %+v cursor=%d", items, cursor)
	}
	if items, cursor := read(fmt.Sprintf("%s&since=%d", base, protectedID)); len(items) != 0 || cursor != protectedID {
		t.Fatalf("끝 뒤 조회가 다름: %+v cursor=%d", items, cursor)
	}
	// 제품 중계는 이 응답의 줄에 실행 중과 같은 투영(publicActivity)을 쓴다: 도구 줄은 종류 · 도구 이름 · 요약,
	// 보호 값이 걸린 줄은 요약 없이, 상세 칸은 늘 빈 값
	var rawPage struct {
		Items []json.RawMessage `json:"items"`
	}
	if w := request("GET", base); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rawPage) != nil || len(rawPage.Items) != 3 {
		t.Fatalf("중계 투영용 조회=%d", w.Code)
	}
	tool, ok := publicActivity(rawPage.Items[1])
	if !ok || tool["kind"] != "tool_use" || tool["tool"] != "E2HTTP" || tool["worker"] != "work#1" ||
		tool["summary"] != `E2HTTP {"method":"GET","path":"/api/orders/1012"}` || tool["detail"] != "" || tool["summary_withheld"] != nil {
		t.Fatalf("저장 도구 줄의 공개 모양이 다름: %+v", tool)
	}
	held, ok := publicActivity(rawPage.Items[2])
	if !ok || held["summary_withheld"] != true || strings.Contains(fmt.Sprint(held), jwtMaterial) {
		t.Fatalf("보호 값이 걸린 저장 줄의 공개 모양이 다름: %+v", held)
	}
	// 다른 작업 · 받지 않는 질의 · 이력 · 스트림 · 상세 · 쓰기는 열지 않는다
	for _, tc := range []struct{ method, path string }{
		{"GET", fmt.Sprintf("/api/exploration/activity?task=%d", other.ID)},
		{"GET", "/api/exploration/activity"},
		{"GET", base + "&intent=1"},
		{"GET", base + "&session=plan"},
		{"GET", base + "&since=01"},
		{"GET", base + "&limit=-1"},
		{"GET", fmt.Sprintf("%s&task=%d", base, other.ID)},
		{"GET", fmt.Sprintf("/api/exploration/activity/history?task=%d", task.ID)},
		{"GET", fmt.Sprintf("/api/exploration/activity/stream?task=%d", task.ID)},
		{"GET", fmt.Sprintf("/api/exploration/activity/%d?task=%d", toolID, task.ID)},
		{"POST", base},
		{"DELETE", base},
	} {
		if w := request(tc.method, tc.path); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s: 열려 있음(%d)", tc.method, tc.path, w.Code)
		}
	}
}

//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// 설치 입력 llm_records는 enabled 한 칸짜리 선택 블록이다. 없거나 맞는 블록은 입력 검사를 지나고(보호 디렉터리 준비 1까지),
// 모르는 칸(wire_capture는 PR-2 전까지 없음)·null·잘못된 형은 설치 부작용 전에 거부한다(2).
func TestProductInstallLLMRecordsBlock(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("installer deliberately rejects root")
	}
	for _, tc := range []struct {
		block any
		want  int
	}{
		{map[string]any{"enabled": true}, 1}, {map[string]any{"enabled": false}, 1},
		{map[string]any{"enabled": true, "wire_capture": true}, 2}, {nil, 2}, {map[string]any{"enabled": "yes"}, 2}, {true, 2},
	} {
		root := t.TempDir()
		if os.Chmod(root, 0700) != nil {
			t.Fatal("fixture permissions")
		}
		c := map[string]any{"format": "abc2lab.product-install/v2", "database_host": "192.0.2.10", "database_name": "abc2lab", "admin_password": "synthetic-only-install-password", "valid_for_hours": 24, "max_runs": 1, "local_model": map[string]any{"model": "owned-synthetic", "base_url": "http://192.0.2.30:8080/v1", "addresses": []string{"192.0.2.30"}, "context_window_k": 128, "max_tokens": 2048}, "target_policy": map[string]any{"workflow": testInstallWorkflow(t)}, "llm_records": tc.block}
		raw, _ := json.Marshal(c)
		input := filepath.Join(root, "input.json")
		if os.WriteFile(input, raw, 0600) != nil {
			t.Fatal("private fixture")
		}
		var stdout, stderr bytes.Buffer
		if code := runProductInstall(t.Context(), []string{"-input", input, "-root", root}, &stdout, &stderr); code != tc.want {
			t.Fatalf("llm_records=%v: install code %d want %d", tc.block, code, tc.want)
		}
	}
}

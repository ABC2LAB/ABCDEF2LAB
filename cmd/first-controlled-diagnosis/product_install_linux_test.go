//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// testInstallWorkflow는 설치 입력의 탐색 흐름 칸이다. 값은 제품 기본값 정본(deploy/product/workflow-defaults.json)에서 읽는다.
// 새 설치는 탐색 흐름이 있어야 입력 검사를 지난다(productInstallFlowFixed).
func testInstallWorkflow(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "product", "workflow-defaults.json"))
	if err != nil {
		t.Fatal("workflow defaults", err)
	}
	var flow map[string]any
	if err := json.Unmarshal(raw, &flow); err != nil {
		t.Fatal("workflow defaults", err)
	}
	return flow
}

func TestProductInstallRejectsUnapprovedInputBeforeSideEffects(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("installer deliberately rejects root")
	}
	flow := testInstallWorkflow(t)
	for _, change := range []map[string]any{
		{"format": "unknown"}, {"admin_password": "short"}, {"nonmutating_scope_acknowledged": false},
		{"target_origin": "http://juice.test:9443"}, {"target_origin": "https://u:p@juice.test:9443"},
		{"target_origin": "https://juice.test:9443?x=1"}, {"target_ip": "127.0.0.1", "allow_private_target": false},
		{"path_prefixes": []string{"/%2e"}}, {"target_policy": map[string]any{"allowed_ports": []int{0}, "workflow": flow}}, {"target_policy": map[string]any{"private_cidrs": []string{"0.0.0.0/0"}, "workflow": flow}}, {"valid_for_hours": 8761}, {"max_runs": 100001}, {"valid_for_hours": -1}, {"max_runs": -1}, {"unexpected": true},
		{"runtime_limits": map[string]any{"workflow": map[string]any{"run_seconds": 3601}}}, {"runtime_limits": map[string]any{"workflow": map[string]any{"run_seconds": 0}}}, {"runtime_limits": map[string]any{"workflow": map[string]any{"model_concurrency": 2}}}, {"runtime_limits": map[string]any{"workflow": map[string]any{"planner_turns_per_plan": 0}}}, {"runtime_limits": map[string]any{"workflow": map[string]any{"planner_seconds_per_plan": 3601}}}, {"runtime_limits": map[string]any{"workflow": map[string]any{"status_read_retries": 201}}},
		// 고정 흐름(사용자 결정 2026-12-07): 탐색 흐름 없는 대상 정책과, 탐색 흐름 없는 설치에만 쓰이던 제품 모드 실행 상한은 받지 않는다.
		{"target_policy": map[string]any{}}, {"target_policy": map[string]any{"max_requests": 64}}, {"runtime_limits": map[string]any{"product": map[string]any{"worker_turns": 12}}}, {"runtime_limits": map[string]any{"product": nil}},
	} {
		root := t.TempDir()
		if os.Chmod(root, 0700) != nil {
			t.Fatal("fixture permissions")
		}
		c := map[string]any{"format": "abc2lab.product-install/v2", "database_host": "192.0.2.10", "database_name": "abc2lab", "admin_password": "synthetic-only-install-password", "valid_for_hours": 24, "max_runs": 1, "local_model": map[string]any{"model": "owned-synthetic", "base_url": "http://192.0.2.30:8080/v1", "addresses": []string{"192.0.2.30"}, "context_window_k": 128, "max_tokens": 2048}, "target_policy": map[string]any{"workflow": flow}}
		input := filepath.Join(root, "input.json")
		valid, _ := json.Marshal(c)
		if os.WriteFile(input, valid, 0600) != nil {
			t.Fatal("private fixture")
		}
		var baselineOut, baselineErr bytes.Buffer
		// The valid baseline reaches missing private-directory setup (1), rather
		// than another input guard (2), before any DB or persistent state exists.
		if runProductInstall(t.Context(), []string{"-input", input, "-root", root}, &baselineOut, &baselineErr) != 1 {
			t.Fatal("invalid baseline hides input guard removal")
		}
		for k, v := range change {
			c[k] = v
		}
		raw, _ := json.Marshal(c)
		if os.WriteFile(input, raw, 0600) != nil {
			t.Fatal("private fixture")
		}
		var stdout, stderr bytes.Buffer
		if code := runProductInstall(t.Context(), []string{"-input", input, "-root", root}, &stdout, &stderr); code != 2 {
			t.Fatal("unapproved install input accepted", change, code)
		}
		if _, e := os.Stat(filepath.Join(root, "config", ".installing")); !os.IsNotExist(e) {
			t.Fatal("rejected install created persistent state")
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatal("rejected input leaked details")
		}
	}
}

func TestProductPrivateWriteNeverOverwrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "authority")
	if productWrite(p, []byte("original")) != nil || productWrite(p, []byte("replacement")) == nil {
		t.Fatal("protected write did not enforce exclusive creation")
	}
	raw, e := os.ReadFile(p)
	info, se := os.Stat(p)
	if e != nil || se != nil || string(raw) != "original" || info.Mode().Perm() != 0600 {
		t.Fatal("protected material changed")
	}
}

func TestProductPreflightRejectsCallerCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if runProductPreflight(t.Context(), []string{"-command", "curl https://unapproved.invalid"}, &stdout, &stderr) != 2 || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatal("preflight accepted caller-selected execution")
	}
}

func TestProductPinWriteFailureRemainsLatched(t *testing.T) {
	for _, failed := range []string{"ca.pem", "ca-key.pem", "audit-key", "upstream.pem"} {
		t.Run(failed, func(t *testing.T) {
			root := t.TempDir()
			if os.Mkdir(filepath.Join(root, failed), 0700) != nil {
				t.Fatal("fixture")
			}
			pins := productPinWriter{dir: root}
			for _, name := range []string{"ca.pem", "ca-key.pem", "audit-key", "upstream.pem"} {
				pins.write(name, []byte("synthetic-only"))
			}
			if pins.err == nil {
				t.Fatal("write failure lost")
			}
			pins.write("after-failure", []byte("must not persist"))
			if _, err := os.Stat(filepath.Join(root, "after-failure")); !os.IsNotExist(err) {
				t.Fatal("continued after failed pin")
			}
		})
	}
	root := t.TempDir()
	pins := productPinWriter{dir: root}
	pin := pins.write("ca.pem", []byte("synthetic-only"))
	if pins.err != nil || pin.SHA256 != urlSHA([]byte("synthetic-only")) {
		t.Fatal("valid write failed")
	}
}

func TestProductAPIProjectionPublishesOnlyAllowlistedInputs(t *testing.T) {
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil {
		t.Fatal("fixture")
	}
	files := map[string][]byte{"config/api.dsn": []byte("synthetic-api-only"), "keys/jwt.key": []byte("synthetic-jwt")}
	if productPublishAPIProjection(root, files) != nil || productPublishAPIProjection(root, files) != nil {
		t.Fatal("publish/restart")
	}
	for _, name := range []string{"runtime.dsn", "ca-key.pem", "audit-key"} {
		if _, err := os.Stat(filepath.Join(root, "api", "config", name)); !os.IsNotExist(err) {
			t.Fatal("execution secret projected")
		}
	}
	if os.WriteFile(filepath.Join(root, "api", "config", "api.dsn"), []byte("changed"), 0600) != nil {
		t.Fatal("fixture")
	}
	if productPublishAPIProjection(root, files) == nil {
		t.Fatal("changed projection overwritten")
	}
}

func TestProductAPIProjectionCopiesBoundInstallationWithoutExecutionSecrets(t *testing.T) {
	f := newURLNegativeFixture(t)
	root := filepath.Dir(f.path)
	config := filepath.Join(root, "config")
	if os.Mkdir(config, 0700) != nil {
		t.Fatal("fixture")
	}
	f.path = filepath.Join(config, "installation.json")
	f.config.APILaunch.File = filepath.Join(config, "api-launch.json")
	f.config.Profiles[0].Launch.File = filepath.Join(config, "local_only-launch.json")
	f.write()
	for _, name := range []string{"config/api.dsn", "config/model-writer.dsn", "keys/jwt.key", "config/runtime.dsn", "config/ca-key.pem", "config/audit-key"} {
		if productWrite(filepath.Join(root, name), []byte("owned-synthetic-"+name)) != nil {
			t.Fatal("fixture", name)
		}
	}
	if productPrepareAPIProjection(root) != nil || productPrepareAPIProjection(root) != nil {
		t.Fatal("bound projection/restart failed")
	}
	for _, name := range []string{"config/installation.json", "config/api-launch.json", "config/local_only-launch.json", "config/api.dsn", "config/model-writer.dsn", "keys/jwt.key"} {
		source, _ := os.ReadFile(filepath.Join(root, name))
		copy, err := readPrivateFile(filepath.Join(root, "api", name), 256<<10)
		if err != nil || !bytes.Equal(source, copy) {
			t.Fatal("bound input missing", name)
		}
	}
	for _, name := range []string{"runtime.dsn", "ca-key.pem", "audit-key"} {
		if _, err := os.Stat(filepath.Join(root, "api", "config", name)); !os.IsNotExist(err) {
			t.Fatal("execution secret projected")
		}
	}
	if os.WriteFile(f.config.Profiles[0].Launch.File, []byte("changed"), 0600) != nil {
		t.Fatal("fixture")
	}
	if productPrepareAPIProjection(root) == nil {
		t.Fatal("unbound model launch projected")
	}
	f.assertNoConnections()
}

// 설치 수명·위임 실행 횟수는 생략하면 기본값(30일·100회)이고, 생략한 입력도 입력 검사를 통과한다(2026-11-23 사용자 결정).
func TestProductInstallDefaultsWhenOmitted(t *testing.T) {
	c := productInstallInput{}
	productInstallDefaults(&c, true, true)
	if c.ValidForHours != 720 || c.MaxRuns != 100 {
		t.Fatalf("기본값: %d시간 %d회", c.ValidForHours, c.MaxRuns)
	}
	set := productInstallInput{ValidForHours: 24, MaxRuns: 0}
	productInstallDefaults(&set, false, false)
	if set.ValidForHours != 24 || set.MaxRuns != 0 {
		t.Fatal("적은 값을 기본값으로 덮어씀(0은 입력 검사가 거부해야 함)")
	}
	if os.Geteuid() == 0 {
		t.Skip("installer deliberately rejects root")
	}
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil {
		t.Fatal("fixture permissions")
	}
	raw, _ := json.Marshal(map[string]any{"format": "abc2lab.product-install/v2", "database_host": "192.0.2.10", "database_name": "abc2lab", "admin_password": "synthetic-only-install-password", "local_model": map[string]any{"model": "owned-synthetic", "base_url": "http://192.0.2.30:8080/v1", "addresses": []string{"192.0.2.30"}, "context_window_k": 128, "max_tokens": 2048}, "target_policy": map[string]any{"workflow": testInstallWorkflow(t)}})
	input := filepath.Join(root, "input.json")
	if os.WriteFile(input, raw, 0600) != nil {
		t.Fatal("private fixture")
	}
	var stdout, stderr bytes.Buffer
	// 입력 검사를 지나 보호 디렉터리 준비(1)까지 간다. 입력 검사에 걸리면 2다.
	if code := runProductInstall(t.Context(), []string{"-input", input, "-root", root}, &stdout, &stderr); code != 1 {
		t.Fatalf("수명·횟수를 생략한 입력이 입력 검사에서 막힘: %d", code)
	}
}

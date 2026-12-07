package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/server"
)

const launchFormat = "abc2lab.first-diagnosis-launch/v1"

// urlStatusPollInterval은 URL 진단 실행 중 상태를 묻는 간격이다.
const urlStatusPollInterval = 100 * time.Millisecond

// urlMaxStatusReadRetries는 상태 조회 연속 실패를 다시 묻는 횟수의 상한이다(C10·C32). 새 숫자를 만들지 않고, 다시 묻는
// 시간(횟수 × 조회 간격)이 그 launch의 정리 시간 상한을 넘지 않게 한다. 그보다 긴 조회 장애는 잠깐의 실패가 아니다.
func urlMaxStatusReadRetries(shutdownTimeoutSeconds int) int {
	return int(time.Duration(shutdownTimeoutSeconds) * time.Second / urlStatusPollInterval)
}

const maxLaunchBytes = 64 << 10

type launchConfig struct {
	Format                 string `json:"format"`
	Mode                   string `json:"mode"`
	ListenAddr             string `json:"listen_addr"`
	DataDir                string `json:"data_dir"`
	KeyDir                 string `json:"key_dir"`
	SkillDir               string `json:"skill_dir"`
	LocalLLMManifestPath   string `json:"local_llm_manifest_path"`
	ModelExecutionMode     string `json:"model_execution_mode,omitempty"`
	OpenRouterManifestPath string `json:"openrouter_manifest_path,omitempty"`
	ModelProfileID         int64  `json:"model_profile_id"`
	ModelFormat            string `json:"model_format"`
	ModelBaseURL           string `json:"model_base_url"`
	ModelRef               string `json:"model_ref"`
	RuntimeDSNFile         string `json:"runtime_dsn_file"`
	// 제품 설치가 고정하는 독립 감사 Host 소켓. 기존 설치에서는 비어 v2 경로다.
	E2HostSocket           string `json:"e2_host_socket,omitempty"`
	ShutdownTimeoutSeconds int    `json:"shutdown_timeout_seconds"`
	// ModelConcurrency는 동시 모델 호출 수다(C32). 없거나 0이면 1이다.
	ModelConcurrency int `json:"model_concurrency,omitempty"`
	// PlannerTurnsPerPlan·PlannerSecondsPerPlan은 진단 Planner 한 번(Plan)의 턴·시간(초) 상한이다(C26·C32). 없거나
	// 0이면 agent 기본값이다. 일반 HTTP 실행만 쓴다.
	PlannerTurnsPerPlan   int   `json:"planner_turns_per_plan,omitempty"`
	PlannerSecondsPerPlan int64 `json:"planner_seconds_per_plan,omitempty"`
	// StatusReadRetries는 URL 진단 실행 상태 조회가 연속으로 실패해도 다시 묻는 횟수다(C10·C32). 없거나 0이면 지금처럼
	// 첫 실패에서 실행을 멈춘다. 다 써도 실패하면 실행 결과는 unknown(status_read_failed)이다.
	StatusReadRetries int               `json:"status_read_retries,omitempty"`
	Registered        *registeredLaunch `json:"registered_get,omitempty"`
	HTTP              *httpLaunch       `json:"general_http,omitempty"`
	// WebSearch는 진단 Planner·Worker의 원본 검색 도구 설정이다(루프 복원 결정안 §2-1). 외부 API(openrouter) 일반 HTTP
	// launch만 받는다. 키는 설치 보호 파일 pin으로만 싣는다.
	WebSearch *launchWebSearch `json:"web_search,omitempty"`
	// LLMRecords는 이 설치의 회차가 llm_records(모델 프롬프트·응답 기록)를 남기는지다(설치 입력 llm_records.enabled,
	// DLP 폐기 ⑥-2c). 없으면 꺼짐이고 모델 호출 경로는 기록 기능이 없던 때와 같다.
	LLMRecords bool `json:"llm_records,omitempty"`
}

// applyLLMRecords는 launch 설정의 기록 켬을 이 프로세스의 Manager에 싣는다. 꺼져 있으면 아무것도 하지 않는다.
func (c launchConfig) applyLLMRecords(m *server.Manager) {
	if c.LLMRecords {
		m.UseLLMRecords(true)
	}
}

type launchWebSearch struct {
	Backend   string `json:"backend"`
	KeyFile   string `json:"key_file,omitempty"`
	KeySHA256 string `json:"key_sha256,omitempty"`
}

// maxWebSearchKeyBytes는 검색 키 파일 상한이다(Brave·Tavily 키는 수십 바이트).
const maxWebSearchKeyBytes = 4096

func (w *launchWebSearch) valid() bool {
	if w == nil {
		return true
	}
	switch w.Backend {
	case "ddgs":
		return w.KeyFile == "" && w.KeySHA256 == ""
	case "brave-free", "tavily":
		return filepath.IsAbs(w.KeyFile) && filepath.Clean(w.KeyFile) == w.KeyFile && plainText(w.KeyFile, maxPathBytes) && validSHA256Hex(w.KeySHA256)
	}
	return false
}

// webSearch는 launch의 검색 설정을 읽는다. 키는 pin(SHA-256)이 맞을 때만 메모리로 읽고, 값은 어디에도 남기지 않는다.
func (c launchConfig) webSearch() (agent.E2HTTPWebSearch, error) {
	w := c.WebSearch
	if w == nil {
		return agent.E2HTTPWebSearch{}, nil
	}
	if !w.valid() {
		return agent.E2HTTPWebSearch{}, errPreparation
	}
	out := agent.E2HTTPWebSearch{Backend: w.Backend}
	if w.Backend == "ddgs" {
		return out, nil
	}
	raw, pin, err := urlReadPin(w.KeyFile, maxWebSearchKeyBytes, false)
	defer clear(raw)
	if err != nil || pin.digest != w.KeySHA256 {
		return agent.E2HTTPWebSearch{}, errPreparation
	}
	key := strings.TrimSpace(string(raw))
	if key == "" || !plainText(key, maxWebSearchKeyBytes) {
		return agent.E2HTTPWebSearch{}, errPreparation
	}
	if w.Backend == "brave-free" {
		out.BraveKey = key
	} else {
		out.TavilyKey = key
	}
	if !out.Valid() {
		return agent.E2HTTPWebSearch{}, errPreparation
	}
	return out, nil
}

// plannerLimits는 launch의 Plan당 상한이다. 음수·코드 상한 밖이면 false이고, 돌려준 값도 받는 쪽 검사(Valid)에서
// 거부되는 값이라 실수로 넘겨도 기본값으로 바뀌지 않는다.
func (c launchConfig) plannerLimits() (agent.E2HTTPPlannerLimits, bool) {
	if c.PlannerTurnsPerPlan < 0 || c.PlannerSecondsPerPlan < 0 || c.PlannerSecondsPerPlan > math.MaxInt64/int64(time.Second) {
		return agent.E2HTTPPlannerLimits{MaxTurns: -1}, false
	}
	limits := agent.E2HTTPPlannerLimits{MaxTurns: c.PlannerTurnsPerPlan, MaxDuration: time.Duration(c.PlannerSecondsPerPlan) * time.Second}
	return limits, limits.Valid()
}

type registeredLaunch struct {
	AuthorityDSNFile string `json:"authority_dsn_file"`
	HostBindingFile  string `json:"host_binding_file"`
	MetadataFile     string `json:"metadata_file"`
	SnapshotDir      string `json:"snapshot_dir"`
	StateDir         string `json:"state_dir"`
	RegistryFile     string `json:"registry_file"`
}
type httpLaunch struct {
	PolicyFile    string `json:"policy_file"`
	AuthorityFile string `json:"authority_file"`
	AuthorityRoot string `json:"authority_root"`
	// ExternalTestAccounts는 외부 API 모델 실행이 시험 계정 세션을 써도 된다는 그 실행의 동의다(초안 입력의 사전 공지·승인
	// 진술, C14 결정 4). 실행 준비가 결속에서 채우고, 서버는 이 값이 없으면 외부 API 실행의 인증 준비 정책을 거부한다.
	ExternalTestAccounts bool `json:"external_test_accounts,omitempty"`
}

type taskPreparation struct {
	Description    string `json:"description"`
	Goal           string `json:"goal"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func parseLaunchConfig(data []byte) (launchConfig, error) {
	var c launchConfig
	if len(data) == 0 || len(data) > maxLaunchBytes || !utf8.Valid(data) || decodeLaunchJSON(data, &c) != nil || c.Format != launchFormat || c.ModelProfileID <= 0 || c.ShutdownTimeoutSeconds < 1 || c.ShutdownTimeoutSeconds > server.MaxFirstDiagnosisShutdownSeconds {
		return launchConfig{}, errPreparation
	}
	if c.E2HostSocket != "" && (c.Mode != "general_http" || c.E2HostSocket != e2host.ProductSocketPath) {
		return launchConfig{}, errPreparation
	}
	paths := []string{c.DataDir, c.KeyDir, c.SkillDir, c.RuntimeDSNFile}
	switch c.ModelExecutionMode {
	case "", "local_only":
		if c.OpenRouterManifestPath != "" {
			return launchConfig{}, errPreparation
		}
		paths = append(paths, c.LocalLLMManifestPath)
	case "openrouter":
		if c.Mode != "general_http" || c.LocalLLMManifestPath != "" || c.ModelFormat != "openai" || c.ModelBaseURL != llmpolicy.OpenRouterBaseURL || !llmpolicy.OpenRouterModelAllowed(c.ModelRef) {
			return launchConfig{}, errPreparation
		}
		paths = append(paths, c.OpenRouterManifestPath)
	default:
		return launchConfig{}, errPreparation
	}
	if c.Mode == "registered_get" && c.Registered != nil && c.HTTP == nil {
		r := c.Registered
		paths = append(paths, r.AuthorityDSNFile, r.HostBindingFile, r.MetadataFile, r.SnapshotDir, r.StateDir)
		if r.RegistryFile == "" || r.RegistryFile == "." || r.RegistryFile == ".." || filepath.Base(r.RegistryFile) != r.RegistryFile || strings.ContainsAny(r.RegistryFile, "\\/\x00") {
			return launchConfig{}, errPreparation
		}
	} else if c.Mode == "general_http" && c.HTTP != nil && c.Registered == nil {
		paths = append(paths, c.HTTP.PolicyFile, c.HTTP.AuthorityFile, c.HTTP.AuthorityRoot)
	} else {
		return launchConfig{}, errPreparation
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || !plainText(path, maxPathBytes) {
			return launchConfig{}, errPreparation
		}
	}
	rel, err := filepath.Rel(c.DataDir, c.KeyDir)
	if err != nil || rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return launchConfig{}, errPreparation
	}
	host, port, err := net.SplitHostPort(c.ListenAddr)
	n, e := strconv.Atoi(port)
	ip := net.ParseIP(host)
	if err != nil || e != nil || n < 1 || n > 65535 || host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return launchConfig{}, errPreparation
	}
	if !plainText(c.ModelFormat, maxFormatBytes) || !plainText(c.ModelBaseURL, maxPathBytes) || !plainText(c.ModelRef, maxModelBytes) {
		return launchConfig{}, errPreparation
	}
	// Plan당 상한은 일반 HTTP 실행만 읽는다. 다른 모드에 주면 읽히지 않는 설정이라 거부한다.
	if _, ok := c.plannerLimits(); !ok || c.Mode != "general_http" && (c.PlannerTurnsPerPlan != 0 || c.PlannerSecondsPerPlan != 0) {
		return launchConfig{}, errPreparation
	}
	if c.StatusReadRetries < 0 || c.StatusReadRetries > urlMaxStatusReadRetries(c.ShutdownTimeoutSeconds) || c.Mode != "general_http" && c.StatusReadRetries != 0 {
		return launchConfig{}, errPreparation
	}
	// 검색은 검색 제공자로 나가므로 외부 API 일반 HTTP launch만 받는다(완전 로컬 모드는 외부 송신 전면 차단, 규칙 8).
	if c.WebSearch != nil && (!c.WebSearch.valid() || c.ModelExecutionMode != "openrouter" || c.Mode != "general_http") {
		return launchConfig{}, errPreparation
	}
	return c, nil
}

// 모든 계층에서 중복 키·null·알 수 없는 키·대소문자 별칭을 거부한다.
func decodeLaunchJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var read func() error
	read = func() error {
		token, err := d.Token()
		if err != nil {
			return err
		}
		if token == nil {
			return errPreparation
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return errPreparation
				}
				seen[name] = true
				if read() != nil {
					return errPreparation
				}
			}
		case '[':
			for d.More() {
				if read() != nil {
					return errPreparation
				}
			}
		default:
			return errPreparation
		}
		_, err = d.Token()
		return err
	}
	if read() != nil {
		return errPreparation
	}
	if _, err := d.Token(); err != io.EOF {
		return errPreparation
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return errPreparation
	}
	var a, b any
	if json.Unmarshal(data, &a) != nil {
		return errPreparation
	}
	out, err := json.Marshal(dst)
	if err != nil || json.Unmarshal(out, &b) != nil || !launchJSONKeys(a, b) {
		return errPreparation
	}
	return nil
}
func launchJSONKeys(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range x {
			other, found := y[key]
			if !found || !launchJSONKeys(value, other) {
				return false
			}
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !launchJSONKeys(x[i], y[i]) {
				return false
			}
		}
	}
	return true
}

package main

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/exploreboundary"
	"github.com/Autumn-27/artex/exploresandbox"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/server"
)

// productExplorationPolicy는 설치된 대상 정책 파일(SHA-256 고정)의 선택 블록이다. 설치 조직이 탐색 경계와 브라우저
// 샌드박스를 compose로 띄웠을 때만 넣는다. 없으면 지금처럼 탐색은 NOT_RUN(boundary_unavailable)이고 E② 정적
// 크롤을 쓴다. URL·모델 출력·환경 변수로는 켜지지 않는다.
type productExplorationPolicy struct {
	// ControlSocket은 탐색 경계 제어 소켓(엔진 uid만 접속)이다.
	ControlSocket string `json:"control_socket"`
	// DirectProxy는 경계의 직접 입구다. 서버의 정적 fetch가 쓴다.
	DirectProxy string `json:"direct_proxy"`
	// BoundaryCAFile·BoundaryCASHA256은 경계가 TLS를 가로챌 때 쓰는 CA 인증서(공개)와 그 고정값이다. 개인키는 경계 밖에 없다.
	BoundaryCAFile   string `json:"boundary_ca_file"`
	BoundaryCASHA256 string `json:"boundary_ca_sha256"`
	// MCPURL은 브라우저 샌드박스의 Playwright MCP(http, 연결마다 새 브라우저 문맥)다.
	MCPURL string `json:"mcp_url"`
	// MaxExternalRequests는 외부 통신 승인 모드에서 렌더링용 외부 자원 GET 상한이다. 0이면 외부 자원 없음.
	MaxExternalRequests uint64 `json:"max_external_requests,omitempty"`
	// DirectBash는 탐색 에이전트에 원본처럼 직접 Bash를 줄지다(C30). 설치 입력에서 비우면 켠다(원본 탐색 수준 복원):
	// 설치기가 보호 정책 파일에 늘 true/false를 적는다(withExplorationDefaults). 보호 정책에 이 칸이 없으면 그 정책은 이
	// 기본값 전에(#513, bool+omitempty라 false가 빠짐) 쓴 것이므로 끈 것으로 읽는다 — 업데이트가 이전 설치의 끄기를 켜지 않게.
	// 명령은 진단 Bash와 같은 격리 실행 안에서 돌고 나가는 길은 직접 입구 하나다(exploresandbox). 엔진 컨테이너가 진단 Bash
	// 샌드박스를 띄울 수 없으면 그 회차는 Bash 없이 탐색한다.
	DirectBash *bool `json:"direct_bash,omitempty"`
	// RequestSharePercent는 회차 대상 요청 수 N에서 E③ 확정 몫을 뗀 나머지 가운데 탐색이 쓸 수 있는 비율(1~100%)이다.
	// 진단은 N에서 탐색이 실제로 쓴 수를 뺀 나머지를 받으므로(P1-E), 탐색이 덜 쓰면 남은 몫은 진단이 쓴다. 탐색이 N을 다 써서
	// 진단이 굶지 않게 한다(2026-12-01 NodeGoat 실제 회차, 사용자 결정). 비우면 기본값(절반)이고, 이 칸이 없는 이전 설치도
	// 기본값으로 읽는다.
	RequestSharePercent uint64 `json:"request_share_percent,omitempty"`
}

const (
	explorationControlTimeout = 10 * time.Second
	explorationFetchTimeout   = 30 * time.Second
	explorationCloseTimeout   = 30 * time.Second
	explorationStatusInterval = time.Second
	// unix 소켓 경로(sun_path) 상한보다 짧게 둔다.
	maxExplorationSocketPath = 100
	maxExplorationExternal   = 4096
	// 탐색이 쓸 수 있는 회차 대상 요청 비율의 기본값·상한(%, request_share_percent).
	explorationRequestShareDefault = 50
	explorationRequestShareMax     = 100
	// 탐색 직접 Bash: 진단 Bash와 같은 helper, 명령 하나의 시간·정리 상한, 출력 캡처 상한(모델 입력은 바깥에서 가린다).
	explorationBashHelper  = "/app/e2-bash-sandbox"
	explorationBashTimeout = 2 * time.Minute
	explorationBashDrain   = 10 * time.Second
	explorationBashOutput  = 32 << 10
	// 탐색 직접 Bash 작업 공간에 둘 원본 api-recon skill(이미지의 /app/skills, docs/sandbox-data-decision.md §2-2).
	// 파일 하나의 읽기 상한은 작업 공간 상한보다 훨씬 작게 둔다.
	explorationSkillDir      = "/app/skills/api-recon"
	maxExplorationSkillBytes = 1 << 20
)

// explorationSkillFiles는 탐색 직접 Bash에 두는 api-recon 파일이다. 지시문과 표준 라이브러리만 쓰는 파이썬 스크립트만
// 넣고, 브라우저 런타임 수집(runtime_harvest.js·preload.js)과 node 의존 파일은 넣지 않는다(브라우저 도구가 대신한다).
var explorationSkillFiles = []string{"SKILL.md", "reference.md", "scripts/harvest_static.py", "scripts/extract_route_map.py", "scripts/spider_mpa.py", "scripts/build_perm_tree.py"}

var errExplorationPolicy = errors.New("exploration_policy_invalid")

func (p productExplorationPolicy) validate() error {
	if !filepath.IsAbs(p.ControlSocket) || filepath.Clean(p.ControlSocket) != p.ControlSocket || len(p.ControlSocket) > maxExplorationSocketPath ||
		!filepath.IsAbs(p.BoundaryCAFile) || filepath.Clean(p.BoundaryCAFile) != p.BoundaryCAFile || !validSHA256Hex(p.BoundaryCASHA256) ||
		p.MaxExternalRequests > maxExplorationExternal || p.RequestSharePercent > explorationRequestShareMax {
		return errExplorationPolicy
	}
	proxy, err := url.Parse(p.DirectProxy)
	if err != nil || proxy.Scheme != "http" || proxy.Hostname() == "" || proxy.Port() == "" || proxy.User != nil || proxy.Path != "" || proxy.RawQuery != "" || proxy.Fragment != "" {
		return errExplorationPolicy
	}
	mcp, err := url.Parse(p.MCPURL)
	if err != nil || mcp.Scheme != "http" || mcp.Hostname() == "" || mcp.Port() == "" || mcp.User != nil || mcp.RawQuery != "" || mcp.Fragment != "" ||
		mcp.Path != "" && mcp.Path != "/" && mcp.Path != "/mcp" {
		return errExplorationPolicy
	}
	return nil
}

// withExplorationDefaults는 설치 입력의 탐색 블록에서 비운 선택 칸을 기본값으로 채운다. 설치기가 보호 정책을 쓰기 전에
// 부른다. 보호 정책에는 늘 명시값이 남아, 읽는 쪽은 칸이 없으면 이전 형식으로 볼 수 있다.
func withExplorationDefaults(p productExplorationPolicy) productExplorationPolicy {
	if p.DirectBash == nil {
		on := true
		p.DirectBash = &on
	}
	p.RequestSharePercent = explorationRequestShare(p.RequestSharePercent)
	return p
}

// explorationRequestShare는 설치 칸의 탐색 비율이다. 비었으면(이전 설치 포함) 기본값이다.
func explorationRequestShare(percent uint64) uint64 {
	if percent == 0 {
		return explorationRequestShareDefault
	}
	return percent
}

func validSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// productExplorationHost는 실제 탐색 경계(제어 소켓·직접 입구)와 브라우저 샌드박스(MCP)를 서버 탐색 단계에 묶는다.
type productExplorationHost struct {
	control             exploreboundary.ControlClient
	proxy               *url.URL
	roots               *x509.CertPool
	mcpURL              string
	maxExternalRequests uint64
	// requestSharePercent는 탐색이 쓸 수 있는 회차 대상 요청 비율이다(request_share_percent, 기본값 채움).
	requestSharePercent uint64
	// 직접 Bash(정책이 끄지 않았을 때). caPEM은 경계 CA 사본, bashRoot는 호출 디렉터리를 둘 0700 디렉터리다(처음 쓸 때
	// 만든다. 호출 디렉터리는 호출이 끝날 때 지운다).
	directBash bool
	bashHelper string
	// bashRootParent는 호출 디렉터리 루트를 만들 곳이다(비면 시스템 임시 디렉터리).
	bashRootParent string
	caPEM          []byte
	bashOnce       sync.Once
	bashRoot       string
	bashErr        error
	// skillDir는 api-recon 파일을 읽을 곳이다(비면 explorationSkillDir). bashSeed는 처음 쓸 때 한 번 만든 작업 공간 tar다.
	skillDir string
	bashSeed []byte
	// mcpSessions는 열린 탐색 MCP 세션 기록이다(재시작 정리, product_exploration_cleanup.go). cleaned는 시작 정리를 끝냈는지다.
	mcpSessions *productMCPSessionStore
	cleanMu     sync.Mutex
	cleaned     bool
}

func newProductExplorationHost(p productExplorationPolicy, caPEM []byte) (*productExplorationHost, error) {
	if p.validate() != nil {
		return nil, errExplorationPolicy
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, errExplorationPolicy
	}
	proxy, _ := url.Parse(p.DirectProxy)
	return &productExplorationHost{control: exploreboundary.ControlClient{Path: p.ControlSocket, Timeout: explorationControlTimeout}, proxy: proxy, roots: roots,
		mcpURL: p.MCPURL, maxExternalRequests: p.MaxExternalRequests, requestSharePercent: explorationRequestShare(p.RequestSharePercent), directBash: p.DirectBash != nil && *p.DirectBash, bashHelper: explorationBashHelper,
		caPEM: append([]byte(nil), caPEM...)}, nil
}

// sessionBash는 회차 하나의 탐색 직접 Bash를 만든다. 정책이 끄면 nil이다. 만들 수 없으면(샌드박스 helper·디렉터리)
// 오류를 돌려주고 호출자는 Bash 없이 탐색한다.
func (h *productExplorationHost) sessionBash() (*exploresandbox.DirectBash, error) {
	if !h.directBash {
		return nil, nil
	}
	// helper를 쓸 수 없는 설치(샌드박스 미탑재)는 디렉터리를 만들지 않고 바로 Bash 없이 간다.
	if _, err := os.Stat(h.bashHelper); err != nil {
		return nil, err
	}
	h.bashOnce.Do(func() {
		// MkdirTemp는 0700으로 만든다(exploresandbox가 정확히 0700을 요구).
		h.bashRoot, h.bashErr = os.MkdirTemp(h.bashRootParent, "explore-bash-")
		var seedErr error
		if h.bashSeed, seedErr = explorationSkillSeed(h.skillDir); seedErr != nil {
			// skill 파일이 없어도 탐색은 Bash만으로 계속한다(지시문도 skill을 안내하지 않는다).
			log.Printf("탐색 직접 Bash: api-recon 파일을 작업 공간에 두지 못해 없이 진행합니다: %v", seedErr)
		}
	})
	if h.bashErr != nil {
		return nil, h.bashErr
	}
	return exploresandbox.New(exploresandbox.Config{Helper: h.bashHelper, RootDir: h.bashRoot, DirectProxy: h.proxy, CACert: h.caPEM,
		Timeout: explorationBashTimeout, DrainTimeout: explorationBashDrain, OutputLimit: explorationBashOutput, Seed: h.bashSeed,
		PersistWorkspace: true})
}

// explorationSkillSeed는 api-recon 파일을 읽어 작업 공간 tar(작업 공간 안 api-recon/ 아래)로 만든다. 파일 하나라도
// 없거나 일반 파일이 아니거나 상한을 넘으면 만들지 않는다.
func explorationSkillSeed(dir string) ([]byte, error) {
	if dir == "" {
		dir = explorationSkillDir
	}
	files := map[string][]byte{}
	for _, name := range explorationSkillFiles {
		data, err := readExplorationSkillFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		files["api-recon/"+name] = data
	}
	return exploresandbox.SeedFiles(files)
}

func readExplorationSkillFile(path string) ([]byte, error) {
	// 링크는 따라가지 않는다(이미지 밖 파일을 작업 공간에 옮기지 않게).
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil, errExplorationPolicy
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxExplorationSkillBytes+1))
	if err != nil || len(data) > maxExplorationSkillBytes {
		return nil, errExplorationPolicy
	}
	return data, nil
}

// exploreTargetOf는 승인된 대상 등록 기록을 경계가 판정에 쓰는 대상 값으로 바꾼다. 연결은 등록 때 고른 주소로만 하고
// https 대상은 SPKI 고정값을 붙인다(http 대상은 TLS가 없어 고정값도 없다, C22). 위험 단어는 진단 흐름과 같은 파괴 동작
// 단어, 제외 경로는 이 실행의 입력이다.
func exploreTargetOf(rec productTargetRecord, excluded []string) (exploreboundary.Target, error) {
	u, err := url.Parse(rec.Target.Origin)
	ip, ipErr := netip.ParseAddr(rec.SelectedIP)
	if err != nil || ipErr != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || rec.Target.Port <= 0 || rec.Target.Port > 65535 || !productTargetTLSValid(rec.Target) {
		return exploreboundary.Target{}, exploreboundary.ErrConfig
	}
	return exploreboundary.Target{Ref: rec.Target.ID, Revision: rec.Target.Revision, Scheme: u.Scheme, Host: u.Hostname(), Port: uint16(rec.Target.Port),
		PathPrefixes: append([]string(nil), rec.Target.PathPrefixes...), Methods: append([]string(nil), rec.Target.Methods...), ConnectIP: ip,
		SPKISHA256: rec.Target.TLSSPKISHA256, ExpiresAt: rec.Target.ExpiresAt, RiskyWords: diagnosisflow.DestructiveWords(),
		ExcludedPrefixes: append([]string(nil), excluded...)}, nil
}

// redactExplorationOutput은 탐색 도구 결과를 그대로 둔다(DLP 폐기, 절대규칙 2). 탐색 실행기가 가림 함수를 요구해서 둔다.
func redactExplorationOutput(out []byte) []byte { return out }

// productMCPLease는 compose가 띄운 브라우저 샌드박스의 MCP를 가리킨다. MCP는 연결마다 새 브라우저 문맥을 만들고
// (--isolated, CDP), 탐색 단계가 MCP 세션을 지우면 그 문맥이 닫힌다. 컨테이너 수명은 compose가 가진다.
type productMCPLease struct{ info server.ExplorationBrowserInfo }

func (l productMCPLease) Info() server.ExplorationBrowserInfo { return l.info }
func (l productMCPLease) Close(context.Context) error         { return nil }

// factory는 한 실행의 결속(대상 기록·원본 digest·제외 경로)으로 탐색 host를 조립한다. 실제 연결·송신은 탐색 단계가
// Boundary.Open·StartBrowser를 부를 때 시작한다. current는 대상 승인이 지금도 같은지 본다(철회·만료는 target_ended).
func (h *productExplorationHost) factory(rec productTargetRecord, current func(productTargetRecord) error, digest string, excluded []string, maxBytes int64, connection *productTargetConnection, login *exploreboundary.WireLogin) server.ExplorationPipelineFactory {
	// 검증한 IP·SPKI를 값으로 복사하여 다음 실행의 증거가 섞이지 않게 한다.
	var selected productTargetConnection
	if connection != nil {
		selected = *connection
	}
	return func(ctx context.Context, b exploration.Binding, w *agent.Worker) (server.ExplorationPipelineHost, error) {
		if b.TargetRef != rec.Target.ID || b.TargetRevision != rec.Target.Revision || w == nil || maxBytes <= 0 {
			return server.ExplorationPipelineHost{}, exploration.ErrBinding
		}
		// 이전 실행이 남긴 경계 세션을 닫기 전에는 새 탐색을 열지 않는다(재시작 정리).
		if ctx == nil || h.ensureClean(ctx) != nil {
			return server.ExplorationPipelineHost{}, exploration.ErrUnavailable
		}
		if connection == nil || selected.IP == "" || selected.jobID != b.JobID {
			return server.ExplorationPipelineHost{}, exploration.ErrBinding
		}
		networkTarget := productTargetCopy(rec)
		networkTarget.SelectedIP = selected.IP
		networkTarget.Target.TLSSPKISHA256 = selected.SPKI
		target, err := exploreTargetOf(networkTarget, excluded)
		if err != nil {
			return server.ExplorationPipelineHost{}, err
		}
		// 모델 직접 로그인(docs/contracts/model-login-attempts.md): 경계가 로그인 시도를 판정하고 탐색 쓰기 예외를 지킨다.
		// 판정 설정이 없으면 탐색을 열지 않는다(연속 실패 상한 없이 로그인 POST가 나가지 않게).
		if login == nil {
			return server.ExplorationPipelineHost{}, exploration.ErrBinding
		}
		boundary := exploreboundary.ControlBoundary{Client: h.control, SourceDigest: digest, Login: login, Target: func(_ context.Context, ref string, revision uint64) (exploreboundary.Target, error) {
			if ref != rec.Target.ID || revision != rec.Target.Revision {
				return exploreboundary.Target{}, exploreboundary.ErrTargetEnded
			}
			if err := current(rec); err != nil {
				if errors.Is(err, server.ErrFirstDiagnosisTargetEnded) {
					return exploreboundary.Target{}, exploreboundary.ErrTargetEnded
				}
				return exploreboundary.Target{}, exploreboundary.ErrUnavailable
			}
			return target, nil
		}}
		flow := diagnosisflow.ExplorationBinding{SessionRef: b.SessionRef, RunRef: b.RunRef, JobID: b.JobID, TaskID: b.TaskID, TargetRef: b.TargetRef, TargetRevision: b.TargetRevision, SourceDigest: digest}
		reader := exploreboundary.ControlReader{Client: h.control, Binding: b, Flow: flow}
		fetch := exploreboundary.DirectFetch{Proxy: h.proxy, Roots: h.roots, Timeout: explorationFetchTimeout, MaxBytes: maxBytes, Status: reader.Status}
		browser := server.ExplorationBrowserInfo{Binding: b, PackageVersion: exploration.MCPPackageVersion,
			MCP: db.MCPServer{Name: exploration.MCPServerName, Transport: "http", URL: h.mcpURL, Enabled: true}}
		session := server.ExplorationSessionOptions{Boundary: boundary,
			StartBrowser: func(_ context.Context, got exploration.Binding) (server.ExplorationBrowserLease, error) {
				if got != b {
					return nil, exploration.ErrBinding
				}
				return productMCPLease{info: browser}, nil
			},
			// 도구 결과(MCP 결과·오류)는 가리지 않고 모델 입력·활동 기록으로 간다. 모델 입력에는 대상 응답·시험 계정 자격·
			// 대상이 발급한 세션 값을 넣을 수 있고, 제품 기록도 이를 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기). 탐색
			// 모델이 직접 로그인하므로 로그인 응답의 토큰·쿠키를 읽어야 한다. 탐색에는 우리 제어 비밀이 없다.
			Redact:       redactExplorationOutput,
			CloseTimeout: explorationCloseTimeout, StatusInterval: explorationStatusInterval}
		// 직접 Bash를 만들 수 없으면 그 회차는 Bash 없이 탐색한다(브라우저·정적 fetch는 그대로). 사유는 서버 로그에 남긴다.
		if shell, err := h.sessionBash(); err != nil {
			exploration.ReportFailure("host_capabilities", err)
		} else {
			session.DirectBash = shell
		}
		return server.ExplorationPipelineHost{Session: session, Reader: reader, Fetch: fetch.Fetch, Sequences: reader.Sequences, CapCloseSequences: reader.CapCloseSequences}, nil
	}
}

// accountCoverage는 탐색 경계의 계정별 범위 집계를 읽는다(계약 multi-account-authorization §3).
func (h *productExplorationHost) accountCoverage(ctx context.Context, b exploration.Binding) (exploreboundary.AccountCoverageReport, error) {
	if h == nil {
		return exploreboundary.AccountCoverageReport{}, exploration.ErrUnavailable
	}
	return exploreboundary.ControlReader{Client: h.control, Binding: b}.AccountCoverage(ctx)
}

// loginAttempts는 이 결속 탐색 세션의 로그인 시도 행을 경계에서 읽는다(세션을 닫은 뒤에도 다음 세션 전까지).
func (h *productExplorationHost) loginAttempts(ctx context.Context, b exploration.Binding) ([]loginattempt.Row, uint64, error) {
	if h == nil {
		return nil, 0, exploration.ErrUnavailable
	}
	return exploreboundary.ControlReader{Client: h.control, Binding: b}.LoginAttempts(ctx)
}

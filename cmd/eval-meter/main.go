// Command eval-meter is the runner-side front for one evaluation run. It runs
// as one of these roles:
//
//   - engine: forwards each request it receives to the target unchanged and
//     counts it, so the runner can seal new sends and show that in-flight
//     requests through this front reached zero before the post snapshot. It
//     can only account for requests that reach it; network isolation and the
//     probe are what show the engine had no other path to the target.
//   - observer: forwards only the single registered scoreboard GET and rejects
//     everything else, logging each decision.
//   - probe: reports which network paths are reachable from inside the engine
//     container's namespace; the runner, not the probe, owns the expectations.
//   - llm-gateway: the engine's only route to its LLM. api pins the serving
//     provider on every request and holds the API key; local forwards as is.
//   - api-front: publishes the engine API on the host loopback, because a
//     container on internal networks only cannot publish a port itself.
//   - e2-stub: a pass-through fixture in the improved engine's E② slot. It admits
//     every request and issues an attempt ID; it proves wiring, never control.
//
// It never logs paths, queries, headers or bodies, except that the engine role
// started with -path-log writes masked path patterns for the browser acceptance
// test; official runs do not set it. It never receives the runner
// signing key and never needs the Docker socket. Only the llm-gateway role may
// see the LLM API key; every other role refuses to start if it is present.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const usage = "Usage: eval-meter -role engine|observer -listen ADDR -upstream http://HOST:PORT -log-dir PRIVATE_DIR [-allow-path /PATH]\n" +
	"                  [engine: -drain-grace DURATION -request-cap N -explore-listen ADDR -path-log -path-key-file PRIVATE_FILE]\n" +
	"       eval-meter -role llm-gateway -backend api|local -listen ADDR -upstream ORIGIN -allow-path /PATH -log-dir PRIVATE_DIR\n" +
	"                  [api: -provider SLUG -generation-path /PATH -verify-attempts N -verify-interval DURATION, key in " + llmKeyEnv + "]\n" +
	"       eval-meter -role generation-verify -upstream https://ORIGIN -provider SLUG -generation-path /PATH -verify-attempts N\n" +
	"                  -verify-interval DURATION -log-dir PRIVATE_DIR [-sampling JSON] < PRODUCT_CALL_RECORDS  (key in " + llmKeyEnv + ")\n" +
	"       eval-meter -role api-front -listen ADDR -upstream http://ENGINE:PORT\n" +
	"       eval-meter -role e2-stub -listen ADDR -upstream http://METER:PORT -log-dir PRIVATE_DIR\n" +
	"       eval-meter -role probe < PLAN_JSON\n" +
	"       eval-meter -role describe  (marker fields and build info for the runner's pre-run check)\n" +
	"       eval-meter -role statfs < {\"paths\":[\"/MOUNT/POINT\"]}  (inside the PID namespace of the measured container)\n"

const (
	invalidInput        = "eval_meter_input_invalid"
	unsupportedPlatform = "eval_meter_platform_unsupported"
	privateDirRequired  = "eval_meter_private_directory_required"
	logExists           = "eval_meter_log_exists"
	storageUnavailable  = "eval_meter_storage_unavailable"
	listenUnavailable   = "eval_meter_listen_unavailable"
	serveFailed         = "eval_meter_serve_failed"
	probeOutputFailed   = "eval_meter_probe_output_unavailable"
	keyNotAllowed       = "eval_meter_key_not_allowed"
	pathKeyRequired     = "eval_meter_path_key_required"
	statfsFailed        = "eval_meter_statfs_failed"
	statfsNotTmpfs      = "eval_meter_statfs_not_tmpfs"
	statfsNotMounted    = "eval_meter_statfs_not_mounted"
	statfsMountMismatch = "eval_meter_statfs_mount_mismatch"
)

const (
	roleEngine    = "engine"
	roleObserver  = "observer"
	roleProbe     = "probe"
	roleGateway   = "llm-gateway"
	roleAPIFront  = "api-front"
	roleStatfs    = "statfs"
	roleE2Stub    = "e2-stub"
	roleStateRead = "state-read"
	roleDescribe  = "describe"
)

// Bounds on the gateway's verification so a run cannot wait on it forever.
const (
	maxVerifyAttempts = 100
	maxVerifyInterval = 10 * time.Minute
	maxKeyLength      = 512
)

// Upper bound on how long the engine front waits after seal before cancelling
// open requests; the runner's own drain timeout must be longer.
const maxDrainGrace = 10 * time.Minute

// maxRequestCap은 -request-cap의 상한이다(러너 요청 예산 상한과 같은 값, runner_config MAX_REQUEST_BUDGET).
const maxRequestCap = 1_000_000

// Slow clients must not hold the front open indefinitely; the target's own
// behaviour is not limited by these values.
const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("eval-meter", flag.ContinueOnError)
	// The default diagnostics echo argument values, which may include paths.
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "engine, observer, probe, llm-gateway, generation-verify, api-front, e2-stub, statfs or describe")
	listen := flags.String("listen", "", "listen address")
	upstream := flags.String("upstream", "", "target origin http://HOST:PORT")
	logDir := flags.String("log-dir", "", "existing private 0700 directory for evidence")
	allowPath := flags.String("allow-path", "", "observer: the single registered GET path; llm-gateway: the chat completions path")
	backend := flags.String("backend", "", "llm-gateway: api or local")
	provider := flags.String("provider", "", "llm-gateway api: full provider slug to pin")
	sampling := flags.String("sampling", "", "llm-gateway: JSON object of sampling parameters to pin (each backend has its own keys)")
	generationPath := flags.String("generation-path", "", "llm-gateway api: generation stats path")
	verifyAttempts := flags.Int("verify-attempts", 0, "llm-gateway api: lookups per generation id")
	verifyInterval := flags.Duration("verify-interval", 0, "llm-gateway api: wait between lookups")
	drainGrace := flags.Duration("drain-grace", 0, "engine: after seal, cancel requests still open this long (0: wait)")
	requestCap := flags.Int64("request-cap", 0, "engine: reject new requests once this many were forwarded, both ingresses together (0: no cap)")
	pathLog := flags.Bool("path-log", false, "engine: record masked path patterns for the browser acceptance test; never set on official runs")
	pathKeyFile := flags.String("path-key-file", "", "engine with -path-log: private 32-byte key shared by the compared runs")
	exploreListen := flags.String("explore-listen", "", "engine: second listen address for the exploration ingress (exploration boundary)")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return fail(stderr, invalidInput)
	}
	key := os.Getenv(llmKeyEnv)
	gatewayFlags := *backend != "" || *provider != "" || *sampling != "" || *generationPath != "" ||
		*verifyAttempts != 0 || *verifyInterval != 0
	verifies := *role == roleGateway || *role == roleGenerationVerify
	if !verifies && key != "" {
		// A key in a meter, observer or probe container means the compose wiring is wrong.
		return fail(stderr, keyNotAllowed)
	}
	if !verifies && gatewayFlags || *role == roleGenerationVerify && *backend != "" {
		return fail(stderr, invalidInput)
	}
	if (*role != roleEngine && *drainGrace != 0) || *drainGrace < 0 || *drainGrace > maxDrainGrace {
		return fail(stderr, invalidInput)
	}
	if (*role != roleEngine && *requestCap != 0) || *requestCap < 0 || *requestCap > maxRequestCap {
		return fail(stderr, invalidInput)
	}
	if (*role != roleEngine && *pathLog) || *pathLog != (*pathKeyFile != "") {
		return fail(stderr, invalidInput)
	}
	// 같은 주소를 두 번 주면 두 번째 리슨이 실패해 listenUnavailable로 끝난다.
	if *role != roleEngine && *exploreListen != "" {
		return fail(stderr, invalidInput)
	}
	var gatewayCfg gatewayConfig
	switch *role {
	case roleDescribe:
		// 다른 칸을 받지 않는다. 망·파일·입력 없이 자기 표식 칸과 빌드 정보만 쓴다.
		if *listen != "" || *upstream != "" || *logDir != "" || *allowPath != "" || *pathLog || *pathKeyFile != "" {
			return fail(stderr, invalidInput)
		}
		return runDescribe(stdout, stderr)
	case roleProbe:
		if *listen != "" || *upstream != "" || *logDir != "" || *allowPath != "" {
			return fail(stderr, invalidInput)
		}
		return runProbe(stdin, stdout, stderr)
	case roleStatfs:
		if *listen != "" || *upstream != "" || *logDir != "" || *allowPath != "" {
			return fail(stderr, invalidInput)
		}
		return runStatfs(stdin, stdout, stderr)
	case roleStateRead:
		if *listen != "" || *upstream != "" || *logDir != "" || *allowPath != "" {
			return fail(stderr, invalidInput)
		}
		return runStateRead(stdin, stdout, stderr)
	case roleAPIFront:
		engine, ok := parseUpstream(*upstream)
		if !ok || *listen == "" || *logDir != "" || *allowPath != "" {
			return fail(stderr, invalidInput)
		}
		return serve(*listen, newAPIFront(engine), nil, nil, func() error { return nil }, stderr)
	case roleGenerationVerify:
		v, ok := generationVerifyFromFlags(*upstream, *provider, *generationPath, *verifyAttempts, *verifyInterval, key)
		params, pinned := parseSampling(*sampling)
		if !ok || (*sampling != "" && !pinned) || *listen != "" || *allowPath != "" || *logDir == "" {
			return fail(stderr, invalidInput)
		}
		var applied any
		if *sampling != "" {
			applied = params
		}
		dir, code := openPrivateDir(*logDir)
		if code != "" {
			return fail(stderr, code)
		}
		defer closeOrReport(dir, stderr)
		if code := runGenerationVerify(dir, v, *provider, applied, stdin, time.Now); code != "" {
			return fail(stderr, code)
		}
		return 0
	case roleEngine, roleObserver, roleE2Stub:
	case roleGateway:
		cfg, ok := gatewayFromFlags(*backend, *upstream, *allowPath, *provider, *sampling, *generationPath,
			*verifyAttempts, *verifyInterval, key)
		if !ok || *listen == "" || *logDir == "" {
			return fail(stderr, invalidInput)
		}
		gatewayCfg = cfg
	default:
		return fail(stderr, invalidInput)
	}
	target, ok := parseUpstream(*upstream)
	if *role == roleGateway {
		target, ok = gatewayCfg.upstream, true
	}
	// Only the observer and the gateway take an allow-path; the engine meter and the stub forward everything.
	needsAllowPath := *role == roleObserver || *role == roleGateway
	if !ok || *listen == "" || *logDir == "" || needsAllowPath == (*allowPath == "") {
		return fail(stderr, invalidInput)
	}
	if *role == roleObserver && !validAllowPath(*allowPath) {
		return fail(stderr, invalidInput)
	}
	dir, code := openPrivateDir(*logDir)
	if code != "" {
		return fail(stderr, code)
	}
	defer closeOrReport(dir, stderr)

	var handler http.Handler
	var fronts []extraFront
	var seal func()
	var terminate func(string)
	var finish func() error
	switch *role {
	case roleEngine:
		var pathKey []byte
		if *pathLog {
			// 키를 먼저 읽어서, 키가 없으면 요청 기록도 만들지 않는다.
			if pathKey, code = readPathKey(*pathKeyFile); code != "" {
				return fail(stderr, code)
			}
		}
		m, code := newEngineMeter(dir, target, time.Now, *drainGrace, uint64(*requestCap))
		if code != "" {
			return fail(stderr, code)
		}
		if *pathLog {
			if code := m.enablePathLog(pathKey); code != "" {
				if err := m.discard(); err != nil {
					return fail(stderr, storageUnavailable)
				}
				return fail(stderr, code)
			}
		}
		if os.Getenv(rawPathLogEnv) == "1" {
			// 확인용 회차(러너가 compose.confirm-raw.yaml을 얹은 회차)만 원문 경로를 남긴다. 공식 회차에는 이 환경변수가 없다.
			// -path-log 없이 켜면 enableRawPathLog가 거부한다(조용히 기록 없이 돌지 않게).
			if code := m.enableRawPathLog(); code != "" {
				if err := m.discard(); err != nil {
					return fail(stderr, storageUnavailable)
				}
				return fail(stderr, code)
			}
		}
		handler, seal, terminate, finish = m, m.seal, m.terminate, m.close
		if *exploreListen != "" {
			// 탐색 경계가 보내는 요청은 이 리슨으로 받는다. 같은 기록·순번·봉인을 쓰고 경로 행에 입구만 남긴다.
			fronts = append(fronts, extraFront{listen: *exploreListen, handler: m.ingress(ingressExplore), notify: listeningExplore})
		}
	case roleObserver:
		o, code := newObserver(dir, target, *allowPath, time.Now)
		if code != "" {
			return fail(stderr, code)
		}
		handler, finish = o, o.close
	case roleGateway:
		g, code := newRunningGateway(dir, gatewayCfg)
		if code != "" {
			return fail(stderr, code)
		}
		handler, seal, finish = g, g.seal, g.close
	case roleE2Stub:
		stub, code := newE2Stub(dir, target, rand.Reader, time.Now)
		if code != "" {
			return fail(stderr, code)
		}
		handler, finish = stub, stub.close
	}
	return serve(*listen, handler, seal, terminate, finish, stderr, fronts...)
}

// listening is told the bound address once a front accepts connections. Tests start fronts on port 0 and
// learn the address here instead of picking a free port, closing it and hoping nothing else takes it.
var listening = func(net.Addr) {}

// listeningExplore is the same hook for the engine's exploration ingress front.
var listeningExplore = func(net.Addr) {}

// extraFront is another listener served by the same process until the same stop.
type extraFront struct {
	listen  string
	handler http.Handler
	notify  func(net.Addr)
}

// serve runs the fronts until SIGTERM/interrupt; the seal signal only seals.
func serve(listen string, handler http.Handler, seal func(), terminate func(string), finish func() error,
	stderr io.Writer, extras ...extraFront) int {
	// Handlers go in before the port opens: a seal or stop sent as soon as the front is reachable must be
	// recorded, not hit the default action.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, append([]os.Signal{syscall.SIGTERM, os.Interrupt}, sealSignals...)...)
	defer signal.Stop(signals)
	fronts := append([]extraFront{{listen: listen, handler: handler, notify: listening}}, extras...)
	listeners := make([]net.Listener, 0, len(fronts))
	for _, front := range fronts {
		listener, err := net.Listen("tcp", front.listen)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			if err := finish(); err != nil {
				fmt.Fprintln(stderr, storageUnavailable)
			}
			return fail(stderr, listenUnavailable)
		}
		listeners = append(listeners, listener)
	}
	servers := make([]*http.Server, len(fronts))
	serveErr := make(chan error, len(fronts))
	for i, front := range fronts {
		servers[i] = &http.Server{Handler: front.handler, ReadHeaderTimeout: readHeaderTimeout}
		go func(server *http.Server, listener net.Listener) { serveErr <- server.Serve(listener) }(servers[i], listeners[i])
	}
	for i, front := range fronts {
		front.notify(listeners[i].Addr())
	}
	exit := 0
	reason := "signal"
loop:
	for {
		select {
		case sig := <-signals:
			if isSealSignal(sig) {
				if seal != nil {
					seal()
				}
				continue
			}
			break loop
		case err := <-serveErr:
			if !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(stderr, serveFailed)
				exit = 1
			}
			reason = "serve_error"
			break loop
		}
	}
	// Record in-flight state before shutdown waits for it, so a stop that was
	// never sealed or drained is distinguishable afterwards.
	if terminate != nil {
		terminate(reason)
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// Shutdown은 먼저 리슨을 닫고 진행 중 요청을 기다린다. 차례로 부르면 한 입구의 긴 요청을 기다리는 동안 다른
	// 입구가 새 요청을 계속 받아 전달하므로, 모든 입구의 Shutdown을 함께 시작해 새 수신을 동시에 멈춘다.
	shutdownErrs := make([]error, len(servers))
	var stopping sync.WaitGroup
	for i, server := range servers {
		stopping.Add(1)
		go func(i int, server *http.Server) {
			defer stopping.Done()
			shutdownErrs[i] = server.Shutdown(ctx)
		}(i, server)
	}
	stopping.Wait()
	for _, err := range shutdownErrs {
		if err != nil {
			fmt.Fprintln(stderr, serveFailed)
			exit = 1
			break
		}
	}
	if err := finish(); err != nil {
		fmt.Fprintln(stderr, storageUnavailable)
		exit = 1
	}
	return exit
}

func fail(stderr io.Writer, code string) int {
	fmt.Fprintln(stderr, code)
	if code == invalidInput {
		fmt.Fprint(stderr, usage)
		return 2
	}
	return 1
}

func closeOrReport(c io.Closer, stderr io.Writer) {
	if err := c.Close(); err != nil {
		fmt.Fprintln(stderr, storageUnavailable)
	}
}

// parseUpstream accepts only a bare http origin; the front adds nothing to the
// request path and never talks TLS to the target.
func parseUpstream(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Port() == "" {
		return nil, false
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, true
}

// gatewayFromFlags checks the per-backend rules: api talks https to the
// provider and must pin the provider and sampling and verify; local talks http
// to a fixed address on the host, must pin the sampling that server applies and
// must carry no key, so the API key can never reach a local server.
func gatewayFromFlags(backend, upstream, allowPath, provider, sampling, generationPath string, attempts int,
	interval time.Duration, key string) (gatewayConfig, bool) {
	cfg := gatewayConfig{backend: backend, allowPath: allowPath, provider: provider, generationPath: generationPath,
		key: key, verifyAttempts: attempts, verifyInterval: interval}
	if !validAllowPath(allowPath) {
		return cfg, false
	}
	switch backend {
	case backendAPI:
		cfg.upstream = parseGatewayUpstream(upstream, "https")
		params, pinned := parseSampling(sampling)
		if pinned {
			cfg.sampling = params
		}
		return cfg, cfg.upstream != nil && providerSlugRe.MatchString(provider) && pinned && validAllowPath(generationPath) &&
			attempts >= 1 && attempts <= maxVerifyAttempts && interval > 0 && interval <= maxVerifyInterval &&
			validKey(key)
	case backendLocal:
		cfg.upstream = parseGatewayUpstream(upstream, "http")
		params, pinned := parseLocalSampling(sampling)
		if pinned {
			cfg.sampling = params
		}
		return cfg, cfg.upstream != nil && provider == "" && pinned && generationPath == "" && attempts == 0 &&
			interval == 0 && key == ""
	}
	return cfg, false
}

// generationVerifyFromFlags는 generation-verify 역할의 조회 설정이다. 게이트웨이 api 백엔드와 같은 범위 검사를 쓴다.
// 제품 manifest v1·v2 기록은 샘플링이 없으므로 -sampling을 비우면 표식의 sampling은 null이다(러너가 불일치로 판정).
func generationVerifyFromFlags(upstream, provider, generationPath string, attempts int, interval time.Duration, key string) (generationVerifier, bool) {
	u := parseGatewayUpstream(upstream, "https")
	ok := u != nil && providerSlugRe.MatchString(provider) && validAllowPath(generationPath) &&
		attempts >= 1 && attempts <= maxVerifyAttempts && interval > 0 && interval <= maxVerifyInterval && validKey(key)
	client := &http.Client{Transport: defaultUpstreamTransport(), Timeout: generationLookupTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return generationVerifier{upstream: u, path: generationPath, key: key, attempts: attempts, interval: interval, client: client, sleep: time.Sleep, now: time.Now}, ok
}

// parseGatewayUpstream accepts a bare origin; the gateway forwards the
// registered path unchanged, so the engine's base URL path must match it.
func parseGatewayUpstream(raw, scheme string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != scheme || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}
}

// validKey keeps the key usable as a header value without echoing it anywhere.
func validKey(key string) bool {
	if key == "" || len(key) > maxKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

func validAllowPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%\\ ") || strings.Contains(path, "//") {
		return false
	}
	for _, segment := range strings.Split(path[1:], "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	for i := 0; i < len(path); i++ {
		if path[i] < 0x21 || path[i] > 0x7e {
			return false
		}
	}
	return true
}

// Command local-model-check는 운영자가 준비한 로컬 추론 서버(OpenAI 호환 API)가 제품의 로컬 모델 호출 조건을
// 만족하는지 설치 전에 확인한다. 제품과 같은 설치 manifest 형식·연결 정책(llmpolicy)·provider(agent.NewLocalProvider)를
// 쓰므로 실제 진단과 같은 주소 결속·SDK 해석 경로를 지난다. 진단 대상에는 요청하지 않고 모델 서버에만 요청한다.
//
// 결과는 세 갈래로 나눈다. fail은 서버 설정·API 계약이 제품과 맞지 않는 것(제품에서 회차가 막히거나 잘못 동작),
// model은 서버·계약은 맞지만 모델이 지시를 따르지 못한 것(모델 능력), warn은 참고 사항이다. 이 도구의 통과는 진단
// 품질을 뜻하지 않는다.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const usage = `Usage: local-model-check (--from-install FILE | --base-url URL --model NAME --addresses IP[,IP...] --context-window-k N --max-tokens N) [--call-timeout DURATION] [--skip-context]
`

// 설치 입력 파일 상한. 설치 JSON 전체를 읽지만 local_model 칸만 쓴다(다른 칸·비밀은 출력하지 않는다).
const maxInstallFileBytes = 1 << 20

// 호출 하나의 기본 시간 상한. 큰 컨텍스트를 CPU로 처리하는 서버도 끝낼 수 있게 넉넉히 둔다.
const defaultCallTimeout = 5 * time.Minute

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	opts, code := parseOptions(args, stdout, stderr)
	if code >= 0 {
		return code
	}
	report := check(opts)
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "local_model_check_output_unavailable")
		return 1
	}
	data = append(data, '\n')
	if n, e := stdout.Write(data); e != nil || n != len(data) {
		_, _ = fmt.Fprintln(stderr, "local_model_check_output_unavailable")
		return 1
	}
	if report.State == stateIncompatible {
		return 1
	}
	return 0
}

// parseOptions는 code < 0이면 계속 진행한다는 뜻이다.
func parseOptions(args []string, stdout, stderr io.Writer) (options, int) {
	flags := flag.NewFlagSet("local-model-check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	install := flags.String("from-install", "", "product install JSON (only local_model is read)")
	baseURL := flags.String("base-url", "", "OpenAI-compatible base URL, e.g. http://host:port/v1")
	model := flags.String("model", "", "served model name")
	addresses := flags.String("addresses", "", "comma-separated pinned IP addresses")
	contextK := flags.Int("context-window-k", 0, "context window in K tokens (install value)")
	maxTokens := flags.Int("max-tokens", 0, "output token limit per call (install value)")
	callTimeout := flags.Duration("call-timeout", defaultCallTimeout, "time limit for one model call")
	skipContext := flags.Bool("skip-context", false, "skip the largest-request context check")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		if n, e := io.WriteString(stdout, usage); e != nil || n != len(usage) {
			return options{}, 1
		}
		return options{}, 0
	} else if err != nil || flags.NArg() != 0 || *callTimeout <= 0 {
		_, _ = io.WriteString(stderr, usage)
		return options{}, 2
	}
	opts := options{CallTimeout: *callTimeout, SkipContext: *skipContext}
	if *install != "" {
		if *baseURL != "" || *model != "" || *addresses != "" || *contextK != 0 || *maxTokens != 0 {
			_, _ = io.WriteString(stderr, usage)
			return options{}, 2
		}
		m, err := readInstallLocalModel(*install)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "install_local_model_unavailable")
			return options{}, 2
		}
		opts.LocalModel = m
		return opts, -1
	}
	if *baseURL == "" || *model == "" || *addresses == "" || *contextK == 0 || *maxTokens == 0 {
		_, _ = io.WriteString(stderr, usage)
		return options{}, 2
	}
	opts.LocalModel = localModel{BaseURL: *baseURL, Model: *model, ContextWindowK: *contextK, MaxTokens: *maxTokens}
	for _, a := range strings.Split(*addresses, ",") {
		opts.LocalModel.Addresses = append(opts.LocalModel.Addresses, strings.TrimSpace(a))
	}
	return opts, -1
}

// readInstallLocalModel은 설치 JSON에서 local_model 칸만 꺼낸다. 관리자 비밀번호 등 다른 칸은 해석·출력하지 않는다.
func readInstallLocalModel(path string) (localModel, error) {
	f, err := os.Open(path)
	if err != nil {
		return localModel{}, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxInstallFileBytes+1))
	defer clear(raw)
	if err != nil {
		return localModel{}, err
	}
	if len(raw) > maxInstallFileBytes {
		return localModel{}, errors.New("install file too large")
	}
	var doc struct {
		LocalModel *localModel `json:"local_model"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return localModel{}, err
	}
	if doc.LocalModel == nil {
		return localModel{}, errors.New("local_model missing")
	}
	return *doc.LocalModel, nil
}

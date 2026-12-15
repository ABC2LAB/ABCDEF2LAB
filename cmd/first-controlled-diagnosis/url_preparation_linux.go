//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

func urlOperatorUID() uint32 { return uint32(os.Geteuid()) }

func (b *urlPreparationRuntime) issue(l *urlLoadedProfile, jobID string, actual server.FirstDiagnosisPreparedTask, sourceDigest ...string) (launchConfig, error) {
	if len(sourceDigest) > 1 {
		return launchConfig{}, errPreparation
	}
	digest := ""
	if len(sourceDigest) == 1 {
		digest = sourceDigest[0]
	}
	return b.issueForPurpose(l, jobID, actual, issueInitial, digest, nil)
}

// issueAccessReview는 운영자가 고른 접근통제 후보 하나의 후속 E③ 검토 실행 권위를 발급한다(계약 selected-access-review §4·§5).
// 최초 회차와 달리 계획의 선언(선언 경로면 지금 유효 선언, 검토 명세 경로면 명세로 합성한 선언 — §4-3)을 동결하고 E③ 목적 규칙·
// 몫을 싣는다. 계획 선언이 지금 대상 판·승인 범위와 맞지 않으면 발급하지 않는다. 표식(쓰기) 확정은 지금 유효 선언이 있고 계획
// 선언이 바로 그 선언일 때만이다. 기능 수준 후보(BFLA D1)는 수평 생성·조회 규칙 대신 신원·고른 기능 GET 규칙만 싣는다.
func (b *urlPreparationRuntime) issueAccessReview(l *urlLoadedProfile, jobID string, actual server.FirstDiagnosisPreparedTask, plan *accessReviewPlan) (launchConfig, error) {
	if l == nil || l.productTarget == nil || l.productRegistry == nil || l.productConnection == nil || l.policy.Workflow != nil || plan == nil {
		return launchConfig{}, errPreparation
	}
	rec := *l.productTarget
	if plan.declaration.Validate() != nil || plan.declaration.TargetRef != rec.Target.ID ||
		plan.declaration.TargetApprovalRevision != targetApprovalRevision(rec.Target.Revision) ||
		declarationScopeField(rec, plan.declaration) != "" || accessDeclarationDigest(plan.declaration) != plan.declarationDigest {
		return launchConfig{}, errPreparation
	}
	if plan.kind != accessPolicyFunction && plan.object.Ref == "" {
		active, ok := l.productRegistry.activeDeclaration(rec)
		if !ok || accessDeclarationDigest(active) != plan.declarationDigest {
			return launchConfig{}, errPreparation
		}
	}
	if plan.kind == accessPolicyFunction {
		return b.issueForPurpose(l, jobID, actual, issueFunctionReviewRun, "", plan)
	}
	if plan.object.Ref != "" {
		return b.issueForPurpose(l, jobID, actual, issueObjectReviewRun, "", plan)
	}
	return b.issueForPurpose(l, jobID, actual, issueAccessReviewRun, "", plan)
}

// issueSelectedCandidate mints a fresh E② authority for an approved non-IDOR
// follow-up. An active declaration on the original target must never grant
// E③ capabilities to this separate task.
func (b *urlPreparationRuntime) issueSelectedCandidate(l *urlLoadedProfile, jobID string, actual server.FirstDiagnosisPreparedTask) (launchConfig, error) {
	if l == nil || l.productTarget == nil || l.productRegistry == nil || l.productConnection == nil ||
		l.policy.Workflow != nil || l.policy.E3WriteConsent || l.policy.E3Resettable ||
		len(l.policy.Rules) < 1 || len(l.policy.Rules) > 5 {
		return launchConfig{}, errPreparation
	}
	if l.policy.SelectedAccountRef == "" {
		if l.policy.Auth != nil || l.policy.HeaderMode != e2proxy.HeaderPreserve || len(l.productAccounts) != 0 {
			return launchConfig{}, errPreparation
		}
	} else if l.policy.Auth == nil || len(l.policy.Auth.Accounts) != 1 || len(l.productAccounts) != 1 ||
		l.policy.HeaderMode != e2proxy.HeaderTestAccountPassthrough ||
		server.CandidateAccountRevision(l.policy.Auth.Accounts[0].Label, l.policy.Auth.Accounts[0].Credential.SHA256) != l.policy.SelectedAccountRef ||
		l.productAccounts[0].Label != l.policy.Auth.Accounts[0].Label || l.productAccounts[0].CredentialSHA256 != l.policy.Auth.Accounts[0].Credential.SHA256 {
		return launchConfig{}, errPreparation
	}
	// 학습 로그인(선택 후보, docs/contracts/selected-candidate-learned-login.md)은 9칸 대신 학습 방법의 정확한 로그인 POST와
	// (준비가 필요하면) 준비 GET 하나만 전용 규칙으로 싣는다.
	var learned *learnedlogin.Method
	if l.policy.Auth != nil {
		learned = l.policy.Auth.LearnedMethod
	}
	loginPath, loginMethod := "", ""
	if l.policy.Auth != nil && learned == nil {
		if l.policy.Auth.Login == nil {
			return launchConfig{}, errPreparation
		}
		loginPath, loginMethod = l.policy.Auth.Login.Path, l.policy.Auth.Login.Method
	} else if learned != nil {
		loginPath, loginMethod = learned.Path, "POST"
	}
	ordinary, loginRules, prepRules := 0, 0, 0
	for _, rule := range l.policy.Rules {
		if rule.Ref == "" || rule.PathScopeRef == "" || rule.Credentials != nil || len(rule.Methods) != 1 ||
			rule.Origin != l.productTarget.Target.Origin || rule.ConnectIP != l.productConnection.IP ||
			rule.TLSSPKISHA256 != l.productConnection.SPKI {
			return launchConfig{}, errPreparation
		}
		if rule.Purpose == e2proxy.PurposeAuthPrep {
			if l.policy.Auth == nil || rule.Ref != l.policy.Auth.RuleRef || rule.PathPrefix != loginPath ||
				rule.Methods[0] != loginMethod || rule.PathMatch != "" {
				return launchConfig{}, errPreparation
			}
			loginRules++
		} else if rule.Purpose == e2proxy.PurposeLoginPrep {
			if learned == nil || !learned.NeedsPrep() || rule.Ref != l.policy.Auth.PrepRuleRef || rule.PathPrefix != learned.PrepPath() ||
				rule.Methods[0] != "GET" || rule.PathMatch != "" {
				return launchConfig{}, errPreparation
			}
			prepRules++
		} else if rule.Purpose == "" && rule.PathMatch == "exact" &&
			(rule.Methods[0] == "GET" || rule.Methods[0] == "HEAD") {
			ordinary++
		} else {
			return launchConfig{}, errPreparation
		}
	}
	if ordinary < 1 || ordinary > 3 || (l.policy.Auth == nil && loginRules != 0) || (l.policy.Auth != nil && loginRules != 1) ||
		prepRules != boolCount(learned != nil && learned.NeedsPrep()) {
		return launchConfig{}, errPreparation
	}
	return b.issueForPurpose(l, jobID, actual, issueSelectedCandidate, "", nil)
}

// issuePurpose는 실행 권위 발급의 목적이다(계약 selected-access-review §1). 최초 회차는 E③ 확정을 하지 않고, 운영자가 고른 후보의
// 후속 검토만 E③ 선언을 동결한다.
type issuePurpose int

const (
	issueInitial issuePurpose = iota
	issueSelectedCandidate
	issueAccessReviewRun
	// issueFunctionReviewRun은 기능 수준 후보의 읽기 전용 수직 비교(BFLA D1) 후속 실행이다. 선언은 신원 경로 때문에 동결한다.
	issueFunctionReviewRun
	// issueObjectReviewRun은 객체 수준 후보의 읽기 기반 수평 확정(R1) 후속 실행이다. 표식 생성·쓰기 규칙 없이 신원·고른 객체 GET만 싣는다.
	issueObjectReviewRun
	// issueRemediationFollowupRun은 별도 이행점검 실행이다. E③ 선언 동결·확정 몫은 열지 않는다.
	issueRemediationFollowupRun
)

// reviewPurpose는 선언을 동결하는 후속 검토 발급인지다.
func (p issuePurpose) reviewPurpose() bool {
	return p == issueAccessReviewRun || p == issueFunctionReviewRun || p == issueObjectReviewRun
}

func (b *urlPreparationRuntime) issueForPurpose(l *urlLoadedProfile, jobID string, actual server.FirstDiagnosisPreparedTask, purpose issuePurpose, sourceDigest string, function *accessReviewPlan) (launchConfig, error) {
	c := l.launch
	if l.productTarget != nil && (l.productConnection == nil || l.productConnection.jobID != jobID) {
		return c, errPreparation
	}
	if l.current() != nil || !managementReference.MatchString(jobID) || filepath.Base(jobID) != jobID || jobID == "." || jobID == ".." || actual.TaskID <= 0 || actual.ExplorationID <= 0 || checkDirectory(b.config.RunsDir, true) != nil {
		return c, errPreparation
	}
	parent, err := os.OpenRoot(b.config.RunsDir)
	if err != nil {
		return c, errPreparation
	}
	defer parent.Close()
	// 중복 회차·부분 준비의 디렉터리를 덮어쓰거나 삭제하여 재발급하지 않는다.
	if parent.Mkdir(jobID, 0700) != nil {
		return c, errPreparation
	}
	root, err := parent.OpenRoot(jobID)
	if err != nil {
		return c, errPreparation
	}
	defer root.Close()
	if root.Mkdir("state", 0700) != nil {
		return c, errPreparation
	}
	write := func(name string, raw []byte) error { return writeRootPrivateFile(root, name, raw) }
	for name, raw := range l.materials {
		if write(name, raw) != nil {
			return c, errPreparation
		}
	}
	runRoot := filepath.Join(b.config.RunsDir, jobID)
	policy := l.policy
	now := time.Now().UTC()
	policy.RunRef = "run-" + jobID
	policy.BudgetRef = "budget-" + jobID
	policy.PolicyRef = "policy-" + jobID
	policy.StateDir = filepath.Join(runRoot, "state")
	if purpose == issueInitial && b.explorationLoginTracked() {
		if !urlDigestValid(sourceDigest) {
			return c, errPreparation
		}
		policy.ExplorationLoginEvidence = "required/v2"
		policy.ExplorationSourceDigest = sourceDigest
	}
	policy.ValidFrom = now
	var ok bool
	if policy.ValidUntil, ok = urlAuthorityUntil(now, l.profile.Budget.DurationSeconds, int64(c.ShutdownTimeoutSeconds), l.profile.ValidUntil); !ok {
		return c, errPreparation
	}
	// E③ 정책 선언 동결(결정 §4.2): 운영자가 고른 후보의 후속 검토 실행만 지금 대상 판의 유효 선언을 동결한다(계약
	// selected-access-review §1). 최초 회차는 선언이 있어도 동결하지 않아 확정 단계가 요청 0으로 꺼지고, E③ 목적 규칙·몫도 없다.
	var e3Declaration e3contract.Declaration
	var e3Declared bool
	// 최초 회차는 선언을 동결하지 않지만, 실행 시작 때 선언이 있었다는 표지만 남긴다. 확정 단계가 그 회차를 "선언 없음"이 아니라
	// initial_run_no_e3로 끄게 한다(사용자 2026-12-07). 표지에는 선언 내용이 없고 확정 몫·목적 규칙도 열지 않는다.
	if purpose == issueInitial && l.productTarget != nil && l.productRegistry != nil {
		if _, active := l.productRegistry.activeDeclaration(*l.productTarget); active {
			raw, err := marshalProductE3InitialRun()
			if err != nil || write(productE3InitialRunFile, raw) != nil {
				return c, errPreparation
			}
		}
	}
	if purpose.reviewPurpose() && l.productTarget != nil && l.productRegistry != nil {
		declaration, active := l.productRegistry.activeDeclaration(*l.productTarget)
		if function != nil {
			// 준비 조건이 고른 계획 선언을 그대로 동결한다(검토 명세 경로는 합성 선언, 계약 selected-access-review §4-3). 실행 결속
			// 행·감독자 대조의 선언 digest가 이 동결본과 같다(checkAccessReviewAuthority).
			declaration, active = function.declaration, true
		}
		if active {
			e3Declaration, e3Declared = declaration, true
			frozen, frozenPolicy, err := freezeDeclaration(declaration, jobID, policy.ValidFrom, policy.ValidUntil,
				l.productTarget.Target.ApprovedAt, l.productTarget.Target.ExpiresAt)
			if err != nil || write(productFrozenDeclarationFile, frozen) != nil || write(productFrozenPolicyFile, frozenPolicy) != nil {
				return c, errPreparation
			}
		}
		// E③ 세대·인스턴스 참조(v3 계약 §6): 지금 대상 상태와 이 회차로 발급해 동결한다(회차 사이에는 재사용하지 않음).
		// 확정 단계를 시작할 때 리셋 게이트가 지금 대상과 다시 대조한다. 대상 상태를 모르면 새 난수 참조라 확정 단계는
		// target_changed로 멈춘다.
		refs, err := l.productRegistry.issueTargetRefs(l.productTarget.Target.ID, jobID, rand.Reader)
		if err != nil {
			return c, errPreparation
		}
		raw, err := refs.marshal()
		if err != nil || write(productTargetRefsFile, raw) != nil {
			return c, errPreparation
		}
	}
	// 목적 규칙은 동결한 선언과 승인 대상에서만 파생한다. 몫은 실행 정책과 권위 digest에 함께 결속한다.
	e3Types := 0
	if purpose.reviewPurpose() && e3Declared && c.E2HostSocket != "" {
		// 회차 시작 때 재확인한 pin을 써서 모델 규칙과 E③ 규칙의 연결 주소가 정확히 같다.
		e3Target := *l.productTarget
		e3Target.SelectedIP = l.productConnection.IP
		e3Target.Target.TLSSPKISHA256 = l.productConnection.SPKI
		switch purpose {
		case issueFunctionReviewRun:
			policy, e3Types = productE3FunctionRules(policy, e3Target, e3Declaration, function)
		case issueObjectReviewRun:
			policy, e3Types = productE3ObjectRules(policy, e3Target, e3Declaration, function)
		default:
			policy, e3Types = productE3PolicyRules(policy, e3Target, e3Declaration)
		}
	}
	policy = withE3ConfirmationShare(policy, l.profile.Budget.DurationSeconds, e3Types)
	raw, err := json.Marshal(policy)
	if err != nil {
		return c, errPreparation
	}
	if write("policy.json", raw) != nil {
		return c, errPreparation
	}
	approval := server.FirstDiagnosisHTTPApproval{Format: server.FirstDiagnosisHTTPAuthorityFormat, ApprovalRef: "approval-" + jobID, OperatorUID: urlOperatorUID(), TaskID: actual.TaskID, ExplorationID: actual.ExplorationID, PolicySHA256: urlSHA(raw), ValidFrom: policy.ValidFrom, ValidUntil: policy.ValidUntil}
	raw, err = json.Marshal(approval)
	if err != nil || write("authority.json", raw) != nil {
		return c, errPreparation
	}
	dir, err := root.Open(".")
	if err != nil {
		return c, errPreparation
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	parentDir, err := parent.Open(".")
	if err != nil {
		return c, errPreparation
	}
	parentSync := parentDir.Sync()
	parentClose := parentDir.Close()
	if syncErr != nil || closeErr != nil || parentSync != nil || parentClose != nil || l.current() != nil {
		return c, errPreparation
	}
	c.HTTP = &httpLaunch{PolicyFile: filepath.Join(runRoot, "policy.json"), AuthorityFile: filepath.Join(runRoot, "authority.json"), AuthorityRoot: runRoot, ExternalTestAccounts: l.externalTestAccounts}
	return c, nil
}

func runURLPreparationService(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("prepare-service", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("installation", "", "protected installation delegation")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *path == "" {
		fmt.Fprintln(stderr, "prepare-service -installation <protected-file>")
		return 2
	}
	if ctx == nil || ctx.Err() != nil {
		return 1
	}
	quiet, err := releaseQuiet(os.Getenv(releaseQuietEnv))
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2
	}
	backend, err := newURLPreparationRuntime(ctx, *path)
	if err != nil {
		fmt.Fprintln(stderr, "보호된 준비 설치를 확인할 수 없습니다")
		return 1
	}
	service, err := diagnosisprep.New(ctx, backend.config.StateDir, backend)
	if err != nil {
		fmt.Fprintln(stderr, "영속 준비 상태를 확인할 수 없습니다")
		return 1
	}
	if err := service.SetReleaseQuiet(quiet); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		_ = service.Shutdown(cleanup)
		cancel()
		fmt.Fprintln(stderr, "멈춘 작업 해제 기준을 확인할 수 없습니다")
		return 1
	}
	backend.endpoint = service
	var ipcEndpoint diagnosisprep.Endpoint = service
	if backend.product != nil {
		ipcEndpoint = productPreparationEndpoint{base: service, product: backend.product, backend: backend}
		defer backend.product.targets.Close()
	}
	ipc, err := diagnosisprep.ListenUnix(ctx, backend.config.SocketPath, ipcEndpoint)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		_ = service.Shutdown(cleanup)
		cancel()
		fmt.Fprintln(stderr, "비공개 준비 연결을 열 수 없습니다")
		return 1
	}
	listener, err := net.Listen("tcp", backend.config.ReportListenAddr)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		_ = ipc.Close(cleanup)
		_ = service.Shutdown(cleanup)
		cancel()
		return 1
	}
	httpServer := &http.Server{Handler: backend, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	serving := make(chan error, 1)
	go func() { serving <- httpServer.Serve(listener) }()
	if backend.product != nil && backend.recoverCandidateVerifications(ctx) != nil {
		log.Print("[candidate-verification] recovery state unavailable; no execution replayed")
	}
	outputErr := json.NewEncoder(stdout).Encode(map[string]any{"service_ready": true, "mode": "url_preparation", "execution": "EXPLICIT_START_REQUIRED", "storage": "durable"})
	var serveErr error
	restart := false
	if outputErr == nil {
		select {
		case <-ctx.Done():
		case serveErr = <-serving:
		case <-service.RestartRequested():
			// 운영자 해제(C04): 감사 기록이 저널에 남았다. 새 명령을 막고 정상 종료한다. 미마감 실행이 있으니
			// Shutdown은 저널 잠금을 프로세스 종료까지 쥐고, 다시 뜬 init이 그 잠금을 얻는 것이 종료 증거가 된다.
			restart = true
		}
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	// 새 명령 차단 뒤 실제 실행을 drain하고 마지막으로 보고서 DB를 닫는다.
	closeErr := ipc.Close(cleanup)
	closeErr = errors.Join(closeErr, service.Shutdown(cleanup))
	httpErr := httpServer.Shutdown(cleanup)
	if httpErr == nil {
		closeErr = errors.Join(closeErr, backend.waitCandidateWorkers(cleanup))
		closeErr = errors.Join(closeErr, backend.closeReports())
	}
	if restart {
		if closeErr != nil || httpErr != nil {
			log.Print("운영자 해제: 마감을 다 확인하지 못한 채 종료합니다(새 init이 저널 잠금으로 종료를 확인합니다)")
		}
		fmt.Fprintln(stderr, "운영자 해제: 준비 서비스를 정상 종료했습니다. 컨테이너 재시작 정책이 다시 띄웁니다")
		return exitRestartRequested
	}
	if outputErr != nil || serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) || closeErr != nil || httpErr != nil {
		fmt.Fprintln(stderr, "준비 서비스 마감 결과를 확인할 수 없습니다")
		return 1
	}
	return 0
}

func runURLDiagnosisAPI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("serve-url-api", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	installationPath := flags.String("installation", "", "protected installation metadata")
	path := flags.String("config", "", "protected API launch configuration")
	productUI := flags.Bool("product-ui", false, "serve the installed Workbench")
	credentialDSN := flags.String("credential-dsn-file", "", "protected model-key writer DSN")
	socket := flags.String("socket", "", "installed private preparation socket")
	origin := flags.String("runtime-api-origin", "", "installed loopback report origin")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *path == "" || *socket == "" || *origin == "" || *installationPath == "" {
		fmt.Fprintln(stderr, "serve-url-api -installation <protected-installation> -config <protected-launch> -socket <private-socket> -runtime-api-origin <loopback-origin>")
		return 2
	}
	if ctx == nil || ctx.Err() != nil {
		return 1
	}
	installed, installationPin, installErr := readURLInstallation(*installationPath)
	if installErr != nil || installed.APILaunch.File != *path || installed.SocketPath != *socket || *origin != "http://"+installed.ReportListenAddr {
		fmt.Fprintln(stderr, "API 설치 결속을 확인할 수 없습니다")
		return 1
	}
	raw, apiPin, err := urlReadPin(*path, maxLaunchBytes, false)
	defer clear(raw)
	if err != nil || apiPin.digest != installed.APILaunch.SHA256 {
		return 1
	}
	c, err := parseLaunchConfig(raw)
	if err != nil || apiPin.check() != nil || installationPin.check() != nil {
		return 1
	}

	// API 프로세스는 manifest·Planner·실행 권위를 열지 않는다.
	endpoint, err := diagnosisprep.NewUnixClient(*socket)
	if err != nil {
		fmt.Fprintln(stderr, "비공개 준비 연결을 확인할 수 없습니다")
		return 1
	}
	defer endpoint.Close()
	dsnRaw, dsnPin, err := urlReadPin(c.RuntimeDSNFile, 16<<10, false)
	clear(dsnRaw)
	if err != nil {
		return 1
	}
	pool, err := urlOpenDatabase(ctx, installed, dsnPin)
	if err != nil {
		return 1
	}
	defer pool.Close()
	var handler http.Handler
	if *productUI {
		var writer *sql.DB
		models := []server.ProductModelBinding{}
		if *credentialDSN != "" {
			writerRaw, writerPin, writerErr := urlReadPin(*credentialDSN, 16<<10, false)
			clear(writerRaw)
			if writerErr != nil {
				return 1
			}
			writer, err = urlOpenDatabase(ctx, installed, writerPin)
			if err != nil {
				return 1
			}
			defer writer.Close()
			for _, p := range productModels(installed) {
				raw, pin, e := urlReadPin(p.Launch.File, maxLaunchBytes, false)
				if e != nil {
					return 1
				}
				launch, e := parseLaunchConfig(raw)
				clear(raw)
				if e != nil || pin.digest != p.Launch.SHA256 {
					return 1
				}
				if launch.ModelExecutionMode == "openrouter" {
					models = append(models, server.ProductModelBinding{ProfileRef: p.ID, ProfileID: launch.ModelProfileID, Model: launch.ModelRef, Check: func() error {
						if installationPin.check() != nil || writerPin.check() != nil {
							return errPreparation
						}
						return pin.check()
					}})
				}
			}
		}
		handler, err = server.NewProductDiagnosisHandler(ctx, pool, c.KeyDir, c.DataDir, endpoint, *origin, writer, models)
	} else {
		handler, err = server.NewURLDiagnosisManagementHandler(ctx, pool, c.KeyDir, c.DataDir, endpoint, *origin)
	}
	if err != nil {
		return 1
	}
	if apiPin.check() != nil || installationPin.check() != nil {
		return 1
	}
	listener, err := net.Listen("tcp", c.ListenAddr)
	if err != nil {
		return 1
	}
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	serving := make(chan error, 1)
	go func() { serving <- httpServer.Serve(listener) }()
	outputErr := json.NewEncoder(stdout).Encode(map[string]any{"service_ready": true, "mode": "url_diagnosis_api", "storage": "private_service_durable"})
	var serveErr error
	lost := watchSharedNetwork(ctx, sharedNetworkCheckInterval, net.Interfaces, preparationAnswers(endpoint))
	networkLost := false
	if outputErr == nil {
		select {
		case <-ctx.Done():
		case serveErr = <-serving:
		case <-lost:
			networkLost = true
		}
	}
	cleanup, cancel := launchCleanupContext(ctx, c)
	defer cancel()
	shutdownErr := httpServer.Shutdown(cleanup)
	if networkLost {
		return exitSharedNetworkLost
	}
	if shutdownErr != nil || outputErr != nil || serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return 1
	}
	return 0
}

// urlAuthorityUntil은 회차 권한의 끝 시각이다: 실행 시간 + 정리 시간이고, 설치 위임 기한을 넘지 않는다. 구간이 비거나 일반
// HTTP 권한 상한(server.MaxFirstDiagnosisHTTPAuthority)을 넘으면 거부한다.
func urlAuthorityUntil(now time.Time, runSeconds, shutdownSeconds int64, delegationUntil time.Time) (time.Time, bool) {
	until := now.Add(time.Duration(runSeconds+shutdownSeconds) * time.Second)
	if until.After(delegationUntil) {
		until = delegationUntil
	}
	return until, until.After(now) && until.Sub(now) <= server.MaxFirstDiagnosisHTTPAuthority
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}

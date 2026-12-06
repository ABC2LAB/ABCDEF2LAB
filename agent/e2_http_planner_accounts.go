package agent

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// E2HTTPPlannerAccount는 진단 Planner에 주는 결속 시험 계정 한 줄의 요약이다(docs/contracts/multi-account-authorization.md §6).
// 아이디·비밀번호·세션 값은 없다. Role은 결속 때 동결한 운영자 진술(member·admin, 없으면 빈 값)이고, RoleReconfirmRequired는
// 진술 뒤 자격이 바뀌어 역할을 모른다는 표시다. Auth는 지금 계정별 인증 상태(account_auth 값, 모르면 빈 값), Requests·Denied는
// 이번 회차 진단에서 E②가 그 계정 세션 하나로 귀속한 요청 수와 그 가운데 401·403 응답 수다(모델 주장이 아니라 E② 관찰).
type E2HTTPPlannerAccount struct {
	Label                 string
	Role                  string
	RoleReconfirmRequired bool
	Auth                  string
	Requests              uint64
	Denied                uint64
}

type e2HTTPPlannerAccountsKey struct{}

// WithE2HTTPPlannerAccounts는 진단 Planner 한 회의 계정 요약을 문맥에 싣는다. 계정이 없으면 문맥을 바꾸지 않는다(지침 바이트 불변).
func WithE2HTTPPlannerAccounts(ctx context.Context, accounts []E2HTTPPlannerAccount) context.Context {
	if len(accounts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, e2HTTPPlannerAccountsKey{}, append([]E2HTTPPlannerAccount(nil), accounts...))
}

func e2HTTPPlannerAccountsFrom(ctx context.Context) []E2HTTPPlannerAccount {
	if ctx == nil {
		return nil
	}
	accounts, _ := ctx.Value(e2HTTPPlannerAccountsKey{}).([]E2HTTPPlannerAccount)
	return accounts
}

// e2HTTPPlannerAccountsGuide는 계정 요약 아래 붙는 계획 안내다. 공개·회원·수평·수직 의도를 나눠 어느 계정 문맥이 필요한지
// 의도에 적게 하고, 로그인 실패·역할 모름 계정에 기댄 비교는 미검증으로 남기게 한다. 역할은 전송 권한을 늘리지 않는다.
const e2HTTPPlannerAccountsGuide = `Plan intents by account context and name the account label(s) each intent must use: (1) public area with no session; (2) one member account's authenticated area; (3) object-level comparison (BOLA, IDOR when objects are addressed by direct identifiers) only between two accounts stated as member, reading one member's own object first and then requesting the same object with the other member's session; (4) function-level comparison (BFLA, read-only requests) between an account stated as admin and a member session or no session. Spread diagnosis across the registered accounts instead of using only one. For an account with login not_attempted, plan the Worker login with its bound credentials before the comparison; compare only after that account's session is confirmed. Any other login state (login_failed, session_not_found, unconfirmed, result_unknown, not_sent, unknown) means the account has no confirmed session, even where the task objective says the host logs the accounts in: plan authentication recovery if allowed and leave the comparison unverified until login succeeds. An unknown or must-be-reconfirmed role cannot support a privilege comparison. Roles are the operator's statements, not program-verified facts, and they never widen what E2 lets a request do. Never plan state-changing admin functions.`

// renderE2HTTPPlannerAccounts는 Planner 상황 입력의 계정 요약이다. 계정이 없으면 빈 문자열이다.
func renderE2HTTPPlannerAccounts(accounts []E2HTTPPlannerAccount) string {
	if len(accounts) == 0 {
		return ""
	}
	sorted := append([]E2HTTPPlannerAccount(nil), accounts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Label < sorted[j].Label })
	var b strings.Builder
	b.WriteString("\n\n[Registered test accounts for this run] (labels only; the Worker receives the credentials)\n")
	for _, a := range sorted {
		b.WriteString("- " + a.Label + ": ")
		switch {
		case a.RoleReconfirmRequired:
			b.WriteString("role must be re-confirmed by the operator (credential changed after the role statement), treat its privilege as unknown")
		case a.Role == "member" || a.Role == "admin":
			b.WriteString("operator-stated role " + a.Role)
		default:
			b.WriteString("role not stated (privilege unknown)")
		}
		auth := a.Auth
		if auth == "" {
			auth = "unknown"
		}
		b.WriteString("; login " + auth)
		// 인증된 계정·아직 로그인 안 한 계정 말고는 세션이 없다. host가 세션을 준다는 목표 문장이 있어도(프로그램 로그인 회차)
		// 그 계정은 실패한 것이므로, 상태 값만 두지 않고 세션 없음을 한 줄 안에서 밝힌다.
		if auth != "authenticated" && auth != "not_attempted" {
			b.WriteString(" (no confirmed session for this account)")
		}
		if a.Requests == 0 {
			b.WriteString("; no diagnosis request with this account's session yet\n")
			continue
		}
		b.WriteString("; " + strconv.FormatUint(a.Requests, 10) + " diagnosis requests with this account's session (" + strconv.FormatUint(a.Denied, 10) + " answered 401/403)\n")
	}
	b.WriteString(e2HTTPPlannerAccountsGuide)
	return b.String()
}

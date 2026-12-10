package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/server"
)

// 이행점검 실행 실패 로그는 단계 이름만 남긴다. server 단계는 execute/ 뒤에 붙고, 단계를 모르는 오류는 unknown이다. 단계를 실은
// 오류도 errors.Is로는 errPreparation이다.
func TestRemediationFollowupFailedStage(t *testing.T) {
	staged := server.RemediationFollowupStageError{Stage: "plan_accounts_mismatch"}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"own stage":      {remediationFollowupStage("policy_issue"), "policy_issue"},
		"server stage":   {remediationFollowupStage("execute/" + remediationFollowupServerStage(staged)), "execute/plan_accounts_mismatch"},
		"server joined":  {remediationFollowupStage("execute/" + remediationFollowupServerStage(errors.Join(staged, errors.New("x")))), "execute/plan_accounts_mismatch"},
		"server unknown": {remediationFollowupStage("execute/" + remediationFollowupServerStage(server.ErrRemediationFollowupExecution)), "execute/unknown"},
		"wrapped":        {fmt.Errorf("outer: %w", remediationFollowupStage("supervisor")), "supervisor"},
		"plain":          {errPreparation, "unknown"},
	} {
		if got := remediationFollowupFailedStage(tc.err); got != tc.want {
			t.Errorf("%s: %q, 기대 %q", name, got, tc.want)
		}
		if name != "plain" && !errors.Is(tc.err, errPreparation) {
			t.Errorf("%s: errPreparation이 아님", name)
		}
	}
}

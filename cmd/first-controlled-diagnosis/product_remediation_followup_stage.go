package main

import (
	"errors"

	"github.com/Autumn-27/artex/server"
)

// remediationFollowupStage는 승인된 이행점검 실행이 봉인된 결과 없이 끝난 준비 서비스 쪽 단계 이름이다. errors.Is로는 여전히
// errPreparation이다. 고정 낱말만 싣고 대상 값·세션·비밀은 싣지 않는다(준비 서비스 로그에 그대로 남는다). 12/10 crAPI 흐름
// 확인에서 실패 자리를 로그로 못 가른 뒤 넣었다.
type remediationFollowupStage string

func (s remediationFollowupStage) Error() string { return errPreparation.Error() + ": " + string(s) }

func (s remediationFollowupStage) Unwrap() error { return errPreparation }

// remediationFollowupServerStage는 server.ExecuteRemediationFollowup 오류에 실린 실행 단계 이름이다. 실리지 않았으면 unknown이다.
func remediationFollowupServerStage(err error) string {
	if stage := server.RemediationFollowupFailedStage(err); stage != "" {
		return stage
	}
	return "unknown"
}

// remediationFollowupFailedStage는 로그에 남길 단계 이름이다. 단계가 실리지 않은 오류는 unknown이다.
func remediationFollowupFailedStage(err error) string {
	var stage remediationFollowupStage
	if errors.As(err, &stage) {
		return string(stage)
	}
	return "unknown"
}

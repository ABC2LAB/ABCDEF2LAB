package server

import (
	"testing"

	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/e2host"
)

func TestRemediationFollowupRequiresIncludedHostSeal(t *testing.T) {
	for name, result := range map[string]*e2host.SealResult{
		"missing":     nil,
		"interrupted": {Phase: e2checkpoint.Interrupted},
		"excluded":    {Phase: e2checkpoint.Sealed, Checks: []e2host.SealCheck{{Included: false}}},
	} {
		if validRemediationFollowupSeal(result) {
			t.Errorf("%s seal accepted", name)
		}
	}
	if !validRemediationFollowupSeal(&e2host.SealResult{Phase: e2checkpoint.Sealed,
		Checks: []e2host.SealCheck{{Included: true}, {Included: true}}}) {
		t.Fatal("complete Host seal rejected")
	}
}

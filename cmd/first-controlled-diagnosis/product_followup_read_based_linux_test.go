//go:build linux

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// 읽기 기반으로 확정된 후보의 이행점검은 원래 객체와 계정 방향을 그 확정을 한 후속 검토 실행 기록에서만 읽는다(결정안
// docs/remediation-followup-read-based-decision.md §3-1·§7-1). 객체는 그 회차 실행 결속의 E③ 객체 조회 목적 규칙에서, 방향과
// 라벨은 그 task의 실행 행에서 온다. 객체 조회 규칙이 없는 회차는 표식 확정이라 읽기 기반 기록이 없다.
func TestProductFollowupRunReadBased(t *testing.T) {
	sha := func(c string) string { return strings.Repeat(c, 64) }
	issued := func(p *server.E2HTTPFilePolicy) {
		p.RunRef, p.PolicyRef = "run-"+liveJob, "policy-"+liveJob
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Credential: server.E2HTTPFilePin{File: "account-a.json", SHA256: sha("e")}},
			{Label: "tester-b", Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: sha("f")}}}
	}
	// 제품이 읽기 기반 후속 검토를 발급할 때 싣는 규칙과 같은 모양이다(programReadRules): 신원 GET과 객체 조회 GET 하나.
	objectReview := func(paths ...string) func(*server.E2HTTPFilePolicy) {
		return func(p *server.E2HTTPFilePolicy) {
			issued(p)
			base := p.Rules[0]
			rule := func(ref, purpose, path string) server.E2HTTPFileRule {
				return server.E2HTTPFileRule{Ref: ref, Purpose: purpose, Origin: base.Origin, ConnectIP: base.ConnectIP, TLSSPKISHA256: base.TLSSPKISHA256,
					PathPrefix: path, PathScopeRef: ref + "-path", Methods: []string{"GET"},
					ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}}
			}
			p.Rules = append(p.Rules, rule("e3-identity", e2proxy.PurposeE3Identity, "/api/me"))
			for i, path := range paths {
				ref := "e3-object"
				if i > 0 {
					ref = "e3-object-" + strings.Repeat("x", i)
				}
				p.Rules = append(p.Rules, rule(ref, e2proxy.PurposeE3ObjectRead, path))
			}
		}
	}
	var digest [32]byte
	copy(digest[:], strings.Repeat("\x5a", 32))
	verdict := productFollowupVerdict{TaskID: 9, ResourceType: "order", Value: oracle.Confirmed, RecordIntact: true,
		Binding: db.ProductBinding{JobRef: liveJob, RunRef: "run-" + liveJob, E2PolicyRef: "policy-" + liveJob,
			Policy: db.ProductPolicySource{DigestSHA256: digest}}}
	recorded := server.AccessReviewDirection{Direction: followup.DirectionObservation, OwnerLabel: "tester-b", CrossLabel: "tester-a",
		DeclarationDigest: hex.EncodeToString(digest[:])}
	found := func(d server.AccessReviewDirection) productFollowupDirectionReader {
		return func(_ context.Context, task int64) (server.AccessReviewDirection, bool, error) {
			if task != verdict.TaskID {
				return server.AccessReviewDirection{}, false, errors.New("다른 task를 물음")
			}
			return d, true, nil
		}
	}
	absent := func(context.Context, int64) (server.AccessReviewDirection, bool, error) {
		return server.AccessReviewDirection{}, false, nil
	}

	// 읽기 기반 후속 검토 회차: 객체 경로와 실행 행의 방향·라벨이 그대로 실린다.
	runs, _ := liveRunFixtureWith(t, nil, objectReview("/api/orders/17"))
	got, err := productFollowupRunReadBased(runs, found(recorded))(t.Context(), verdict)
	if err != nil || got == nil || got.Direction != followup.DirectionObservation || got.OwnerLabel != "tester-b" || got.CrossLabel != "tester-a" ||
		len(got.ObjectPaths) != 1 || got.ObjectPaths[0] != "/api/orders/17" || got.RolesSwapped {
		t.Fatalf("읽기 기반 실행 기록: %+v %v", got, err)
	}
	// 대상 응답의 소유자 칸을 보고 역할을 바꾼 비교(후보 162)는 그 표시도 싣는다(계획이 뒤집은 짝을 받는 조건).
	swappedRecord := recorded
	swappedRecord.RolesSwapped = true
	if got, err := productFollowupRunReadBased(runs, found(swappedRecord))(t.Context(), verdict); err != nil || got == nil || !got.RolesSwapped {
		t.Fatalf("역할을 바꾼 실행 기록: %+v %v", got, err)
	}
	// 실행 행이 없거나 방향 칸이 빈 옛 실행: 방향 없이 돌려줘 계획이 original_request_unavailable로 거절한다.
	got, err = productFollowupRunReadBased(runs, absent)(t.Context(), verdict)
	if err != nil || got == nil || got.Direction != "" || got.OwnerLabel != "" || len(got.ObjectPaths) != 1 {
		t.Fatalf("방향 없는 실행 기록: %+v %v", got, err)
	}
	// 객체 조회 규칙이 둘이면 둘 다 싣는다(원래 객체를 모르므로 계획이 거절한다).
	two, _ := liveRunFixtureWith(t, nil, objectReview("/api/orders/17", "/api/orders/18"))
	if got, err = productFollowupRunReadBased(two, found(recorded))(t.Context(), verdict); err != nil || got == nil || len(got.ObjectPaths) != 2 {
		t.Fatalf("객체 조회 규칙 둘: %+v %v", got, err)
	}
	// 표식 확정 회차(객체 조회 규칙 없음): 읽기 기반 기록이 없고 실행 행도 읽지 않는다.
	marker, _ := liveRunFixtureWith(t, nil, issued)
	asked := false
	got, err = productFollowupRunReadBased(marker, func(context.Context, int64) (server.AccessReviewDirection, bool, error) {
		asked = true
		return recorded, true, nil
	})(t.Context(), verdict)
	if err != nil || got != nil || asked {
		t.Fatalf("표식 확정 회차: %+v %v asked=%v", got, err, asked)
	}

	for name, tc := range map[string]struct {
		direction productFollowupDirectionReader
		edit      func(*productFollowupVerdict)
	}{
		// 실행 행의 선언 digest가 판정 행 결속과 다르면 이 회차의 기록이 아니다.
		"declaration digest differs": {direction: found(server.AccessReviewDirection{Direction: followup.DirectionObservation,
			OwnerLabel: "tester-b", CrossLabel: "tester-a", DeclarationDigest: sha("0")})},
		"direction read fails": {direction: func(context.Context, int64) (server.AccessReviewDirection, bool, error) {
			return server.AccessReviewDirection{}, false, errors.New("db")
		}},
		"no direction reader": {},
		"task differs":        {direction: absent, edit: func(v *productFollowupVerdict) { v.TaskID = 8 }},
		"run ref differs":     {direction: absent, edit: func(v *productFollowupVerdict) { v.Binding.RunRef = "run-other" }},
		"e2 policy differs":   {direction: absent, edit: func(v *productFollowupVerdict) { v.Binding.E2PolicyRef = "policy-other" }},
		"other job":           {direction: absent, edit: func(v *productFollowupVerdict) { v.Binding.JobRef = "job-other" }},
	} {
		t.Run(name, func(t *testing.T) {
			v := verdict
			if tc.edit != nil {
				tc.edit(&v)
			}
			if got, err := productFollowupRunReadBased(runs, tc.direction)(t.Context(), v); err == nil {
				t.Fatalf("받음: %+v", got)
			}
		})
	}
}

// 원본 읽기는 읽기 기반 기록을 Source에 그대로 싣고, 그 기록을 읽지 못하면 계획을 만들지 않는다. 표식 확정 회차의 Source는
// 지금과 같다(ReadBased 없음).
func TestProductFollowupSourceCarriesReadBasedRecord(t *testing.T) {
	runs, v, _ := followupSourceFixture(t)
	accounts := func(context.Context, productFollowupVerdict) (map[string]string, error) {
		return map[string]string{"tester-a": "sha-a", "tester-b": "sha-b"}, nil
	}
	record := &followup.ReadBasedSource{Direction: followup.DirectionDeclaration, OwnerLabel: "tester-a", CrossLabel: "tester-b", ObjectPaths: []string{"/notes/7"}}
	src, reason := productFollowupSource(t.Context(), runs, v, accounts, func(_ context.Context, got productFollowupVerdict) (*followup.ReadBasedSource, error) {
		if got.TaskID != v.TaskID || got.Binding.JobRef != v.Binding.JobRef {
			t.Errorf("다른 판정 행으로 물음: %+v", got)
		}
		return record, nil
	})
	if reason != "" || src.ReadBased != record {
		t.Fatalf("읽기 기반 기록이 실리지 않음: %q %+v", reason, src.ReadBased)
	}
	marker, reason := productFollowupSource(t.Context(), runs, v, accounts, func(context.Context, productFollowupVerdict) (*followup.ReadBasedSource, error) {
		return nil, nil
	})
	if reason != "" || marker.ReadBased != nil {
		t.Fatalf("표식 확정 회차의 원본: %q %+v", reason, marker.ReadBased)
	}
	if _, reason := productFollowupSource(t.Context(), runs, v, accounts, func(context.Context, productFollowupVerdict) (*followup.ReadBasedSource, error) {
		return nil, errors.New("실행 기록을 읽지 못함")
	}); reason != followup.ReasonOriginalRequestUnavailable {
		t.Fatalf("기록을 못 읽었는데 사유 %q", reason)
	}
}

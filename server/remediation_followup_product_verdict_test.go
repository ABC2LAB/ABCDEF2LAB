package server

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/oracle"
)

func TestReadFollowupProductVerdictUsesVerifiedProductIssuance(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	task := productListTask(t, s.m.pg)
	confirmed := storeProductVerdictKind(t, s.m.pg, task, "document", "revision-1", oracle.Confirmed)
	unconfirmed := storeProductVerdictKind(t, s.m.pg, task, "note", "revision-1", oracle.Undecidable)
	got, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, task, confirmed.VerdictID, productListJob)
	if err != nil || got.Value != oracle.Confirmed || got.ResourceType != "document" ||
		got.Binding.JobRef != productListJob || got.Binding.RunRef != "product-run-list" ||
		got.Binding.Policy.DigestSHA256 != productListDeclaration() {
		t.Fatalf("confirmed product source: %+v, %v", got, err)
	}
	for name, tc := range map[string]struct {
		task, verdict int64
		job           string
	}{
		"other job":       {task, confirmed.VerdictID, "job-other"},
		"undecidable":     {task, unconfirmed.VerdictID, productListJob},
		"other task":      {task + 1, confirmed.VerdictID, productListJob},
		"missing verdict": {task, confirmed.VerdictID + unconfirmed.VerdictID + 100, productListJob},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, tc.task, tc.verdict, tc.job); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
				t.Fatalf("unexpected source: %v", err)
			}
		})
	}
	seal := db.SealCheckRecord{Limit: 128, TaskID: task, RunRef: "product-run-list",
		Head: db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 12,
			MAC: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"},
		Checks: []db.SealCheck{{Sequence: 12,
			MAC: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Included: false}}}
	if err := s.m.pg.RecordSealCheck(t.Context(), seal); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, task, confirmed.VerdictID, productListJob); !errors.Is(err, ErrFollowupProductVerdictUnavailable) {
		t.Fatalf("seal inclusion failure promoted: %v", err)
	}
}

// storeJudgedProductVerdict는 실제 판정기가 낸 판정(값·세 검사·사유)을 그대로 제품 판정으로 저장한다. 사유를 손으로 고르면
// 판정기 갈래(표식·읽기 기반·기능 수준)마다 다른 사유를 읽는 쪽이 받는지 못 본다(12/8 실제 회차: 읽기 기반 확정이 진위 실패로 읽힘).
func storeJudgedProductVerdict(t *testing.T, pg *db.DB, taskID int64, kind string, judged oracle.OracleVerdict) db.ProductVerdictResult {
	t.Helper()
	v := db.ProductVerdict{TaskID: taskID,
		Binding: db.ProductBinding{JobRef: productListJob, RunRef: "product-run-list", E2PolicyRef: "e2-policy-synthetic", GenerationRef: "generation-synthetic",
			InstanceRef: "instance-synthetic", Policy: db.ProductPolicySource{Ref: "declaration-" + productListJob,
				DigestSHA256: productListDeclaration(), TargetApprovalRevision: "revision-1"}},
		Checkpoint:   &db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 12, MAC: strings.Repeat("c", 64)},
		ResourceType: kind, ResourceRef: kind + ":" + strings.Repeat("b", 64), ModelTag: "synthetic-model",
		Value: judged.Value, PolicyCheck: judged.PolicyCheck, IdentityCheck: judged.IdentityCheck, DataCheck: judged.DataCheck,
		OracleReasons: judged.ReasonCodes, ProductReasons: []string{}, CandidateRefs: []string{"candidate-1"},
		Evidence:   []db.ProductEvidence{{CallRef: "call-" + kind, AttemptID: "attempt-" + kind, Sequence: 1}},
		ObservedAt: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)}
	out, err := pg.RecordProductVerdict(t.Context(), v)
	if err != nil || !out.Created {
		t.Fatal("제품 판정 저장", err)
	}
	return out
}

// 판정기 갈래마다 확정 판정의 사유가 다르다(표식: 데이터 일치, 읽기 기반: 소유자 데이터 노출, 기능 수준: 관리자 데이터 노출). 저장이
// 받은 확정 판정은 판정 읽기(이행점검 원본·판정 상세·목록이 쓰는 verifyProductVerdictDetail)도 진위 통과로 읽어야 한다.
func TestProductVerdictReadersAcceptEveryOracleConfirmation(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	task := productListTask(t, s.m.pg)
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	policy := oracle.PolicyAssertion{ExpectedAccess: oracle.AccessDeny, Sharing: oracle.ResolvedNone, Delegation: oracle.ResolvedNone,
		HasRegisteredSource: true, HintMatchesCanonical: true, ValidFrom: at.Add(-time.Hour), ValidUntil: at.Add(time.Hour)}
	subjects := oracle.SubjectContext{OwnerStatus: oracle.SubjectVerified, EvaluatedStatus: oracle.SubjectVerified, OwnerRef: "subject-a", EvaluatedRef: "subject-b"}
	read := oracle.EvaluateRead(oracle.ReadCase{Policy: policy,
		Subjects: oracle.ReadSubjects{Subjects: subjects, OwnerMember: oracle.StateYes, CrossMember: oracle.StateYes, SessionBound: oracle.StateYes},
		Facts: oracle.ReadFacts{SameObject: oracle.StateYes, OwnerNormal: oracle.StateYes, Ownership: oracle.StateYes, CrossOpened: oracle.StateYes,
			CrossOwnerIsOwner: oracle.StateYes, OwnerDataMatch: oracle.StateYes, AnonymousDenied: oracle.StateYes, ReflectionExcluded: oracle.StateYes,
			TemplateExcluded: oracle.StateYes, ErrorExcluded: oracle.StateYes, AuditComplete: oracle.StateYes}}, at)
	function := oracle.EvaluateVertical(oracle.VerticalCase{
		Policy: oracle.FunctionPolicy{MemberAccess: oracle.AccessDeny, Exception: oracle.ResolvedNone, ReadOnly: true, HasRegisteredSource: true,
			HintMatchesCanonical: true, ValidFrom: at.Add(-time.Hour), ValidUntil: at.Add(time.Hour)},
		Subjects: oracle.RoleSubjects{PrivilegedStatus: oracle.SubjectVerified, UnprivilegedStatus: oracle.SubjectVerified, PrivilegedRef: "subject-admin",
			UnprivilegedRef: "subject-member", PrivilegedRoleAdmin: oracle.StateYes, UnprivilegedRoleMember: oracle.StateYes, SessionBound: oracle.StateYes},
		Facts: oracle.VerticalFacts{SameFunction: oracle.StateYes, AdminNormal: oracle.StateYes, UnprivilegedOpened: oracle.StateYes,
			AdminDataMatch: oracle.StateYes, AnonymousDenied: oracle.StateYes, TemplateExcluded: oracle.StateYes, ErrorExcluded: oracle.StateYes,
			AuditComplete: oracle.StateYes}}, at)
	for kind, judged := range map[string]oracle.OracleVerdict{"read_object": read, "admin_function": function} {
		if judged.Value != oracle.Confirmed {
			t.Fatalf("%s: 합성 입력이 확정이 아님: %+v", kind, judged)
		}
		stored := storeJudgedProductVerdict(t, s.m.pg, task, kind, judged)
		got, err := ReadFollowupProductVerdict(t.Context(), s.m.pg.DB, task, stored.VerdictID, productListJob)
		if err != nil || got.Value != oracle.Confirmed || got.ResourceType != kind {
			t.Fatalf("%s(사유 %v): 이행점검 원본으로 못 읽음: %+v %v", kind, judged.ReasonCodes, got, err)
		}
	}
}

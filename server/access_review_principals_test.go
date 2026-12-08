package server

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

// 결정안 §1: 관찰 방향 후속 회차의 지도·판정 목록은 동결 짝을 뒤집은 주체로 보이고, 동결 짝과 맞지 않는 기록은 보이지 않는다.
func TestAccessReviewPrincipalsApply(t *testing.T) {
	frozen := &diagnosisprep.ProductPolicySource{Present: true, SHA256: "s", OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}
	cases := map[string]struct {
		p            accessReviewPrincipals
		owner, cross string
		ok           bool
	}{
		"no record":             {accessReviewPrincipals{}, "tester-a", "tester-b", true},
		"declaration":           {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionDeclaration, owner: "tester-a", cross: "tester-b", declarationDigest: "s"}, "tester-a", "tester-b", true},
		"observation same":      {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-a", cross: "tester-b", declarationDigest: "s"}, "tester-a", "tester-b", true},
		"observation reversed":  {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-b", cross: "tester-a", declarationDigest: "s"}, "tester-b", "tester-a", true},
		"different declaration": {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-b", cross: "tester-a", declarationDigest: "other"}, "", "", false},
		// 선언 방향 기록이 뒤집힌 짝이면 기록과 동결본이 어긋난 것이다. 선언 digest는 맞춰 두어 라벨 짝 대조만으로 걸리는지 본다
		// (#1175 민준 리뷰).
		"declaration reversed": {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionDeclaration, owner: "tester-b", cross: "tester-a", declarationDigest: "s"}, "", "", false},
		"outside pair":         {accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-c", cross: "tester-a", declarationDigest: "s"}, "", "", false},
		"broken record":        {accessReviewPrincipals{broken: true}, "", "", false},
	}
	for name, tc := range cases {
		got, ok := tc.p.apply(frozen)
		if ok != tc.ok {
			t.Errorf("%s: ok=%v", name, ok)
			continue
		}
		if ok && (got.OwnerAccountLabel != tc.owner || got.CrossAccountLabel != tc.cross || got.SHA256 != frozen.SHA256 || !got.Present) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if frozen.OwnerAccountLabel != "tester-a" || frozen.CrossAccountLabel != "tester-b" {
		t.Fatal("동결본 원본을 고침")
	}
	// 동결본이 없거나 읽지 못했으면 부르는 쪽 검사(선언 없음·원본 미확인)에 맡긴다.
	observed := accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-b", cross: "tester-a"}
	if got, ok := observed.apply(nil); !ok || got != nil {
		t.Fatal("동결본 없음 처리")
	}
	if got, ok := observed.apply(&diagnosisprep.ProductPolicySource{}); !ok || got.Present {
		t.Fatal("선언 없음 처리")
	}
}

// 이행점검 준비가 읽는 방향 기록: 칸이 일부만 있는 기록은 "기록 없음"이 아니라 오류다(저장소 CHECK가 막는 행이라 DB 시험으로는
// 닿지 않는다).
func TestAccessReviewPrincipalsReadDirection(t *testing.T) {
	if d, found, err := (accessReviewPrincipals{broken: true}).readDirection(); !errors.Is(err, ErrAccessReviewDirection) || found || d != (AccessReviewDirection{}) {
		t.Fatalf("일부만 있는 기록: %+v %v %v", d, found, err)
	}
	if d, found, err := (accessReviewPrincipals{}).readDirection(); err != nil || found || d != (AccessReviewDirection{}) {
		t.Fatalf("기록 없음: %+v %v %v", d, found, err)
	}
	p := accessReviewPrincipals{present: true, direction: report.AccessReadDirectionObservation, owner: "tester-b", cross: "tester-a", declarationDigest: "s"}
	want := AccessReviewDirection{Direction: report.AccessReadDirectionObservation, OwnerLabel: "tester-b", CrossLabel: "tester-a", DeclarationDigest: "s"}
	if d, found, err := p.readDirection(); err != nil || !found || d != want {
		t.Fatalf("기록 있음: %+v %v %v", d, found, err)
	}
}

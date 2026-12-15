package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/oracle"
)

// 보이는 접근통제 분류(결정안 unauthenticated-owner-data-decision §3·§7): 인증 없이 열림 사유가 있는 판정은 보고서 항목 딱지·
// 분류별 집계·제품 확정 집계 어디에서도 BOLA로 보이거나 세지 않는다. 기대 표 하나(testdata/access_class_shown.json)를 작업대
// 시험(candidate-verification.test.tsx)도 같이 읽어서, 한 곳만 빠뜨리면 그곳 시험이 깨진다.

type accessShownClassJSON struct {
	Class                 string `json:"class"`
	DirectObjectReference bool   `json:"direct_object_reference"`
	Source                string `json:"source"`
}

func (c accessShownClassJSON) class() DiagnosticAccessClass {
	return DiagnosticAccessClass{Class: c.Class, DirectObjectReference: c.DirectObjectReference, Source: c.Source}
}

type accessShownTable struct {
	AnonymousReason string   `json:"anonymous_reason"`
	BOLALabels      []string `json:"bola_labels"`
	Cases           []struct {
		Name             string               `json:"name"`
		Base             accessShownClassJSON `json:"base"`
		OracleValue      string               `json:"oracle_value"`
		AssessmentReason string               `json:"assessment_reason"`
		OracleReasons    []string             `json:"oracle_reasons"`
		Shown            accessShownClassJSON `json:"shown"`
		Label            string               `json:"label"`
		Text             string               `json:"text"`
	} `json:"cases"`
}

func readAccessShownTable(t *testing.T) accessShownTable {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "access_class_shown.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table accessShownTable
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 {
		t.Fatal("기대 표가 비었음")
	}
	return table
}

func TestAccessAnonymousOpenReasonMatchesOracle(t *testing.T) {
	table := readAccessShownTable(t)
	if AccessAnonymousOpenReason != string(oracle.ReasonObjectAnonymousOwnerDataExposed) || table.AnonymousReason != AccessAnonymousOpenReason {
		t.Fatalf("인증 없이 열림 사유가 어긋남: report=%q oracle=%q 표=%q", AccessAnonymousOpenReason,
			oracle.ReasonObjectAnonymousOwnerDataExposed, table.AnonymousReason)
	}
	if !oracle.KnownReason(oracle.ReasonObjectAnonymousOwnerDataExposed) || !AccessOracleReasonKnown(AccessAnonymousOpenReason) {
		t.Fatal("받는 어휘에 인증 없이 열림 사유가 없음")
	}
	bola := []string{DiagnosticAccessClass{Class: AccessClassBOLA}.Label(), DiagnosticAccessClass{Class: AccessClassBOLA, DirectObjectReference: true}.Label()}
	if !slices.Equal(bola, table.BOLALabels) {
		t.Fatalf("표의 BOLA 딱지가 보고서와 다름: %q", table.BOLALabels)
	}
	if AccessClassShown(nil, []string{AccessAnonymousOpenReason}) != nil {
		t.Fatal("접근통제 후보가 아닌데 분류가 생김")
	}
}

func TestAccessClassShownTable(t *testing.T) {
	table := readAccessShownTable(t)
	for _, c := range table.Cases {
		t.Run(c.Name, func(t *testing.T) {
			base := c.Base.class()
			if !base.Valid() {
				t.Fatalf("표의 결속 분류가 유효하지 않음: %+v", base)
			}
			shown := AccessClassShown(&base, c.OracleReasons)
			if *shown != c.Shown.class() || shown.Label() != c.Label || shown.Text() != c.Text {
				t.Fatalf("보이는 분류 = %+v %q %q, 기대 %+v %q %q", *shown, shown.Label(), shown.Text(), c.Shown.class(), c.Label, c.Text)
			}
			anonymous := slices.Contains(c.OracleReasons, table.AnonymousReason)
			bolaLabel := slices.Contains(table.BOLALabels, shown.Label())
			if anonymous && bolaLabel || !anonymous && base.Class == AccessClassBOLA && !bolaLabel || anonymous != (shown.Class == AccessClassAnonymousOpen) {
				t.Fatalf("인증 없이 열림 여부와 BOLA 딱지가 맞지 않음: %+v", *shown)
			}
			if base != c.Base.class() {
				t.Fatal("결속 분류를 바꿈")
			}
			if c.OracleValue != "confirmed" {
				return
			}
			// 보고서 항목 딱지·HTML·DOCX·분류별 집계
			in := accessReportFixture()
			e := &in.Entries[0]
			e.Access = &base
			if base.Class == AccessClassBFLA {
				e.VulnClass = "bfla"
				e.AccessReview = &DiagnosticAccessReview{FollowupTaskID: 43, PolicyChoice: "admin_only", PolicyOrigin: AccessPolicyOriginOperator,
					PolicyReadOnly: true, PolicyStatedBy: "ARTEX", PolicyStatedAt: e.AccessReview.PolicyStatedAt, Recorded: true}
			}
			e.LatestVerification.AccessResult = &DiagnosticAccessResult{OracleValue: c.OracleValue, TargetObserved: true, TargetSent: true,
				OracleReasons: c.OracleReasons, ProductReasons: []string{}}
			if got := e.AccessShown(); got == nil || *got != c.Shown.class() {
				t.Fatalf("항목에 보이는 분류 = %+v", got)
			}
			prepared, err := PrepareDiagnostic(in)
			if err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, count := range prepared.AccessClassCounts {
				if count.Label == c.Label && count.Confirmed == 1 {
					found = true
				}
				if anonymous && slices.Contains(table.BOLALabels, count.Label) && count.Confirmed != 0 {
					t.Fatalf("인증 없이 열림 확정이 BOLA 집계에 들어감: %+v", prepared.AccessClassCounts)
				}
			}
			if !found {
				t.Fatalf("분류별 집계에 %q 확정 1건이 없음: %+v", c.Label, prepared.AccessClassCounts)
			}
			html, err := DiagnosticHTML(in)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := DiagnosticDOCX(in)
			if err != nil {
				t.Fatal(err)
			}
			word := string(readWord(t, doc)["word/document.xml"])
			for name, got := range map[string]string{"HTML": string(html), "DOCX": word} {
				if !strings.Contains(got, NoMiddleDot(c.Text)) {
					t.Errorf("%s에 %q 없음", name, c.Text)
				}
				if anonymous && strings.Contains(got, NoMiddleDot("BOLA(객체 수준 권한 위반) · 세부 IDOR(직접 객체 참조) — 재현 검증이")) {
					t.Errorf("%s가 인증 없이 열림 확정을 BOLA 딱지로 보임", name)
				}
				// 비교 방향 줄: 인증 없이 열림은 그리지 않고(#1218 재상님 확정), BOLA 결속(방향 기록 있음)은 그대로 그린다.
				if want := base.Class == AccessClassBOLA && !anonymous; strings.Contains(got, "비교한 계정 방향") != want {
					t.Errorf("%s의 비교한 계정 방향 줄: 있음=%t 기대=%t", name, !want, want)
				}
			}
			if anonymous && (e.AccessDirectionText() != "" || e.AccessReview.DirectionText() == "") {
				t.Fatal("인증 없이 열림 항목의 방향 기록을 지웠거나 줄을 그림")
			}
			// 제품 E③ 확정 집계(유형별)
			product := accessReportFixture()
			resource := "book"
			if base.Class == AccessClassBFLA {
				resource = ProductFunctionResourceType
			}
			product.ProductConfirmed = []DiagnosticProductConfirmation{{VerdictID: "7", ResourceType: resource, EvidenceCalls: 3,
				OracleReasons: c.OracleReasons}}
			preparedProduct, err := PrepareDiagnostic(product)
			if err != nil {
				t.Fatal(err)
			}
			if preparedProduct.ByType["제품 접근통제 "+c.Label] != 1 {
				t.Fatalf("제품 확정 유형 집계에 %q가 없음: %v", c.Label, preparedProduct.ByType)
			}
			for _, label := range table.BOLALabels {
				if anonymous && preparedProduct.ByType["제품 접근통제 "+label] != 0 {
					t.Fatalf("인증 없이 열림 제품 확정이 BOLA로 셈: %v", preparedProduct.ByType)
				}
			}
		})
	}
}

// 인증 없이 열림 분류는 결속 칸에 쓰지 않는다: 결속 분류 검사는 bola·bfla만 받는다(결속은 판정 전 비교 방식 기록이다).
func TestAccessClassAnonymousOpenNotABinding(t *testing.T) {
	for _, source := range []string{AccessClassFromCandidate, AccessClassFromProgram} {
		if (DiagnosticAccessClass{Class: AccessClassAnonymousOpen, Source: source}).Valid() {
			t.Fatalf("보이는 분류가 결속 분류로 받아짐(%s)", source)
		}
	}
	review := DiagnosticAccessReview{FollowupTaskID: 1, PolicyChoice: "owner_only", PolicyOrigin: AccessPolicyOriginOperator,
		PolicyStatedBy: "ARTEX", PolicyStatedAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), Recorded: true}
	if review.Valid(DiagnosticAccessClass{Class: AccessClassAnonymousOpen, Source: AccessClassFromProgram}) {
		t.Fatal("보이는 분류로 적용 정책 검사가 통과함")
	}
}

// e3/v1이 아닌 판정 근거 시도에 붙은 결과 사유로는 보이는 분류를 바꾸지 않는다(Prepare가 그런 입력을 거부하지만, AccessShown은
// 준비 전 항목에도 불린다).
func TestAccessShownOnlyFromAccessReviewResult(t *testing.T) {
	base := DiagnosticAccessClass{Class: AccessClassBOLA, DirectObjectReference: true, Source: AccessClassFromProgram}
	result := &DiagnosticAccessResult{OracleValue: "confirmed", TargetObserved: true, TargetSent: true,
		OracleReasons: []string{AccessAnonymousOpenReason}, ProductReasons: []string{}}
	for method, want := range map[string]string{"e3/v1": AccessClassAnonymousOpen, "selected/llm-v1": AccessClassBOLA} {
		e := DiagnosticEntry{Access: &base, LatestVerification: &DiagnosticLatestVerification{Method: method, AccessResult: result}}
		if got := e.AccessShown(); got == nil || got.Class != want {
			t.Fatalf("%s: 보이는 분류 = %+v, 기대 %s", method, got, want)
		}
	}
}

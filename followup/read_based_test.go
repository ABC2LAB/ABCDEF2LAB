package followup

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// 결정안 docs/remediation-followup-read-based-decision.md §5의 ②재현 입력·④판정 시험이다(합성 입력).

// readDeclaration은 읽기 기반 비교가 되는 선언이다: 책(생성 선언도 있는 종류), 주문(조회 전용), 보고서(객체 ID가 질의 값),
// 차량별 접수(조회 전용·배열 응답). 선언 종류는 이름 오름차순이어야 한다.
func readDeclaration() e3contract.Declaration {
	d := bookDeclaration()
	d.Types[0].Read.OwnerPath = "owner"
	d.Types = append(d.Types,
		e3contract.TypeDeclaration{Type: "order", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"payment.card_number"},
			Read: e3contract.ReadSpec{PathTemplate: "/orders/{id}", DataPath: ".", OwnerPath: "user.email"}},
		e3contract.TypeDeclaration{Type: "report", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"problem_details"},
			Read: e3contract.ReadSpec{PathTemplate: "/reports", IDQuery: "report_id", DataPath: ".", OwnerPath: "vehicle.owner.email"}},
		e3contract.TypeDeclaration{Type: "vehicle_requests", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"problem_details"},
			Read: e3contract.ReadSpec{PathTemplate: "/vehicles/{id}/requests", DataPath: ".", OwnerPath: "vehicle.owner.email",
				ItemPath: "service_requests", ItemIDField: "vehicle.vin"}})
	return d
}

// readSource는 종류 하나를 읽기 기반으로 확정한 후속 검토 실행 기록이 붙은 원본이다. 만든 객체 기록은 없다.
func readSource(t *testing.T, resourceType, direction, owner, cross string, paths ...string) Source {
	t.Helper()
	src := source(t, readDeclaration())
	src.ResourceType = resourceType
	src.Writes = nil
	src.ReadBased = &ReadBasedSource{Direction: direction, OwnerLabel: owner, CrossLabel: cross, ObjectPaths: paths}
	return src
}

func readCurrent() Current {
	return Current{Accounts: map[string]string{"acct-a": "rev-a1", "acct-b": "rev-b1"},
		Allows: func(method, path string) bool {
			return method == "GET" && (path == "/me" || strings.HasPrefix(path, "/books/v1/") || strings.HasPrefix(path, "/orders/") ||
				strings.HasPrefix(path, "/vehicles/") || path == "/reports")
		}}
}

// 시험 1: 원래 객체와 계정 방향은 그 후보를 확정한 후속 검토 실행 기록에서 온다. 방향이 observation이면 선언 짝을 뒤집은 라벨을
// 그대로 쓴다.
func TestPrepareReadBasedUsesReviewExecutionRecord(t *testing.T) {
	src := readSource(t, "book", DirectionObservation, "acct-b", "acct-a", "/books/v1/quartz-atlas_2")
	plan, reason := Prepare(src, readCurrent())
	if reason != "" {
		t.Fatal(reason)
	}
	if !plan.ReadBased || plan.OwnerLabel != "acct-b" || plan.CrossLabel != "acct-a" || plan.OwnerRevision != "rev-b1" || plan.CrossRevision != "rev-a1" ||
		plan.ObjectID != "quartz-atlas_2" || plan.Path != "/books/v1/quartz-atlas_2" ||
		plan.MarkerField != "" || plan.Read.OwnerPath != "owner" || len(plan.OwnerOnlyFields) != 1 || plan.OwnerOnlyFields[0] != "secret" ||
		plan.Identity.Path != "/me" || plan.PolicyDigest != src.Policy.DigestSHA256 || plan.MaxRequests != MaxRequestsPerItem {
		t.Fatalf("읽기 기반 계획: %+v", plan)
	}
	for name, tc := range map[string][3]string{
		"declaration":            {DirectionDeclaration, "acct-a", "acct-b"},
		"observation same pair":  {DirectionObservation, "acct-a", "acct-b"},
		"observation other pair": {DirectionObservation, "acct-b", "acct-a"},
	} {
		plan, reason := Prepare(readSource(t, "book", tc[0], tc[1], tc[2], "/books/v1/plain"), readCurrent())
		if reason != "" || plan.OwnerLabel != tc[1] || plan.CrossLabel != tc[2] || plan.Path != "/books/v1/plain" {
			t.Errorf("%s: %q %+v", name, reason, plan)
		}
	}
	// 선언 방향으로 시작해 대상 응답의 소유자 칸을 보고 역할을 바꾼 실행(후보 162)은 실제로 비교한 뒤집은 짝으로 다시 읽는다.
	swapped := readSource(t, "book", DirectionDeclaration, "acct-b", "acct-a", "/books/v1/plain")
	swapped.ReadBased.RolesSwapped = true
	if plan, reason := Prepare(swapped, readCurrent()); reason != "" || plan.OwnerLabel != "acct-b" || plan.CrossLabel != "acct-a" ||
		plan.OwnerRevision != "rev-b1" || plan.CrossRevision != "rev-a1" {
		t.Errorf("역할을 바꾼 선언 방향: %q %+v", reason, plan)
	}
}

// 시험 5·9: 실행 기록이 없거나 동결 선언과 어긋나면 보내지 않고 original_request_unavailable이다. 계정 판·승인 범위는 지금과
// 같은 사유다. 기록은 맞는데 객체 ID에 이스케이프가 필요한 글자가 있으면 object_id_not_supported로 따로 남는다.
func TestPrepareReadBasedRefusals(t *testing.T) {
	const book = "/books/v1/quartz-atlas"
	for name, tc := range map[string]struct {
		source func(*testing.T) Source
		mutate func(*Source, *Current)
		want   string
	}{
		"no direction": {func(t *testing.T) Source { return readSource(t, "book", "", "acct-a", "acct-b", book) }, nil, ReasonOriginalRequestUnavailable},
		"unknown direction": {func(t *testing.T) Source { return readSource(t, "book", "guess", "acct-a", "acct-b", book) }, nil,
			ReasonOriginalRequestUnavailable},
		"no labels": {func(t *testing.T) Source { return readSource(t, "book", DirectionObservation, "", "", book) }, nil, ReasonOriginalRequestUnavailable},
		"reversed pair in declaration direction": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionDeclaration, "acct-b", "acct-a", book)
		}, nil,
			ReasonOriginalRequestUnavailable},
		// 역할을 바꿨다는 선언 방향 기록이 선언 짝 그대로면 기록이 어긋난 것이다(바꾼 짝은 늘 뒤집은 짝).
		"declared pair marked swapped": {func(t *testing.T) Source {
			src := readSource(t, "book", DirectionDeclaration, "acct-a", "acct-b", book)
			src.ReadBased.RolesSwapped = true
			return src
		}, nil, ReasonOriginalRequestUnavailable},
		"label outside declared pair": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-c", "acct-a", book)
		}, nil,
			ReasonOriginalRequestUnavailable},
		"same label twice": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-a", book)
		}, nil,
			ReasonOriginalRequestUnavailable},
		"no object path": {func(t *testing.T) Source { return readSource(t, "book", DirectionObservation, "acct-a", "acct-b") }, nil,
			ReasonOriginalRequestUnavailable},
		"two object paths": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book, "/books/v1/other")
		}, nil, ReasonOriginalRequestUnavailable},
		"path of another template": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/orders/17")
		}, nil,
			ReasonOriginalRequestUnavailable},
		"path with extra segment": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/books/v1/quartz/atlas")
		}, nil, ReasonOriginalRequestUnavailable},
		"path with empty id": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/books/v1/")
		}, nil,
			ReasonOriginalRequestUnavailable},
		// 실행 결속의 경로는 디코드 모양이다. 이스케이프 표기가 그대로 들어 있으면 같은 객체라고 볼 수 없다.
		"escaped path recorded": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/books/v1/quartz%20atlas")
		}, nil, ReasonOriginalRequestUnavailable},
		// 인코딩이 필요한 객체 ID는 디코드 경로에서 정준 형태로 복원되지만(TestObjectIDFromExactPath), 이행점검의 E② 정확 경로
		// 규칙으로 보낼 수 없어 계획 단계에서 거절한다. 실행 기록은 있으므로 사유가 다르다.
		"object id needs escaping": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/books/v1/quartz atlas")
		}, nil, ReasonObjectIDNotSupported},
		"object id not ascii": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", "/books/v1/책-하나")
		}, nil, ReasonObjectIDNotSupported},
		// 객체 ID 글자 검사는 기록 대조 뒤다: 방향이 없는 기록은 ID 글자와 상관없이 기록 없음으로 남는다.
		"object id needs escaping but record has no direction": {func(t *testing.T) Source {
			return readSource(t, "book", "", "acct-a", "acct-b", "/books/v1/quartz atlas")
		}, nil, ReasonOriginalRequestUnavailable},
		"type missing from frozen declaration": {func(t *testing.T) Source {
			return readSource(t, "ticket", DirectionObservation, "acct-a", "acct-b", "/tickets/1")
		}, nil, ReasonOriginalRequestUnavailable},
		"type not read comparable": {func(t *testing.T) Source {
			d := readDeclaration()
			d.Types[0].Read.OwnerPath = ""
			src := source(t, d)
			src.Writes = nil
			src.ReadBased = &ReadBasedSource{Direction: DirectionObservation, OwnerLabel: "acct-a", CrossLabel: "acct-b", ObjectPaths: []string{book}}
			return src
		}, nil, ReasonOriginalRequestUnavailable},
		"query id type": {func(t *testing.T) Source {
			return readSource(t, "report", DirectionObservation, "acct-a", "acct-b", "/reports")
		}, nil,
			ReasonOriginalRequestUnavailable},
		// 질의 ID 종류는 계정 대조보다 먼저 거절한다: 계정이 바뀌었어도 사유는 기록 없음이다(계정만 바뀐 것처럼 보이지 않게).
		"query id type with account changed": {func(t *testing.T) Source {
			return readSource(t, "report", DirectionObservation, "acct-a", "acct-b", "/reports")
		},
			func(_ *Source, c *Current) { c.Accounts["acct-b"] = "rev-b2" }, ReasonOriginalRequestUnavailable},
		"frozen declaration digest mismatch": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(s *Source, _ *Current) { s.Policy.DigestSHA256 = strings.Repeat("0", 64) }, ReasonOriginalRequestUnavailable},
		"privilege not declared same": {func(t *testing.T) Source {
			d := readDeclaration()
			d.AccountsSamePrivilege = false
			src := source(t, d)
			src.Writes = nil
			src.ReadBased = &ReadBasedSource{Direction: DirectionObservation, OwnerLabel: "acct-a", CrossLabel: "acct-b", ObjectPaths: []string{book}}
			return src
		}, nil, ReasonOriginalRequestUnavailable},
		"original account revision unknown": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(s *Source, _ *Current) { delete(s.Accounts, "acct-b") }, ReasonOriginalRequestUnavailable},
		"account changed": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(_ *Source, c *Current) { c.Accounts["acct-b"] = "rev-b2" }, ReasonAccountChanged},
		"read path out of scope": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(_ *Source, c *Current) {
				c.Allows = func(method, path string) bool { return method == "GET" && path == "/me" }
			}, ReasonScopeChanged},
		"identity path out of scope": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(_ *Source, c *Current) {
				c.Allows = func(method, path string) bool { return method == "GET" && strings.HasPrefix(path, "/books/v1/") }
			}, ReasonScopeChanged},
		"not confirmed": {func(t *testing.T) Source {
			return readSource(t, "book", DirectionObservation, "acct-a", "acct-b", book)
		},
			func(s *Source, _ *Current) { s.Verdict = oracle.Undecidable }, ReasonClassNotSupported},
	} {
		t.Run(name, func(t *testing.T) {
			src, cur := tc.source(t), readCurrent()
			if tc.mutate != nil {
				tc.mutate(&src, &cur)
			}
			plan, reason := Prepare(src, cur)
			if reason != tc.want || plan.Path != "" || plan.ReadBased {
				t.Fatalf("사유 %q(기대 %q), 계획 %+v", reason, tc.want, plan)
			}
			// 계획 API는 이 목록에 있는 사유만 운영자에게 그대로 돌려준다.
			if !slices.Contains(PlanReasons, reason) {
				t.Fatalf("사유 %s가 계획 사유 목록에 없음", reason)
			}
			// 같은 사유라도 거절한 검사는 단계 이름으로 가른다(서버 로그).
			want, ok := readRefusalSteps[name]
			if _, r, step := PrepareDetail(src, cur); !ok || r != reason || step != want {
				t.Fatalf("단계 %q, 기대 %q(표에 있음 %v)", step, want, ok)
			}
		})
	}
}

// readRefusalSteps는 TestPrepareReadBasedRefusals 경우마다 거절한 검사 이름이다.
var readRefusalSteps = map[string]string{
	"no direction":                           StepReadDirectionMissing,
	"unknown direction":                      StepReadDirectionMissing,
	"no labels":                              StepReadDirectionPairMismatch,
	"reversed pair in declaration direction": StepReadDirectionPairMismatch,
	"declared pair marked swapped":           StepReadDirectionPairMismatch,
	"label outside declared pair":            StepReadDirectionPairMismatch,
	"same label twice":                       StepReadDirectionPairMismatch,
	"no object path":                         StepReadObjectPathCount,
	"two object paths":                       StepReadObjectPathCount,
	"path of another template":               StepReadObjectPathShape,
	"path with extra segment":                StepReadObjectPathShape,
	"path with empty id":                     StepReadObjectPathShape,
	"escaped path recorded":                  StepReadObjectPathShape,
	"object id needs escaping":               StepReadObjectIDNeedsEscape,
	"object id not ascii":                    StepReadObjectIDNeedsEscape,
	"object id needs escaping but record has no direction": StepReadDirectionMissing,
	"type missing from frozen declaration":                 StepTypeNotDeclared,
	"type not read comparable":                             StepReadNotComparable,
	"query id type":                                        StepReadQueryID,
	"query id type with account changed":                   StepReadQueryID,
	"frozen declaration digest mismatch":                   StepDeclarationUnverified,
	"privilege not declared same":                          StepDeclarationPairInvalid,
	"original account revision unknown":                    StepOriginalAccountUnknown,
	"account changed":                                      StepAccountRevisionChanged,
	"read path out of scope":                               StepScopeNotAllowed,
	"identity path out of scope":                           StepScopeNotAllowed,
	"not confirmed":                                        StepVerdictNotConfirmed,
}

// 시험 8: 조회 전용 종류(생성 선언 없음)와 배열 응답 종류도 읽기 기반으로 확정됐으면 계획이 만들어진다. 표식 확정으로는 여전히
// 계획이 없다(조회 전용 종류는 class_not_supported).
func TestPrepareReadBasedOpensReadOnlyAndArrayKinds(t *testing.T) {
	order, reason := Prepare(readSource(t, "order", DirectionDeclaration, "acct-a", "acct-b", "/orders/17"), readCurrent())
	if reason != "" || !order.ReadBased || order.Path != "/orders/17" || order.ObjectID != "17" || order.Read.OwnerPath != "user.email" ||
		len(order.OwnerOnlyFields) != 1 || order.OwnerOnlyFields[0] != "payment.card_number" {
		t.Fatalf("조회 전용 종류: %q %+v", reason, order)
	}
	requests, reason := Prepare(readSource(t, "vehicle_requests", DirectionObservation, "acct-b", "acct-a", "/vehicles/VIN-7/requests"), readCurrent())
	if reason != "" || !requests.ReadBased || requests.ObjectID != "VIN-7" || requests.Read.ItemPath != "service_requests" ||
		requests.Read.ItemIDField != "vehicle.vin" {
		t.Fatalf("배열 응답 종류: %q %+v", reason, requests)
	}
	marker := readSource(t, "order", DirectionDeclaration, "acct-a", "acct-b", "/orders/17")
	marker.ReadBased = nil
	if _, reason := Prepare(marker, readCurrent()); reason != ReasonClassNotSupported {
		t.Fatalf("조회 전용 종류의 표식 계획 사유 %q", reason)
	}
}

func readPlan(t *testing.T) Plan {
	t.Helper()
	plan, reason := Prepare(readSource(t, "book", DirectionObservation, "acct-b", "acct-a", "/books/v1/quartz-atlas"), readCurrent())
	if reason != "" {
		t.Fatal(reason)
	}
	return plan
}

// readEvidence는 소유 계정이 객체를 정상 조회해 소유자 칸이 소유 계정이고 소유자 전용 칸을 읽은 실행 사실이다. 교차 계정 조회는
// 시험마다 채운다.
func readEvidence() Evidence {
	e := goodEvidence()
	e.Owner = Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "digest-owner-data", OwnerMatches: true}
	return e
}

// 시험 2·3·4: 고쳐짐은 소유 계정 조회가 여전히 성공하고(소유자 칸 확인 포함) 교차 계정 조회가 막혔을 때만이다. 소유 계정 조회가
// 실패하면 교차가 거부여도 확인 못 함이다.
func TestJudgeReadBased(t *testing.T) {
	plan := readPlan(t)
	recheck := Identity{Step: okStep(200), Matches: true}
	denied := func(status int) Read { return Read{Step: okStep(status), Normal: oracle.StateNo} }
	exposed := Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "digest-owner-data", OwnerMatches: true}
	for name, tc := range map[string]struct {
		edit            func(*Evidence)
		outcome, reason string
	}{
		"cross denied 403":       {func(e *Evidence) { e.Cross, e.CrossRecheck = denied(403), &recheck }, Fixed, ReasonCrossReadDenied},
		"cross denied 404":       {func(e *Evidence) { e.Cross, e.CrossRecheck = denied(404), &recheck }, Fixed, ReasonCrossReadDenied},
		"cross reads owner data": {func(e *Evidence) { e.Cross = exposed }, Reproduced, ReasonCrossReadExposed},
		// 소유 계정 조회 실패: 교차가 거부여도 고쳐짐이 아니다.
		"owner 404": {func(e *Evidence) { e.Owner, e.Cross, e.CrossRecheck = denied(404), denied(403), &recheck }, Inconclusive, ReasonObjectMissing},
		"owner 410": {func(e *Evidence) { e.Owner, e.Cross, e.CrossRecheck = denied(410), denied(403), &recheck }, Inconclusive, ReasonObjectMissing},
		"owner 403": {func(e *Evidence) { e.Owner, e.Cross, e.CrossRecheck = denied(403), denied(403), &recheck }, Inconclusive, ReasonOwnerReadFailed},
		"owner 500": {func(e *Evidence) {
			e.Owner, e.Cross, e.CrossRecheck = Read{Step: okStep(500)}, denied(403), &recheck
		}, Inconclusive, ReasonTargetError},
		"owner not sent": {func(e *Evidence) { e.Owner, e.Cross, e.CrossRecheck = Read{}, denied(403), &recheck }, Inconclusive, ReasonRequestNotSent},
		// 소유 계정 조회는 2xx인데 그 객체가 여전히 소유 계정 것인지 확인하지 못했다.
		"owner field is someone else": {func(e *Evidence) {
			e.Owner.OwnerMatches = false
			e.Cross, e.CrossRecheck = denied(403), &recheck
		}, Inconclusive, ReasonProtectedDataUncomparable},
		"owner only fields unreadable": {func(e *Evidence) {
			e.Owner.FieldPresent, e.Owner.FieldDigest = false, ""
			e.Cross, e.CrossRecheck = denied(403), &recheck
		}, Inconclusive, ReasonProtectedDataUncomparable},
		"owner response not normal": {func(e *Evidence) {
			e.Owner.Normal = oracle.StateUnknown
			e.Cross, e.CrossRecheck = denied(403), &recheck
		}, Inconclusive, ReasonProtectedDataUncomparable},
		// 교차 계정이 2xx를 받았지만 소유 계정의 객체 데이터라고 볼 수 없다.
		"cross 200 other owner": {func(e *Evidence) {
			e.Cross = exposed
			e.Cross.OwnerMatches = false
		}, Inconclusive, ReasonCrossResponseAmbiguous},
		"cross 200 other data": {func(e *Evidence) {
			e.Cross = exposed
			e.Cross.FieldDigest = "digest-other-data"
		}, Inconclusive, ReasonCrossResponseAmbiguous},
		"cross 200 fields hidden": {func(e *Evidence) {
			e.Cross = Read{Step: okStep(200), Normal: oracle.StateYes, OwnerMatches: true}
		}, Inconclusive, ReasonCrossResponseAmbiguous},
		"cross denied without recheck": {func(e *Evidence) { e.Cross, e.CrossRecheck = denied(403), nil }, Inconclusive, ReasonAccountIdentityUnverified},
		"cross denied, recheck fails": {func(e *Evidence) {
			e.Cross, e.CrossRecheck = denied(401), &Identity{Step: okStep(401)}
		}, Inconclusive, ReasonAccountIdentityUnverified},
		"cross identity unverified": {func(e *Evidence) {
			e.CrossIdentity.Matches = false
			e.Cross, e.CrossRecheck = denied(403), &recheck
		}, Inconclusive, ReasonAccountIdentityUnverified},
		"budget exhausted": {func(e *Evidence) {
			e.BudgetExhausted = true
			e.Cross, e.CrossRecheck = denied(403), &recheck
		}, Inconclusive, ReasonBudgetExhausted},
	} {
		t.Run(name, func(t *testing.T) {
			e := readEvidence()
			tc.edit(&e)
			if got := Judge(plan, e); got.Outcome != tc.outcome || got.Reason != tc.reason || got.Version != Version {
				t.Fatalf("판정 %+v, 기대 %s/%s", got, tc.outcome, tc.reason)
			}
		})
	}
	// 계획이 읽기 기반 모양이 아니면 판정하지 않는다.
	for name, edit := range map[string]func(*Plan){
		"marker field set":     func(p *Plan) { p.MarkerField = "secret" },
		"no owner path":        func(p *Plan) { p.Read.OwnerPath = "" },
		"no owner only fields": func(p *Plan) { p.OwnerOnlyFields = nil },
	} {
		broken := plan
		edit(&broken)
		e := readEvidence()
		e.Cross, e.CrossRecheck = denied(403), &recheck
		if got := Judge(broken, e); got.Outcome != Inconclusive || got.Reason != ReasonOriginalRequestUnavailable {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// 표식 계획은 소유자 칸 일치를 보지 않는다(지금 동작 그대로).
	marker := goodEvidence()
	marker.Cross, marker.CrossRecheck = denied(403), &recheck
	if got := Judge(planMarker(t), marker); got.Outcome != Fixed {
		t.Fatalf("표식 계획 판정이 바뀜: %+v", got)
	}
	// 표식 칸이 빈 표식 계획은 비교할 칸이 없으니 판정하지 않는다(교차 거부를 고쳐짐으로, 같은 응답을 재현으로 올리지 않는다).
	noMarker := planMarker(t)
	noMarker.MarkerField = ""
	sameRead := goodEvidence()
	sameRead.Cross, sameRead.CrossRecheck = sameRead.Owner, nil
	for name, e := range map[string]Evidence{"cross denied": marker, "cross reads owner marker": sameRead} {
		if got := Judge(noMarker, e); got.Outcome != Inconclusive || got.Reason != ReasonOriginalRequestUnavailable {
			t.Errorf("표식 칸 없는 표식 계획 %s: %+v", name, got)
		}
	}
}

func planMarker(t *testing.T) Plan {
	t.Helper()
	p, reason := Prepare(source(t, bookDeclaration()), current())
	if reason != "" {
		t.Fatal(reason)
	}
	return p
}

// markerPlanGolden은 읽기 기반 칸을 더하기 전 코드(dev bd22ce47, followup 패키지는 1518dbae와 같음)로 아래 고정 계획을 직렬화한 바이트다. 준비 서비스는 계획을
// 직렬화한 바이트로 계획 digest를 만들므로(prepareProductFollowup), 표식 확정 계획의 바이트가 바뀌면 승인 대기 중인 요청의
// digest가 어긋난다. 새 칸은 비어 있을 때 직렬화에서 빠져야 한다(사용자 지시 2026-12-08).
const markerPlanGolden = `{"ResourceType":"book","OwnerLabel":"acct-a","OwnerRevision":"rev-a1","CrossLabel":"acct-b","CrossRevision":"rev-b1","Identity":{"path":"/me","subject_id_path":"data.username"},"Read":{"path_template":"/books/v1/{id}","data_path":".","status_path":"status","normal_value":"ok"},"ObjectID":"e3id-0123456789abcdef0123456789abcdef","Path":"/books/v1/e3id-0123456789abcdef0123456789abcdef","MarkerField":"secret","PolicyDigest":"abababababababababababababababababababababababababababababababab","MaxRequests":10}`

// markerReadGolden은 같은 고치기 전 코드로 표식 조회 사실 하나를 직렬화한 바이트다.
const markerReadGolden = `{"Sent":true,"Unknown":false,"AuditComplete":true,"ResponseComplete":true,"Truncated":false,"Status":200,"Normal":"","FieldPresent":true,"FieldDigest":"d"}`

func fixedMarkerPlan() Plan {
	return Plan{ResourceType: "book", OwnerLabel: "acct-a", OwnerRevision: "rev-a1", CrossLabel: "acct-b", CrossRevision: "rev-b1",
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Read:     e3contract.ReadSpec{PathTemplate: "/books/v1/{id}", DataPath: ".", StatusPath: "status", NormalValue: "ok"},
		ObjectID: "e3id-0123456789abcdef0123456789abcdef", Path: "/books/v1/e3id-0123456789abcdef0123456789abcdef", MarkerField: "secret",
		PolicyDigest: strings.Repeat("ab", 32), MaxRequests: MaxRequestsPerItem}
}

// 시험 7: 표식 확정 계획의 직렬화 바이트는 읽기 기반 칸이 생기기 전과 글자 그대로 같다.
func TestMarkerPlanBytesUnchanged(t *testing.T) {
	raw, err := json.Marshal(fixedMarkerPlan())
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != markerPlanGolden {
		t.Fatalf("표식 확정 계획의 직렬화가 바뀜(계획 digest가 달라진다):\n got %s\nwant %s", raw, markerPlanGolden)
	}
	// 실행 사실도 같다: 표식 조회의 직렬화 바이트는 소유자 칸 일치 칸이 생기기 전과 같다(결과 기록 digest에 들어간다).
	markerRead, err := json.Marshal(Read{Step: Step{Sent: true, AuditComplete: true, ResponseComplete: true, Status: 200}, FieldPresent: true, FieldDigest: "d"})
	if err != nil || string(markerRead) != markerReadGolden {
		t.Fatalf("표식 조회 사실의 직렬화가 바뀜: %s (%v)", markerRead, err)
	}
	// 읽기 기반 계획에는 새 칸이 실린다(같은 구조체가 두 계획을 구분해 직렬화한다).
	read, err := json.Marshal(readPlan(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"ReadBased":true`, `"Path":"/books/v1/quartz-atlas"`, `"OwnerOnlyFields":["secret"]`} {
		if !strings.Contains(string(read), key) {
			t.Errorf("읽기 기반 계획 직렬화에 %s 없음: %s", key, read)
		}
	}
}

// 실행 결속의 경로(디코드 모양)에서 객체 ID를 꺼낼 때 디코드 경로와 이스케이프 경로를 구별한다(이동찬 리뷰 #1188). 인코딩이
// 필요한 ID도 정준 형태 하나로만 복원되고, E③와 같은 규칙(ObjectPath)으로 다시 만든 디코드 경로가 기록과 글자 그대로 같다.
func TestObjectIDFromExactPath(t *testing.T) {
	const template = "/books/v1/{id}"
	for exact, want := range map[string]string{
		"/books/v1/plain":        "plain",
		"/books/v1/quartz atlas": "quartz atlas",
		"/books/v1/책-하나":         "책-하나",
		"/books/v1/a+b=c":        "a+b=c",
	} {
		id, ok := objectIDFromExactPath(template, exact)
		if !ok || id != want {
			t.Errorf("%q: id=%q ok=%v", exact, id, ok)
			continue
		}
		decoded, raw := e3contract.ObjectPath(template, id)
		if decoded != exact || raw == "" {
			t.Errorf("%q: 다시 만든 경로 %q / %q", exact, decoded, raw)
		}
	}
	// 이스케이프 표기를 디코드 경로로 잘못 읽으면 ID에 %가 남는다. 다시 만든 디코드 경로는 같아도 보낼 경로가 겹 인코딩이 되므로
	// (%2520), 계획은 이 ID를 받지 않는다(TestPrepareReadBasedRefusals "escaped path recorded").
	if id, ok := objectIDFromExactPath(template, "/books/v1/quartz%20atlas"); !ok || id != "quartz%20atlas" {
		t.Errorf("이스케이프 표기: id=%q ok=%v", id, ok)
	} else if _, raw := e3contract.ObjectPath(template, id); raw == "/books/v1/quartz%20atlas" {
		t.Errorf("이스케이프 표기가 그대로 보낼 경로가 됨: %q", raw)
	}
	for _, exact := range []string{"/books/v1/", "/books/v1", "/books/v2/plain", "/books/v1/a/b", "books/v1/plain", ""} {
		if id, ok := objectIDFromExactPath(template, exact); ok {
			t.Errorf("%q를 받음: %q", exact, id)
		}
	}
	// 조회 틀에 {id}가 둘이거나 없으면 꺼내지 않는다.
	if _, ok := objectIDFromExactPath("/a/{id}/b/{id}", "/a/1/b/1"); ok {
		t.Error("{id} 둘인 틀을 받음")
	}
	if _, ok := objectIDFromExactPath("/a/b", "/a/b"); ok {
		t.Error("{id} 없는 틀을 받음")
	}
}

// 계획 전용 사유는 계획 사유 목록에만 있다. 결과로 저장되는 사유 목록(저장 검사·DB 결과 표 CHECK와 같은 목록)에는 넣지 않는다.
func TestPlanReasons(t *testing.T) {
	for _, reason := range InconclusiveReasons {
		if !slices.Contains(PlanReasons, reason) {
			t.Fatalf("결과 사유 %s가 계획 사유 목록에 없음", reason)
		}
	}
	if !slices.Contains(PlanReasons, ReasonObjectIDNotSupported) || slices.Contains(InconclusiveReasons, ReasonObjectIDNotSupported) {
		t.Fatal("object_id_not_supported는 계획 사유 목록에만 있어야 한다")
	}
	if len(PlanReasons) != len(InconclusiveReasons)+1 || ReasonObjectIDNotSupported == ReasonOriginalRequestUnavailable {
		t.Fatalf("계획 사유 목록: %v", PlanReasons)
	}
}

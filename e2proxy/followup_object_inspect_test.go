package e2proxy

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

func followupResponse(status int, contentType string) *http.Response {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{StatusCode: status, Header: h}
}

// 읽기 기반 이행점검의 조회 응답 검사는 E③ 읽기 기반 조회와 같은 규칙이다(결정안 remediation-followup-read-based-decision §3-3):
// 소유자 칸은 신원 확인과 같은 digest로, 소유자 전용 칸은 값 전체의 digest로 줄이고, 오류 봉투·요청 ID 되돌림·배열 원소가
// 하나가 아닌 응답은 비교 근거로 쓰지 않는다.
func TestInspectFollowupObjectRead(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	spec := FollowupObjectSpec{DataPath: ".", OwnerPath: "user.email", OwnerOnlyFields: []string{"payment.card_number", "transaction_id"}, ObjectID: "17"}
	inspect := func(status int, contentType, body string, s FollowupObjectSpec) (oracle.CheckState, string, bool, string) {
		return InspectFollowupObjectRead(followupResponse(status, contentType), []byte(body), s, key)
	}
	const order = `{"id":17,"user":{"email":"a@example.test"},"payment":{"card_number":"4111-synthetic"},"transaction_id":"tx-1"}`
	normal, owner, present, digest := inspect(200, "application/json", order, spec)
	if normal != oracle.StateYes || !present || digest == "" || owner == "" || owner != FollowupSubjectDigest(key, "a@example.test") {
		t.Fatalf("정상 객체 응답: %v %q %v %q", normal, owner, present, digest)
	}
	// 같은 소유자 전용 칸 값이면 같은 digest, 값이 다르면 다른 digest다. 소유자 전용 칸이 아닌 칸은 digest에 들지 않는다.
	_, _, _, same := inspect(200, "application/json; charset=utf-8", `{"transaction_id":"tx-1","payment":{"card_number":"4111-synthetic"},"user":{"email":"b@example.test"},"note":"x"}`, spec)
	_, otherOwner, _, other := inspect(200, "application/json", `{"user":{"email":"b@example.test"},"payment":{"card_number":"4222-synthetic"},"transaction_id":"tx-1"}`, spec)
	if same != digest || other == digest || other == "" || otherOwner != FollowupSubjectDigest(key, "b@example.test") {
		t.Fatalf("digest 비교: same=%v other=%q owner=%q", same == digest, other, otherOwner)
	}
	// 소유자 칸이 없으면 소유자 digest만 비고 소유자 전용 칸 digest는 남는다(E③ 조회와 같다). 그 객체가 소유 계정 것인지는
	// 부른 쪽이 소유자 digest를 신원 확인 결과와 견줘 정한다.
	if normal, owner, present, digest := inspect(200, "application/json", `{"payment":{"card_number":"c"},"transaction_id":"t"}`, spec); normal != oracle.StateYes || owner != "" || !present || digest == "" {
		t.Fatalf("소유자 칸 없는 응답: %v %q %v %q", normal, owner, present, digest)
	}
	// 숫자 소유자 칸은 신원 확인과 같이 글자로 digest한다.
	numeric := spec
	numeric.OwnerPath = "user.id"
	if _, got, _, _ := inspect(200, "application/json", `{"user":{"id":42},"payment":{"card_number":"c"},"transaction_id":"t"}`, numeric); got != FollowupSubjectDigest(key, "42") {
		t.Fatalf("숫자 소유자 칸 digest %q", got)
	}
	for name, tc := range map[string]struct {
		status      int
		contentType string
		body        string
		spec        FollowupObjectSpec
		normal      oracle.CheckState
		owner       bool
	}{
		"denied":         {403, "application/json", `{"detail":"forbidden"}`, spec, oracle.StateNo, false},
		"not found":      {404, "application/json", `{}`, spec, oracle.StateNo, false},
		"html page":      {200, "text/html", `<html></html>`, spec, oracle.StateUnknown, false},
		"broken json":    {200, "application/json", `{"user":`, spec, oracle.StateUnknown, false},
		"trailing bytes": {200, "application/json", order + `{}`, spec, oracle.StateUnknown, false},
		"error envelope": {200, "application/json", `{"error":"no access","user":{"email":"a@example.test"},"payment":{"card_number":"c"},"transaction_id":"t"}`, spec, oracle.StateNo, false},
		// 소유자 전용 칸이 하나라도 없거나 비었으면 비교 근거가 아니다(소유자 칸은 읽힌다).
		"owner only field missing": {200, "application/json", `{"user":{"email":"a@example.test"},"payment":{},"transaction_id":"t"}`, spec, oracle.StateYes, true},
		"owner only field empty":   {200, "application/json", `{"user":{"email":"a@example.test"},"payment":{"card_number":""},"transaction_id":"t"}`, spec, oracle.StateYes, true},
		// 요청한 객체 ID만 되돌린 값은 그 객체의 데이터라는 근거가 아니다.
		"object id reflected": {200, "application/json", `{"user":{"email":"a@example.test"},"payment":{"card_number":"c"},"transaction_id":"17"}`, spec, oracle.StateYes, true},
		"data path missing": {200, "application/json", order, func() FollowupObjectSpec {
			s := spec
			s.DataPath = "result"
			return s
		}(), oracle.StateYes, false},
		"status value differs": {200, "application/json", `{"status":"failed","user":{"email":"a@example.test"},"payment":{"card_number":"c"},"transaction_id":"t"}`, func() FollowupObjectSpec {
			s := spec
			s.StatusPath, s.NormalValue = "status", "ok"
			return s
		}(), oracle.StateNo, false},
		"status field missing": {200, "application/json", order, func() FollowupObjectSpec {
			s := spec
			s.StatusPath, s.NormalValue = "status", "ok"
			return s
		}(), oracle.StateUnknown, false},
		"spec without owner path": {200, "application/json", order, func() FollowupObjectSpec {
			s := spec
			s.OwnerPath = ""
			return s
		}(), oracle.StateUnknown, false},
	} {
		normal, owner, present, digest := inspect(tc.status, tc.contentType, tc.body, tc.spec)
		if normal != tc.normal || present || digest != "" || (owner != "") != tc.owner {
			t.Errorf("%s: normal=%v owner=%q present=%v digest=%q", name, normal, owner, present, digest)
		}
	}
	// 배열 응답 종류: 요청한 ID와 원소 ID 칸이 같은 원소가 정확히 하나일 때만 그 원소의 소유자 칸·소유자 전용 칸을 본다.
	list := FollowupObjectSpec{DataPath: ".", OwnerPath: "vehicle.owner.email", OwnerOnlyFields: []string{"problem_details"},
		ItemPath: "service_requests", ItemIDField: "vehicle.vin", ObjectID: "VIN-7"}
	one := `{"service_requests":[{"vehicle":{"vin":"VIN-1","owner":{"email":"b@example.test"}},"problem_details":"other"},` +
		`{"vehicle":{"vin":"VIN-7","owner":{"email":"a@example.test"}},"problem_details":"brake noise"}]}`
	normal, owner, present, digest = inspect(200, "application/json", one, list)
	if normal != oracle.StateYes || !present || digest == "" || owner != FollowupSubjectDigest(key, "a@example.test") {
		t.Fatalf("배열에서 고른 원소: %v %q %v %q", normal, owner, present, digest)
	}
	for name, body := range map[string]string{
		"no matching item": `{"service_requests":[{"vehicle":{"vin":"VIN-1","owner":{"email":"a@example.test"}},"problem_details":"x"}]}`,
		"two matching items": `{"service_requests":[{"vehicle":{"vin":"VIN-7","owner":{"email":"a@example.test"}},"problem_details":"x"},` +
			`{"vehicle":{"vin":"VIN-7","owner":{"email":"a@example.test"}},"problem_details":"y"}]}`,
		"not a list": `{"service_requests":{"vehicle":{"vin":"VIN-7"}}}`,
	} {
		if normal, owner, present, digest := inspect(200, "application/json", body, list); normal != oracle.StateYes || owner != "" || present || digest != "" {
			t.Errorf("%s: normal=%v owner=%q present=%v digest=%q", name, normal, owner, present, digest)
		}
	}
	// 실행 키가 없으면 digest를 만들지 않는다(비교 근거 없음).
	if _, owner, present, digest := InspectFollowupObjectRead(followupResponse(200, "application/json"), []byte(order), spec, nil); owner != "" || present || digest != "" {
		t.Fatalf("키 없는 검사: %q %v %q", owner, present, digest)
	}
	if normal, _, _, _ := InspectFollowupObjectRead(nil, nil, spec, key); normal != oracle.StateUnknown {
		t.Fatalf("응답 없음: %v", normal)
	}
}

package e2proxy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/Autumn-27/artex/oracle"
)

// These inspectors run only inside the protected E② response callback. They
// return run-key digests, never the response body or a protected field value.
func followupJSON(resp *http.Response, body []byte) (any, bool) {
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var root any
	if decoder.Decode(&root) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return root, true
}

func followupValueDigest(key []byte, domain, value string) string {
	if len(key) != sha256.Size || value == "" {
		return ""
	}
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(domain))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(value))
	return hex.EncodeToString(h.Sum(nil))
}

// FollowupSubjectDigest binds a registered login identifier to the same
// in-memory run key used by InspectFollowupIdentity. An absent identifier
// cannot authenticate an identity response.
func FollowupSubjectDigest(key []byte, identifier string) string {
	return followupValueDigest(key, "followup-subject", identifier)
}

func followupRawPath(root any, path string) (any, bool) {
	value := root
	for _, part := range strings.Split(path, ".") {
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		value, ok = obj[part]
		if !ok {
			return nil, false
		}
	}
	return value, true
}

// InspectFollowupIdentity returns the nonempty subject's run-key digest.
// The caller compares A and B and the B recheck within this same run.
func InspectFollowupIdentity(resp *http.Response, body []byte, subjectPath string, key []byte) string {
	root, ok := followupJSON(resp, body)
	if !ok || subjectPath == "" {
		return ""
	}
	value, ok := e3JSONPath(root, subjectPath)
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return followupValueDigest(key, "followup-subject", typed)
	case json.Number:
		return followupValueDigest(key, "followup-subject", string(typed))
	}
	return ""
}

// InspectFollowupRead applies the E③ JSON status/data-path interpretation to
// the current response, then hashes the exact marker-field string in memory.
func InspectFollowupRead(resp *http.Response, body []byte, dataPath, statusPath, normalValue, markerField string, key []byte) (oracle.CheckState, bool, string) {
	if resp == nil {
		return oracle.StateUnknown, false, ""
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oracle.StateNo, false, ""
	}
	root, ok := followupJSON(resp, body)
	if !ok || dataPath == "" || markerField == "" {
		return oracle.StateUnknown, false, ""
	}
	normal := oracle.StateYes
	if statusPath != "" {
		status, found := e3JSONPath(root, statusPath)
		if !found {
			normal = oracle.StateUnknown
		} else if status != normalValue {
			normal = oracle.StateNo
		}
	}
	data := root
	if dataPath != "." {
		data, ok = e3JSONPath(root, dataPath)
		if !ok {
			return normal, false, ""
		}
	}
	value, ok := followupRawPath(data, markerField)
	if !ok {
		return normal, false, ""
	}
	field, ok := value.(string)
	if !ok || field == "" {
		return normal, false, ""
	}
	digest := followupValueDigest(key, "followup-field", field)
	return normal, digest != "", digest
}

// FollowupObjectSpec은 읽기 기반으로 확정된 후보의 이행점검이 조회 응답을 볼 때 쓰는 그 종류의 동결 선언 값과 원래 객체 ID다
// (E③ 읽기 기반 조회 ObjectSpec과 같은 칸).
type FollowupObjectSpec struct {
	DataPath, StatusPath, NormalValue string
	OwnerPath                         string
	OwnerOnlyFields                   []string
	ItemPath, ItemIDField             string
	ObjectID                          string
}

// InspectFollowupObjectRead는 읽기 기반 이행점검의 조회 응답을 E③ 읽기 기반 조회(inspectObjectRead)와 같은 규칙으로 줄인다
// (결정안 docs/remediation-followup-read-based-decision.md §3-3). 돌려주는 것은 정상 여부, 소유자 칸 값의 신원 digest
// (InspectFollowupIdentity와 같은 digest라 같은 실행의 신원 확인 결과와 바로 비교한다), 소유자 전용 칸 값 전체의 digest다.
//   - 2xx가 아니면 비정상, JSON이 아니거나 상태 칸이 없으면 모름, 상태 값이 다르거나 명시적인 오류 봉투면 비정상이다.
//   - 배열 응답 종류는 요청한 객체 ID와 원소 ID 칸이 같은 원소가 정확히 하나일 때만 그 원소를 본다.
//   - 소유자 전용 칸이 하나라도 없거나 비었거나, 요청한 객체 ID만 되돌린 값이면 present가 거짓이다(비교 근거가 아니다).
//
// 값 원문은 남기지 않는다.
func InspectFollowupObjectRead(resp *http.Response, body []byte, spec FollowupObjectSpec, key []byte) (normal oracle.CheckState, ownerDigest string, present bool, dataDigest string) {
	if resp == nil {
		return oracle.StateUnknown, "", false, ""
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return oracle.StateNo, "", false, ""
	}
	root, ok := followupJSON(resp, body)
	if !ok || spec.DataPath == "" || spec.OwnerPath == "" || len(spec.OwnerOnlyFields) == 0 || spec.ObjectID == "" {
		return oracle.StateUnknown, "", false, ""
	}
	normal = oracle.StateYes
	if spec.StatusPath != "" {
		status, found := e3JSONPath(root, spec.StatusPath)
		if !found {
			return oracle.StateUnknown, "", false, ""
		}
		if status != spec.NormalValue {
			return oracle.StateNo, "", false, ""
		}
	}
	data := root
	if spec.DataPath != "." {
		if data, ok = e3JSONPath(root, spec.DataPath); !ok {
			return normal, "", false, ""
		}
	}
	if objectErrorEnvelope(root) || objectErrorEnvelope(data) {
		return oracle.StateNo, "", false, ""
	}
	if spec.ItemPath != "" {
		item, found := selectObjectItem(data, spec.ItemPath, spec.ItemIDField, spec.ObjectID)
		if !found {
			return normal, "", false, ""
		}
		data = item
		if objectErrorEnvelope(data) {
			return oracle.StateNo, "", false, ""
		}
	}
	if owner, found := e3JSONPath(data, spec.OwnerPath); found {
		switch value := owner.(type) {
		case string:
			ownerDigest = followupValueDigest(key, "followup-subject", value)
		case json.Number:
			ownerDigest = followupValueDigest(key, "followup-subject", string(value))
		}
	}
	values := make(map[string]any, len(spec.OwnerOnlyFields))
	for _, field := range spec.OwnerOnlyFields {
		value, found := e3JSONPath(data, field)
		if !found || !nonEmptyJSON(value) || objectIDReflected(value, spec.ObjectID) {
			return normal, ownerDigest, false, ""
		}
		values[field] = value
	}
	canonical, err := json.Marshal(values)
	if err != nil {
		return normal, ownerDigest, false, ""
	}
	dataDigest = followupValueDigest(key, "followup-object-data", string(canonical))
	return normal, ownerDigest, dataDigest != "", dataDigest
}

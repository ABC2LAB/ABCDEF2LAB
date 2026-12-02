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

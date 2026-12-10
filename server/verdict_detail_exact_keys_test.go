package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// 제품 판정 정본 키 검사(후보 162 read_roles_swapped): 늘 있는 칸은 하나라도 빠지면 거절, omitempty 칸은 없어도 되지만 있으면
// 0값이 아니어야 하고(같은 판정의 정본 바이트가 둘이 되지 않게), 형식에 없는 키는 거절한다. DB 없이 돈다.
func TestVerdictDetailExactKeysOptionalSwap(t *testing.T) {
	full := map[string]any{}
	names, optional := verdictDetailJSONNames(reflect.TypeOf(verdictDetailProductPayload{}))
	if len(optional) != 1 || optional[0] != "read_roles_swapped" {
		t.Fatalf("omitempty 칸: %v", optional)
	}
	for _, name := range names {
		full[name] = 1
	}
	raw := func(extra map[string]any, drop string) []byte {
		m := map[string]any{}
		for k, v := range full {
			if k != drop {
				m[k] = v
			}
		}
		for k, v := range extra {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	model := verdictDetailProductPayload{}
	for name, tc := range map[string]struct {
		raw  []byte
		want bool
	}{
		"without swap (old rows)": {raw(nil, ""), true},
		"swap true":               {raw(map[string]any{"read_roles_swapped": true}, ""), true},
		"swap false":              {raw(map[string]any{"read_roles_swapped": false}, ""), false},
		"swap null":               {raw(map[string]any{"read_roles_swapped": nil}, ""), false},
		"unknown key":             {raw(map[string]any{"roles_swapped": true}, ""), false},
		"required key missing":    {raw(map[string]any{"read_roles_swapped": true}, "model_tag"), false},
		"not object":              {[]byte(`[]`), false},
	} {
		if got := verdictDetailExactKeys(tc.raw, model); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	// omitempty 칸이 없는 형식은 지금처럼 정확히 같은 키만 받는다.
	if names, optional := verdictDetailJSONNames(reflect.TypeOf(verdictDetailProductManifest{})); len(optional) != 0 ||
		!strings.Contains(strings.Join(names, ","), "evidence_checkpoint") {
		t.Fatalf("manifest 칸: %v %v", names, optional)
	}
}

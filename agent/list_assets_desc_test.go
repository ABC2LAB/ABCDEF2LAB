package agent

import (
	"strings"
	"testing"
)

// list_assets 설명은 파서가 받는 모양(연산자 양옆 공백, 작은따옴표, CONTAINS·~)과 path 필드가 없다는 것을 알린다(12/11 gpt-oss
// 회차: 검색식 실패 약 20번). 새 설치의 도구 표 첫 시드에만 들어가고, 이미 시드된 설치는 파서 오류 문장이 같은 안내를 준다.
func TestListAssetsDescriptionStatesDSLForms(t *testing.T) {
	desc := (&ToolSet{}).listAssets().Description()
	for _, want := range []string{
		`Spaces around operators are allowed (url == "/a")`,
		"values may be double- or single-quoted",
		"CONTAINS or ~ means the same as = (fuzzy)",
		"there is no path field, so match a path fuzzily: url=/users/v1",
		"An unknown field is an error, not an empty result",
		`url="/login" OR url="/register"`,
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("list_assets description lacks %q", want)
		}
	}
}

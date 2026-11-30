package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/server"
)

// launch의 llm_records는 켤 때만 실리고(없으면 꺼짐), 꺼진 launch를 다시 직렬화해도 칸이 생기지 않는다(기존 launch 파일과
// 같은 바이트, DLP 폐기 ⑥-2c).
func TestLaunchLLMRecordsOptIn(t *testing.T) {
	for _, base := range []map[string]any{launchTestConfig(), openRouterLaunchConfig()} {
		raw, _ := json.Marshal(base)
		c, err := parseLaunchConfig(raw)
		if err != nil || c.LLMRecords {
			t.Fatal("launch without llm_records must stay off", err)
		}
		if out, _ := json.Marshal(c); strings.Contains(string(out), "llm_records") {
			t.Fatal("off launch grew an llm_records field")
		}
		base["llm_records"] = true
		raw, _ = json.Marshal(base)
		if c, err = parseLaunchConfig(raw); err != nil || !c.LLMRecords {
			t.Fatal("llm_records launch rejected or dropped", err)
		}
		base["llm_records"] = "yes"
		raw, _ = json.Marshal(base)
		if _, err = parseLaunchConfig(raw); err == nil {
			t.Fatal("non-boolean llm_records accepted")
		}
	}
}

func TestLaunchLLMRecordsAppliesToManagerOnlyWhenOn(t *testing.T) {
	m, err := server.NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("dedicated PostgreSQL unavailable: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	m.UseLLMRecords(false)
	launchConfig{}.applyLLMRecords(m)
	if m.LLMRecordEnabled() {
		t.Fatal("off launch turned recording on")
	}
	launchConfig{LLMRecords: true}.applyLLMRecords(m)
	if !m.LLMRecordEnabled() {
		t.Fatal("llm_records launch did not reach the manager")
	}
	m.UseLLMRecords(false)
}

// 회차 밖 후보 모델(분석·최종 판정)은 Manager를 거치지 않으므로 launch의 llm_records가 모델 옵션으로 그대로 실린다. 꺼진
// launch는 꺼진 옵션이다(후보 제공자를 감싸지 않음).
func TestLaunchLLMRecordsReachesCandidateModelOptions(t *testing.T) {
	for _, base := range []map[string]any{launchTestConfig(), openRouterLaunchConfig()} {
		for _, on := range []bool{false, true} {
			if on {
				base["llm_records"] = true
			} else {
				delete(base, "llm_records")
			}
			raw, _ := json.Marshal(base)
			c, err := parseLaunchConfig(raw)
			if err != nil {
				t.Fatal(err)
			}
			options, err := c.modelOptions()
			if err != nil || options.LLMRecords != on {
				t.Fatalf("llm_records=%v: candidate model options = %v (err %v)", on, options.LLMRecords, err)
			}
		}
	}
}

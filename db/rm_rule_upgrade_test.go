package db

import "testing"

// 이미 깔린 설치의 옛 rm 기본 패턴은 한 번만 새 패턴으로 옮긴다. 옛 기본 이름·설명(옛 중국어 문구 포함)을 가진 행만 옮기고
// 활성 여부·우선순위는 두며, 운영자가 이름·설명을 고친 행은 옛 패턴 그대로 둔다. 옮긴 뒤 문구 갱신과 모델용 설명은 새 패턴
// 행을 내장 규칙으로 알아본다.
func TestUpgradeBuiltinRulePatterns(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { d.Close() })
	recursive, core := defaultInterceptRules[0], defaultInterceptRules[1]
	if recursive.pattern != rmRecursivePattern || core.pattern != rmCorePathPattern {
		t.Fatal("rm seeds moved")
	}
	// 옛 설치 흉내: 재귀 삭제 행은 옛 패턴·옛 중국어 문구·운영자가 끈 상태, 핵심 경로 행은 옛 패턴·현재 문구.
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1, name=$2, message=$3, enabled=false, priority=7 WHERE pattern=$4`,
		legacyRmRecursivePattern, legacyRuleFixtures[0].Name, legacyRuleFixtures[0].Message, recursive.pattern); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1 WHERE pattern=$2`, legacyRmCorePathPattern, core.pattern); err != nil {
		t.Fatal(err)
	}
	var custom int64
	if err := d.QueryRow(`INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message)
VALUES ($1, true, 5, 'tool_input', 'regex', $2, 'deny', $3) RETURNING id`, "운영자 rm 규칙", legacyRmRecursivePattern, "운영자 설명").Scan(&custom); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := d.Exec(`DELETE FROM intercept_rules WHERE id=$1`, custom); err != nil {
			t.Error(err)
		}
		for _, seed := range []interceptRuleSeed{recursive, core} {
			if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1, name=$2, message=$3, enabled=true, priority=$4 WHERE pattern=$1 OR pattern=$5`,
				seed.pattern, seed.name, seed.message, seed.priority, map[string]string{rmRecursivePattern: legacyRmRecursivePattern, rmCorePathPattern: legacyRmCorePathPattern}[seed.pattern]); err != nil {
				t.Error(err)
			}
		}
	})
	if err := d.SetSetting("intercept_rm_rule_patterns_v2", "false"); err != nil {
		t.Fatal(err)
	}

	if err := d.upgradeBuiltinRulePatterns(); err != nil {
		t.Fatal(err)
	}

	var name string
	var enabled bool
	var priority int
	if err := d.QueryRow(`SELECT name, enabled, priority FROM intercept_rules WHERE pattern=$1`, rmRecursivePattern).Scan(&name, &enabled, &priority); err != nil {
		t.Fatalf("legacy-text default row not upgraded: %v", err)
	}
	if name != legacyRuleFixtures[0].Name || enabled || priority != 7 {
		t.Fatalf("upgrade changed more than the pattern: name=%q enabled=%v priority=%d", name, enabled, priority)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM intercept_rules WHERE pattern=$1`, rmCorePathPattern).Scan(&n); err != nil || n != 1 {
		t.Fatalf("core path default row not upgraded: %v %d", err, n)
	}
	var customPattern string
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE id=$1`, custom).Scan(&customPattern); err != nil || customPattern != legacyRmRecursivePattern {
		t.Fatalf("operator rule changed: %v %q", err, customPattern)
	}

	// 문구 갱신은 옮긴 행을 새 패턴으로 찾고, 모델용 설명도 내장 규칙으로 알아본다.
	if err := d.SetSetting("builtin_rule_text_korean_v1", "false"); err != nil {
		t.Fatal(err)
	}
	if err := d.refreshBuiltinRuleText(); err != nil {
		t.Fatal(err)
	}
	var r InterceptRule
	if err := d.QueryRow(`SELECT name, match_target, match_type, pattern, action, message FROM intercept_rules WHERE pattern=$1`, rmRecursivePattern).
		Scan(&r.Name, &r.MatchTarget, &r.MatchType, &r.Pattern, &r.Action, &r.Message); err != nil {
		t.Fatal(err)
	}
	if r.Name != recursive.name || r.Message != recursive.message {
		t.Fatalf("text refresh missed the upgraded row: %q %q", r.Name, r.Message)
	}
	if _, code := BuiltinRuleModelMessage(r); code == "" {
		t.Fatal("upgraded row is not recognized as a built-in rule")
	}

	// 한 번만 돈다: 뒤에 옛 패턴으로 되돌린 행은 다시 옮기지 않는다.
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1 WHERE pattern=$2`, legacyRmCorePathPattern, rmCorePathPattern); err != nil {
		t.Fatal(err)
	}
	if err := d.upgradeBuiltinRulePatterns(); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM intercept_rules WHERE pattern=$1`, legacyRmCorePathPattern).Scan(&n); err != nil || n != 1 {
		t.Fatalf("upgrade must run once: %v %d", err, n)
	}
}

package db

import "testing"

// rmRuleRow는 시험이 고친 내장 규칙 행을 행 ID로 되돌리려고 둔 원래 값이다.
type rmRuleRow struct {
	id                     int64
	name, message, pattern string
	enabled                bool
	priority               int
}

// 이미 깔린 설치의 옛 rm 기본 패턴은 한 번만 새 패턴으로 옮긴다. 옛 기본 이름·설명(옛 중국어 문구 포함)을 가진 행만 옮기고
// 활성 여부·우선순위는 두며, 운영자가 이름·설명을 고친 행은 옛 패턴 그대로 둔다. 옮긴 뒤 문구 갱신과 모델용 설명은 새 패턴
// 행을 내장 규칙으로 알아본다. 시험은 행 ID로만 고치고 되돌려, 설정된 DB의 다른 행(같은 패턴의 운영자 행 포함)을 건드리지
// 않는다(Codex 리뷰 12/15).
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
	load := func(seed interceptRuleSeed) rmRuleRow {
		t.Helper()
		r := rmRuleRow{}
		err := d.QueryRow(`SELECT id, name, message, pattern, enabled, priority FROM intercept_rules
WHERE pattern=$1 AND name=$2 AND message=$3 AND match_target=$4 AND match_type=$5 AND action=$6 ORDER BY id LIMIT 1`,
			seed.pattern, seed.name, seed.message, seed.target, seed.typ, seed.action).Scan(&r.id, &r.name, &r.message, &r.pattern, &r.enabled, &r.priority)
		if err != nil {
			t.Skipf("default rm rule row not present unchanged in this database (%v) — skipping", err)
		}
		return r
	}
	recursiveRow, coreRow := load(recursive), load(core)
	flags := []string{"intercept_rm_rule_patterns_v2", "builtin_rule_text_korean_v1"}
	saved := make(map[string]string, len(flags))
	for _, flag := range flags {
		v, _, err := d.GetSetting(flag)
		if err != nil {
			t.Fatal(err)
		}
		saved[flag] = v
	}
	var custom int64
	t.Cleanup(func() {
		if custom != 0 {
			if _, err := d.Exec(`DELETE FROM intercept_rules WHERE id=$1`, custom); err != nil {
				t.Error(err)
			}
		}
		for _, r := range []rmRuleRow{recursiveRow, coreRow} {
			if _, err := d.Exec(`UPDATE intercept_rules SET name=$2, message=$3, pattern=$4, enabled=$5, priority=$6 WHERE id=$1`,
				r.id, r.name, r.message, r.pattern, r.enabled, r.priority); err != nil {
				t.Error(err)
			}
		}
		for flag, v := range saved {
			if err := d.SetSetting(flag, v); err != nil {
				t.Error(err)
			}
		}
	})

	// 옛 설치 흉내: 재귀 삭제 행은 옛 패턴·옛 중국어 문구·운영자가 끈 상태, 핵심 경로 행은 옛 패턴·현재 문구.
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$2, name=$3, message=$4, enabled=false, priority=7 WHERE id=$1`,
		recursiveRow.id, legacyRmRecursivePattern, legacyRuleFixtures[0].Name, legacyRuleFixtures[0].Message); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$2 WHERE id=$1`, coreRow.id, legacyRmCorePathPattern); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message)
VALUES ($1, true, 5, 'tool_input', 'regex', $2, 'deny', $3) RETURNING id`, "운영자 rm 규칙", legacyRmRecursivePattern, "운영자 설명").Scan(&custom); err != nil {
		t.Fatal(err)
	}
	if err := d.SetSetting("intercept_rm_rule_patterns_v2", "false"); err != nil {
		t.Fatal(err)
	}

	if err := d.upgradeBuiltinRulePatterns(); err != nil {
		t.Fatal(err)
	}

	pattern := func(id int64) string {
		t.Helper()
		var p string
		if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE id=$1`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var name string
	var enabled bool
	var priority int
	if err := d.QueryRow(`SELECT name, enabled, priority FROM intercept_rules WHERE id=$1`, recursiveRow.id).Scan(&name, &enabled, &priority); err != nil {
		t.Fatal(err)
	}
	if pattern(recursiveRow.id) != rmRecursivePattern {
		t.Fatal("legacy-text default row not upgraded")
	}
	if name != legacyRuleFixtures[0].Name || enabled || priority != 7 {
		t.Fatalf("upgrade changed more than the pattern: name=%q enabled=%v priority=%d", name, enabled, priority)
	}
	if pattern(coreRow.id) != rmCorePathPattern {
		t.Fatal("core path default row not upgraded")
	}
	if got := pattern(custom); got != legacyRmRecursivePattern {
		t.Fatalf("operator rule changed: %q", got)
	}

	// 문구 갱신은 옮긴 행을 새 패턴으로 찾고, 모델용 설명도 내장 규칙으로 알아본다.
	if err := d.SetSetting("builtin_rule_text_korean_v1", "false"); err != nil {
		t.Fatal(err)
	}
	if err := d.refreshBuiltinRuleText(); err != nil {
		t.Fatal(err)
	}
	var r InterceptRule
	if err := d.QueryRow(`SELECT name, match_target, match_type, pattern, action, message FROM intercept_rules WHERE id=$1`, recursiveRow.id).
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
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$2 WHERE id=$1`, coreRow.id, legacyRmCorePathPattern); err != nil {
		t.Fatal(err)
	}
	if err := d.upgradeBuiltinRulePatterns(); err != nil {
		t.Fatal(err)
	}
	if pattern(coreRow.id) != legacyRmCorePathPattern {
		t.Fatal("upgrade must run once")
	}
}

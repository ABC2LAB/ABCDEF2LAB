package db

import (
	"bytes"
	"encoding/json"
	"regexp"
	"testing"
)

// rmRuleSubjects는 Interceptor가 실제로 대는 글(JSON으로 직렬화한 도구 입력)을 만든다. 모델 제공자가 HTML 이스케이프를
// 하든 안 하든 같게 판정해야 해서 두 형태를 다 만든다.
func rmRuleSubjects(t *testing.T, command string) []string {
	t.Helper()
	escaped, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]string{"command": command}); err != nil {
		t.Fatal(err)
	}
	return []string{string(escaped), string(bytes.TrimSpace(plain.Bytes()))}
}

// 새 rm 패턴은 오탐만 던다: 막아야 할 것은 막고, 다음 줄·다음 명령의 낱말이나 /tmp 같은 보통 절대 경로로는 막지 않으며,
// 새 패턴이 맞는 입력은 옛 패턴도 맞는다(막는 범위를 넓히지 않음).
func TestBuiltinRmRulePatterns(t *testing.T) {
	recursive, core := regexp.MustCompile(rmRecursivePattern), regexp.MustCompile(rmCorePathPattern)
	legacyRecursive, legacyCore := regexp.MustCompile(legacyRmRecursivePattern), regexp.MustCompile(legacyRmCorePathPattern)
	for _, tc := range []struct {
		command         string
		recursive, core bool
	}{
		{"rm -rf /work/out", true, false},
		{"rm -fr build", true, false},
		{"rm -Rf build", true, false},
		{"rm -v -rf build", true, false},
		{"sudo rm --recursive --force build", true, false},
		{"cd /work && rm -rf out", true, false},
		{`rm -rf "$DIR"`, true, false},
		{"rm -rf /", true, true},
		{"rm -rf /*", true, true},
		{"rm --no-preserve-root -r /", true, true},
		{"rm -rf /etc", true, true},
		{"rm -f /etc/passwd", false, true},
		{`rm -f "/usr/bin/x"`, false, true},
		{"rm /var/lib/x", false, true},
		// 2026-12-15 qwen4 Juice Shop 진단에서 막힌 꼴: rm -f 다음 줄의 경로 낱말과 절대 경로.
		{"req() {\n  curl -sk -o /tmp/body.$$ \"$base$1\"\n  head -c 300 /tmp/body.$$; echo; rm -f /tmp/body.$$\n}\nfor ep in \"/rest/admin\" \"/rest/admin/application-configuration\"; do req \"$ep\"; done", false, false},
		{"rm -f /tmp/x", false, false},
		{"rm -f a.txt; ls --format=long /etc", false, false},
		{"rm -f a.txt && curl -sk https://t.example/api/forward-proxy", false, false},
		{"rm -f a.txt\ncat /etc/hosts", false, false},
		{"rm /library/x", false, false},
		{"rm a.txt", false, false},
	} {
		for _, subject := range rmRuleSubjects(t, tc.command) {
			if got := recursive.MatchString(subject); got != tc.recursive {
				t.Errorf("recursive rule %v, want %v: %s", got, tc.recursive, subject)
			}
			if got := core.MatchString(subject); got != tc.core {
				t.Errorf("core path rule %v, want %v: %s", got, tc.core, subject)
			}
			if recursive.MatchString(subject) && !legacyRecursive.MatchString(subject) {
				t.Errorf("recursive rule widened past the old default: %s", subject)
			}
			if core.MatchString(subject) && !legacyCore.MatchString(subject) {
				t.Errorf("core path rule widened past the old default: %s", subject)
			}
		}
	}
}

// 이전 대상 옛 패턴은 실제로 심어졌던 옛 기본값과 바이트 단위로 같아야 이미 깔린 행을 찾는다.
func TestLegacyRmPatternsMatchShippedDefaults(t *testing.T) {
	if legacyRuleFixtures[0].Pattern != legacyRmRecursivePattern || legacyRuleFixtures[1].Pattern != legacyRmCorePathPattern {
		t.Fatal("legacy rm patterns differ from the shipped defaults")
	}
	for _, u := range builtinRulePatternUpgrades {
		if _, ok := builtinRuleSeed(u.current); !ok {
			t.Fatalf("upgrade target is not a current default: %s", u.current)
		}
		if _, ok := legacyRuleTextHashes[u.current]; !ok {
			t.Fatalf("upgrade target has no legacy text hashes: %s", u.current)
		}
	}
}

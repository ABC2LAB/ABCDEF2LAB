package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("ARTEX_PG_DSN", "")
	got, _, err := PostgresDSN()
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("ARTEX_PG_DSN", "postgres://envwins/x")
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", got, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("ARTEX_PG_DSN", "")
	t.Setenv("ARTEX_CONFIG", filepath.Join(dir, "nope.json"))
	if got, _, err := PostgresDSN(); err == nil {
		t.Fatalf("missing config should error, got %q", got)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", got, err)
	}
}

// Redact는 URL 형식과 keyword/value 형식 DSN 모두에서 비밀번호를 가린다. URL 형식인데 읽지 못하면 원문 대신 고정 표시다
// (keyword 형식 비밀번호가 db.Open 연결 실패 오류에 그대로 실리던 결함, 2026-12-09).
func TestRedactMasksPasswordInEveryDSNForm(t *testing.T) {
	const secret = "s3cr3t-value"
	for _, tc := range []struct {
		dsn  string
		keep []string
	}{
		{"postgres://artex:" + secret + "@127.0.0.1:5432/artex?sslmode=disable", []string{"artex:", "@127.0.0.1:5432/artex", "sslmode=disable"}},
		{"postgresql://artex@db.internal/artex?password=" + secret + "&sslmode=disable", []string{"artex@db.internal/artex", "sslmode=disable"}},
		{"postgres://artex@db.internal/artex?PASSWORD=" + secret, []string{"artex@db.internal/artex"}},
		{"POSTGRESQL://artex:" + secret + "@db.internal/artex?PASSWORD=" + secret + "&password=" + secret, []string{"artex:", "@db.internal/artex"}},
		{"host=172.31.252.10 port=5432 user=postgres password=" + secret + " dbname=artex sslmode=disable", []string{"host=172.31.252.10", "user=postgres", "dbname=artex", "sslmode=disable"}},
		{"password=" + secret + " host=h dbname=artex", []string{"host=h", "dbname=artex"}},
		{"host=h PASSWORD = " + secret + " dbname=artex", []string{"host=h", "dbname=artex"}},
		{"host=h password='x " + secret + " with\\' quote' dbname=artex", []string{"host=h", "dbname=artex"}},
		{"host=h password='" + secret, nil},
		{"host=h password='" + secret + " with spaces", nil},
		{"host=h password=" + secret + `\ with\ spaces` + " dbname=artex", []string{"host=h", "dbname=artex"}},
		{"host=h\tpassword=" + secret + "\tdbname=artex", []string{"dbname=artex"}},
		{"postgres://artex:" + secret + "%zz@h/artex", nil},
		{"postgres://artex@h/artex?password=" + secret + "&sslmode=disable;bad", nil},
	} {
		got := Redact(tc.dsn)
		if strings.Contains(got, secret) || strings.Contains(got, "s3cr3t") {
			t.Errorf("비밀번호가 남음: %q → %q", tc.dsn, got)
		}
		for _, keep := range tc.keep {
			if !strings.Contains(got, keep) {
				t.Errorf("%q → %q: %q가 사라짐", tc.dsn, got, keep)
			}
		}
	}
	if got := Redact("postgres://artex:" + secret + "%zz@h/artex"); got != redactedDSN {
		t.Errorf("읽지 못한 URL: %q", got)
	}
	if got := Redact("host=h password='" + secret + " with spaces"); got != redactedDSN {
		t.Errorf("닫히지 않은 keyword 값: %q", got)
	}
	if got := Redact("host=h password='" + secret + "'suffix dbname=artex"); got != redactedDSN {
		t.Errorf("잘못된 keyword 값: %q", got)
	}
	if got := Redact("postgres://artex@h/artex?password=" + secret + "&sslmode=disable;bad"); got != redactedDSN {
		t.Errorf("읽지 못한 URL 질의: %q", got)
	}
	for _, malformed := range []string{
		"password secret host=x", // '='가 없으면 password 값의 첫 글자도 로그에 남기지 않는다.
		"host=h password='a'b",
		"host=h password='a'b=foo", // 따옴표 바로 뒤의 다음 키 모양도 허용하지 않는다.
	} {
		if got := Redact(malformed); got != redactedDSN {
			t.Errorf("잘못된 keyword DSN을 표시함: %q → %q", malformed, got)
		}
	}
	for _, tc := range []struct{ in, want string }{
		{"host=h PASSWORD = " + secret + " dbname=artex", "host=h PASSWORD = **** dbname=artex"},
		{"host=h password='x " + secret + " with\\' quote' dbname=artex", "host=h password=**** dbname=artex"},
		{"host=h password=" + secret + `\ with\ spaces` + " dbname=artex", "host=h password=**** dbname=artex"},
		{"host=h password=first password=second dbname=artex", "host=h password=**** password=**** dbname=artex"},
		{"host='my password=public' dbname=artex", "host='my password=public' dbname=artex"},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("keyword 값 경계: %q → %q, 원함 %q", tc.in, got, tc.want)
		}
	}
	for _, plain := range []string{"host=h port=5432 user=artex dbname=artex", "postgres://artex@h:5432/artex?sslmode=disable", "  postgres://artex@h/artex  "} {
		if got := Redact(plain); got != plain {
			t.Errorf("비밀번호 없는 DSN이 바뀜: %q → %q", plain, got)
		}
	}
}

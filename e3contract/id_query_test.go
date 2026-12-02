package e3contract_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
)

// 조회 쿼리 ID(read.id_query, docs/contracts/e3-read-query-id-decision.md). secret 종류를 고정 경로 + 쿼리 키 조회로 바꾼다.
const (
	queryReadPath = "/api/secret_report"
	queryReadKey  = "report_id"
)

func idQueryDeclaration() e3contract.Declaration {
	d := declaration()
	d.Types[2].Read.PathTemplate, d.Types[2].Read.IDQuery = queryReadPath, queryReadKey
	return d
}

func TestDeclarationIDQuery(t *testing.T) {
	if err := idQueryDeclaration().Validate(); err != nil {
		t.Fatalf("id_query 선언: %v", err)
	}
	cases := map[string]struct {
		edit  func(*e3contract.ReadSpec)
		field string
	}{
		"path_with_id":   {func(r *e3contract.ReadSpec) { r.PathTemplate = queryReadPath + "/{id}" }, "read.path_template"},
		"path_with_q":    {func(r *e3contract.ReadSpec) { r.PathTemplate = queryReadPath + "?x=1" }, "read.path_template"},
		"path_relative":  {func(r *e3contract.ReadSpec) { r.PathTemplate = "api/secret_report" }, "read.path_template"},
		"key_space":      {func(r *e3contract.ReadSpec) { r.IDQuery = "report id" }, "read.id_query"},
		"key_equals":     {func(r *e3contract.ReadSpec) { r.IDQuery = "report_id=1" }, "read.id_query"},
		"key_amp":        {func(r *e3contract.ReadSpec) { r.IDQuery = "a&report_id" }, "read.id_query"},
		"key_percent":    {func(r *e3contract.ReadSpec) { r.IDQuery = "report%5Fid" }, "read.id_query"},
		"key_brackets":   {func(r *e3contract.ReadSpec) { r.IDQuery = "ids[]" }, "read.id_query"},
		"key_non_ascii":  {func(r *e3contract.ReadSpec) { r.IDQuery = "보고서" }, "read.id_query"},
		"key_too_long":   {func(r *e3contract.ReadSpec) { r.IDQuery = strings.Repeat("k", 65) }, "read.id_query"},
		"no_key_no_id":   {func(r *e3contract.ReadSpec) { r.IDQuery = "" }, "read.path_template"},
		"key_bad_and_id": {func(r *e3contract.ReadSpec) { r.IDQuery, r.PathTemplate = "a b", "/api/x/{id}" }, "read.id_query"},
	}
	for name, c := range cases {
		d := idQueryDeclaration()
		c.edit(&d.Types[2].Read)
		var fe *e3contract.DeclarationFieldError
		if err := d.Validate(); !errors.As(err, &fe) || fe.Field != "types[2]."+c.field {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, key := range []string{"r", "report_id", "a.b-c_d", "ID9", strings.Repeat("k", 64)} {
		d := idQueryDeclaration()
		d.Types[2].Read.IDQuery = key
		if err := d.Validate(); err != nil {
			t.Fatalf("키 %q: %v", key, err)
		}
	}
	// 공유 종류에 쿼리 키만 남겨도 요청 칸으로 본다(공유 종류는 요청 칸을 두지 않는다).
	shared := idQueryDeclaration()
	shared.Types[1].Read.IDQuery = queryReadKey
	var fe *e3contract.DeclarationFieldError
	if err := shared.Validate(); !errors.As(err, &fe) || fe.Field != "types[1].sharing" {
		t.Fatalf("공유 종류 쿼리 키: %v", err)
	}
}

// 칸이 없는 선언의 정본 바이트·digest는 칸을 넣기 전(origin/dev e3f824ee)과 같다. 이미 저장·동결한 선언이 그대로 맞는다.
func TestDeclarationIDQueryCanonicalBytes(t *testing.T) {
	const before = "23819e0f991466d8fdbc56f806cd82fc0385508313d5450e9754095fb0d8ba4a"
	raw, err := declaration().CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != before || bytes.Contains(raw, []byte("id_query")) {
		t.Fatalf("칸 없는 선언의 정본이 바뀜: %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"read":{"path_template":"","data_path":""}`)) {
		t.Fatalf("공유 종류 read 정본이 바뀜: %s", raw)
	}
	withKey, err := idQueryDeclaration().CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(withKey, []byte(`"read":{"path_template":"/api/secret_report","id_query":"report_id","data_path":"."}`)) {
		t.Fatalf("쿼리 키 정본: %s", withKey)
	}
	a, _ := idQueryDeclaration().Digest()
	other := idQueryDeclaration()
	other.Types[2].Read.IDQuery = "other_id"
	if b, _ := other.Digest(); a == b || a == before {
		t.Fatal("쿼리 키가 다른 선언이 같은 digest")
	}
}

// 쿼리 키도 선언 칸이라 자격 모양 검사를 받는다(인증 헤더·토큰 모양이 저장·동결본에 들어가지 않게).
func TestDeclarationIDQueryCredentialField(t *testing.T) {
	d := idQueryDeclaration()
	if got := e3contract.CredentialField(d); got != "" {
		t.Fatalf("정상 키를 자격으로 봄: %s", got)
	}
	// 키 모양 규칙을 우회한 값(검사 전 선언)도 자격 검사는 칸 이름으로 알린다.
	d.Types[2].Read.IDQuery = "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJlc2lnbmF0dXJl"
	if got := e3contract.CredentialField(d); got != "types[2].read.id_query" {
		t.Fatalf("쿼리 키 칸 자격 검사: %q", got)
	}
}

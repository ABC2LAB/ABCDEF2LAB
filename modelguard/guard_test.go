package modelguard

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
)

// prompt는 모델 요청처럼 글을 JSON으로 직렬화한다(서버 예산 reserve가 json.Marshal로 검사하는 모양).
func prompt(t *testing.T, texts ...string) []byte {
	t.Helper()
	raw, err := json.Marshal(struct {
		System   []string
		Messages []map[string]string
	}{System: []string{"you are a tester"}, Messages: []map[string]string{{"text": strings.Join(texts, " ")}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// jsonOnce는 Go 기본 직렬화 한 겹의 본문이다(도구 결과에 JSON으로 쓴 글이 다시 직렬화되는 경우).
func jsonOnce(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw[1 : len(raw)-1])
}

func TestSourcesTableHasEveryKind(t *testing.T) {
	want := map[Kind]Source{
		KindLLMAPIKey: SourceOpenRouterAPIKey, KindRuleCredential: SourceRuleCredential, KindE3Marker: SourceE3Marker,
		KindAdminAPIToken: SourceJWTKey, KindE2CAPrivateKey: SourceE2CAKey, KindE2JournalKey: SourceE2JournalKey,
		KindE2AuthorityToken: SourceE2RemoteToken, KindAdminPassword: SourceAdminPasswordEnv,
	}
	if len(sources) != len(want) || len(Kinds()) != len(want) {
		t.Fatalf("표 줄 수 %d · 종류 %d, 기대 %d", len(sources), len(Kinds()), len(want))
	}
	for kind, src := range want {
		if got, ok := KindOf(src); !ok || got != kind {
			t.Fatalf("%s → %q, 기대 %q", src, got, kind)
		}
	}
	if _, ok := KindOf("unknown"); ok {
		t.Fatal("표에 없는 출처를 받음")
	}
	if err := NewList().Add("unknown", []byte("0123456789")); !errors.Is(err, ErrUnknownSource) {
		t.Fatalf("표에 없는 출처 = %v", err)
	}
}

func TestMarkerLengthIsAboveFloor(t *testing.T) {
	// E③ 표식은 32자 고정이고 하한(8바이트) 이상이다 — 표식이 짧아 시작 거부되는 일은 없다.
	if e3contract.MarkerLength != 32 || e3contract.MarkerLength < MinValueBytes {
		t.Fatalf("표식 길이 %d, 하한 %d", e3contract.MarkerLength, MinValueBytes)
	}
	if MinValueBytes != 8 {
		t.Fatalf("하한 %d, 기대 8", MinValueBytes)
	}
}

func TestAddRefusesShortRequiredValueAtomically(t *testing.T) {
	l := NewList()
	err := l.Add(SourceRuleCredential, []byte("long-enough-token"), []byte("short"))
	kind, ok := ErrorKind(err)
	if !errors.Is(err, ErrTooShort) || !ok || kind != KindRuleCredential {
		t.Fatalf("짧은 값 = %v (%q)", err, kind)
	}
	if strings.Contains(err.Error(), "short") && strings.Contains(err.Error(), "long-enough") {
		t.Fatal("오류에 값이 실림")
	}
	// 하나라도 짧으면 아무것도 넣지 않는다.
	if _, found := l.Find(prompt(t, "long-enough-token")); found {
		t.Fatal("거부된 묶음의 값이 목록에 남음")
	}
	// 7바이트는 거부, 8바이트는 받는다(하한 경계).
	if err := l.Add(SourceRuleCredential, []byte("1234567")); !errors.Is(err, ErrTooShort) {
		t.Fatalf("7바이트 = %v", err)
	}
	if err := l.Add(SourceRuleCredential, []byte("12345678")); err != nil {
		t.Fatalf("8바이트 = %v", err)
	}
	// 빈 값은 값이 없는 설정이라 건너뛴다.
	if err := l.Add(SourceOpenRouterAPIKey, nil, []byte{}); err != nil {
		t.Fatalf("빈 값 = %v", err)
	}
}

// 한 번에 넣은 값은 모두 목록에 들어간다(앞 몇 개만 넣지 않는다).
func TestAddKeepsEveryValueOfOneCall(t *testing.T) {
	l := NewList()
	values := []string{"first-protected-value", "second-protected-value", "third-protected-value"}
	if err := l.Add(SourceRuleCredential, []byte(values[0]), []byte(values[1]), []byte(values[2])); err != nil {
		t.Fatal(err)
	}
	for _, v := range values {
		if _, found := l.Find(prompt(t, v)); !found {
			t.Fatal("한 번에 넣은 값 일부가 빠짐")
		}
	}
}

func TestAddOptionalSkipsShortValues(t *testing.T) {
	l := NewList()
	if err := l.AddOptional(SourceRuleCredential, []byte("ko"), []byte("admin"), []byte("session-cookie-value")); err != nil {
		t.Fatal(err)
	}
	if _, found := l.Find(prompt(t, "lang=ko user admin")); found {
		t.Fatal("짧은 선택 값이 검사에 들어감")
	}
	if kind, found := l.Find(prompt(t, "cookie session-cookie-value")); !found || kind != KindRuleCredential {
		t.Fatal("긴 선택 값을 못 찾음")
	}
}

func TestFindTextValueForms(t *testing.T) {
	// 따옴표 · 역슬래시 · HTML 글자가 든 값도 직렬화 한 겹 · 두 겹 모양으로 찾는다.
	value := `p<a>"ss\word&1`
	l := NewList()
	if err := l.Add(SourceAdminPasswordEnv, []byte(value)); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"한 겹(원문을 글로)":        prompt(t, "pw="+value),
		"두 겹(JSON 글을 다시 글로)": prompt(t, `{"pw":"`+jsonOnce(t, value)+`"}`),
		"원문 바이트":             []byte("raw " + value + " tail"),
	}
	for name, input := range cases {
		if kind, found := l.Find(input); !found || kind != KindAdminPassword {
			t.Fatalf("%s: 못 찾음", name)
		}
	}
	if _, found := l.Find(prompt(t, "p<a>ss word")); found {
		t.Fatal("다른 글을 보호 값으로 봄")
	}
}

func TestFindMarkerForms(t *testing.T) {
	m, err := e3contract.NewMarker(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw := m.Reveal()
	defer clear(raw)
	l := NewList()
	if err := l.Add(SourceE3Marker, raw); err != nil {
		t.Fatal(err)
	}
	forms := e3contract.MarkerForms(m)
	if len(forms) != 6 {
		t.Fatalf("표식 모양 %d개", len(forms))
	}
	for i, f := range forms {
		// 직렬화하면 HTML 엔티티의 &는 &이 된다. 그래도 찾아야 한다.
		if kind, found := l.Find(prompt(t, "echo "+string(f))); !found || kind != KindE3Marker {
			t.Fatalf("모양 %d를 못 찾음", i)
		}
		if _, found := l.Find(prompt(t, `{"body":"`+jsonOnce(t, string(f))+`"}`)); !found {
			t.Fatalf("두 겹 모양 %d를 못 찾음", i)
		}
	}
	// 대소문자를 섞어도 찾는다.
	mixed := []byte(strings.ToUpper(string(raw[:16])) + string(raw[16:]))
	if _, found := l.Find(prompt(t, string(mixed))); !found {
		t.Fatal("대소문자 섞인 표식을 못 찾음")
	}
	// 앞 31자만 있으면 표식이 아니다.
	if _, found := l.Find(prompt(t, string(raw[:31]))); found {
		t.Fatal("표식 일부를 표식으로 봄")
	}
	if err := l.Add(SourceE3Marker, []byte("NOT-A-MARKER-NOT-A-MARKER-NOT-AB")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("모양이 틀린 표식 = %v", err)
	}
}

func TestFindEd25519PrivateKeyPEMForms(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	file := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	l := NewList()
	if err := l.Add(SourceE2CAKey, file); err != nil {
		t.Fatal(err)
	}
	body, ok := pemFileBody(file)
	if !ok {
		t.Fatal("본문을 못 꺼냄")
	}
	seed := key.Seed()
	cases := map[string]string{
		"PEM 파일 통째":       string(file),
		"본문 그대로":          body,
		"줄바꿈 없앤 본문":       strings.ReplaceAll(body, "\n", ""),
		"시드 hex":          hex.EncodeToString(seed),
		"시드 HEX":          strings.ToUpper(hex.EncodeToString(seed)),
		"시드 base64":       base64.StdEncoding.EncodeToString(seed),
		"시드 base64 채움 없음": base64.RawStdEncoding.EncodeToString(seed),
		"시드 base64url":    base64.RawURLEncoding.EncodeToString(seed),
	}
	for name, text := range cases {
		if kind, found := l.Find(prompt(t, "key: "+text)); !found || kind != KindE2CAPrivateKey {
			t.Fatalf("%s: 못 찾음", name)
		}
	}
	// PKCS#8 Ed25519 본문 앞부분은 모든 키가 같다. 다른 키의 PEM(같은 머리)을 이 키로 보지 않는다.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	otherDER, _ := x509.MarshalPKCS8PrivateKey(other)
	otherFile := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: otherDER})
	if _, found := l.Find(prompt(t, string(otherFile))); found {
		t.Fatal("다른 키를 이 키로 봄(공통 머리만으로 걸림)")
	}
	if !bytes.HasPrefix(otherDER, der[:16]) {
		t.Fatal("시험 전제: PKCS#8 Ed25519 머리가 같아야 함")
	}
	if err := l.Add(SourceE2CAKey, []byte("not a pem file at all")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PEM 아님 = %v", err)
	}
}

func TestListNeverPrintsValues(t *testing.T) {
	secret := "do-not-print-this-secret-value"
	l := NewList()
	if err := l.Add(SourceJWTKey, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(l)
	text := fmt.Sprintf("%v %+v %#v %s %q %x", l, l, l, l, l, l) + string(encoded)
	if strings.Contains(text, secret) || strings.Contains(text, hex.EncodeToString([]byte(secret))) {
		t.Fatal("목록을 찍으면 값이 보임")
	}
}

func TestAddDeduplicatesAndNilList(t *testing.T) {
	l := NewList()
	for range 3 {
		if err := l.Add(SourceJWTKey, []byte("same-jwt-key-value")); err != nil {
			t.Fatal(err)
		}
	}
	if len(l.entries) != 1 {
		t.Fatalf("같은 값 %d번 들어감", len(l.entries))
	}
	var none *List
	if _, found := none.Find([]byte("anything")); found {
		t.Fatal("nil 목록이 걸림")
	}
	if _, found := l.Find(nil); found {
		t.Fatal("빈 입력이 걸림")
	}
	if err := none.Add(SourceJWTKey, []byte("same-jwt-key-value")); err == nil {
		t.Fatal("nil 목록에 넣기가 성공함")
	}
}

// BenchmarkFind는 큰 모델 요청(1 MiB)에서 목록 전부(종류마다 값 하나, CA 키 포함)를 찾는 시간이다.
func BenchmarkFind(b *testing.B) {
	l := NewList()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	m, _ := e3contract.NewMarker(rand.Reader)
	for src, v := range map[Source][]byte{
		SourceOpenRouterAPIKey: []byte("sk-or-v1-benchmark-key-000000000000"), SourceRuleCredential: []byte("Bearer benchmark-token-0000"),
		SourceE3Marker: m.Reveal(), SourceJWTKey: []byte(strings.Repeat("ab", 32)), SourceE2CAKey: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		SourceE2JournalKey: []byte(strings.Repeat("cd", 16)), SourceE2RemoteToken: []byte(strings.Repeat("ef", 32)), SourceAdminPasswordEnv: []byte("benchmark-admin-password"),
	} {
		if err := l.Add(src, v); err != nil {
			b.Fatal(err)
		}
	}
	input := bytes.Repeat([]byte(`{"type":"text","text":"HTTP/1.1 200 OK content-type: application/json {\"id\":1,\"name\":\"x\"}"},`), (1<<20)/80)
	b.SetBytes(int64(len(input)))
	b.ResetTimer()
	for range b.N {
		if _, found := l.Find(input); found {
			b.Fatal("걸리면 안 됨")
		}
	}
}

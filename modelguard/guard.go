// Package modelguard는 모델 호출을 보내기 전에 프롬프트에 보호 값(우리 제어 비밀 · E② 규칙 자격 헤더 · E③ 표식)이 들었는지
// 찾는다(CLAUDE.md 절대 규칙 2, 2026-11-27 최민준 결정). 검사 함수(List.Find)와 목록(List)은 여기 하나다.
//
// 값은 그 값이 처음 생기는 자리(회차 예산 · 서버 · E② 정책 적재 · 표식 등록)에서 Add로 넣고, 어느 출처를 어떤 종류로 어떤
// 모양으로 찾는지는 아래 sources 표가 정한다. 새 보호 값은 표에 한 줄을 더하고 그 값이 생기는 자리에서 Add를 부른다.
//
// 시험 계정 비밀번호와 대상이 발급한 세션 값은 모델 입력에 넣어도 되는 값이라(절대 규칙 2, 2026-11-23·11-26) 이 목록에
// 넣지 않는다. 값은 목록 안에만 두고 오류 · 로그 · 기록에는 종류(Kind)만 남긴다.
package modelguard

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/e3contract"
)

// Kind는 걸린 보호 값의 종류다. 기록에는 이 값만 남긴다(값 · 값 일부 · 해시 앞부분은 남기지 않는다).
type Kind string

const (
	KindLLMAPIKey        Kind = "llm_api_key"
	KindRuleCredential   Kind = "rule_credential"
	KindE3Marker         Kind = "e3_marker"
	KindAdminAPIToken    Kind = "admin_api_token"
	KindE2CAPrivateKey   Kind = "e2_ca_private_key"
	KindE2JournalKey     Kind = "e2_journal_key"
	KindE2AuthorityToken Kind = "e2_authority_token"
	KindAdminPassword    Kind = "admin_password"
)

// Source는 보호 값의 출처다. 같은 종류라도 출처마다 찾는 모양이 다를 수 있어 따로 둔다.
type Source string

const (
	// SourceOpenRouterAPIKey는 외부 모델(OpenRouter) 프로필의 API 키다(제품 llm_profiles.api_key). 로컬 모델 프로필의 자리표시
	// 값(local-managed)은 키가 아니라 넣지 않는다.
	SourceOpenRouterAPIKey Source = "openrouter_api_key"
	// SourceRuleCredential은 E② 정책 규칙의 자격 헤더 원문과 파생 값이다(e2proxy.RuleCredentialParts).
	SourceRuleCredential Source = "e2_rule_credential"
	// SourceE3Marker는 확정 단계 보호 표식이다(e2proxy.Execution.RegisterProgramMarker가 넣는다).
	SourceE3Marker Source = "e3_program_marker"
	// SourceJWTKey는 관리 API 토큰의 서명 원본(keys/jwt.key)이다. 토큰 자체는 요청마다 지나가 미리 넣을 수 없다.
	SourceJWTKey Source = "jwt_key"
	// SourceE2CAKey는 E② 정책 CA 개인키 PEM이다.
	SourceE2CAKey Source = "e2_ca_key"
	// SourceE2JournalKey는 E② 정책 audit_key(Host 모드면 화면 사본 저널 키, 아니면 로컬 저널 키)다.
	SourceE2JournalKey Source = "e2_journal_key"
	// SourceE2RemoteToken은 평가 엔진(cmd/artex)의 원격 E② 권한 토큰이다.
	SourceE2RemoteToken Source = "e2_remote_token"
	// SourceAdminPasswordEnv는 평가 엔진의 관리자 비밀번호 평문(ARTEX_ADMIN_PASSWORD)이다.
	SourceAdminPasswordEnv Source = "admin_password_env"
)

// MinValueBytes는 보호 값의 하한이다. 짧은 값은 흔한 글과 겹쳐 정상 회차를 멈추므로, 꼭 지킬 값(Add)이 이보다 짧으면 회차를
// 시작하지 않고, 빠져도 되는 파생 값(AddOptional)은 검사에서 뺀다. E② 출력 가림 하한(8바이트)과 같다.
const MinValueBytes = 8

type spec struct {
	kind Kind
	// forms는 값 하나에서 찾을 모양들을 만든다. 모델 입력은 JSON으로 직렬화해 보내므로 모양마다 JSON 이스케이프 판도 넣는다.
	forms func([]byte) ([][]byte, error)
	// fold는 ASCII 대소문자를 무시하고 찾는지다.
	fold bool
}

// sources는 출처 → 종류 · 찾는 모양 표다. 새 보호 값은 여기 한 줄을 더한다.
var sources = map[Source]spec{
	SourceOpenRouterAPIKey: {kind: KindLLMAPIKey, forms: textForms},
	SourceRuleCredential:   {kind: KindRuleCredential, forms: textForms},
	SourceE3Marker:         {kind: KindE3Marker, forms: markerForms, fold: true},
	SourceJWTKey:           {kind: KindAdminAPIToken, forms: textForms},
	SourceE2CAKey:          {kind: KindE2CAPrivateKey, forms: privateKeyPEMForms},
	SourceE2JournalKey:     {kind: KindE2JournalKey, forms: textForms},
	SourceE2RemoteToken:    {kind: KindE2AuthorityToken, forms: textForms},
	SourceAdminPasswordEnv: {kind: KindAdminPassword, forms: textForms},
}

// Kinds는 표에 있는 종류들이다(겹치면 한 번). 진단 로그 어휘와 대조하는 시험이 쓴다.
func Kinds() []Kind {
	seen := map[Kind]bool{}
	var out []Kind
	for _, s := range sources {
		if !seen[s.kind] {
			seen[s.kind] = true
			out = append(out, s.kind)
		}
	}
	return out
}

// KindOf는 출처의 종류다. 표에 없는 출처면 false다.
func KindOf(src Source) (Kind, bool) {
	s, ok := sources[src]
	return s.kind, ok
}

var (
	// ErrTooShort는 꼭 지킬 보호 값이 MinValueBytes보다 짧다는 뜻이다. 회차를 시작하지 않는다.
	ErrTooShort = errors.New("modelguard: protected value too short")
	// ErrInvalid는 보호 값을 찾을 모양으로 바꾸지 못했다는 뜻이다(표식 모양이 아님 · PEM이 아님 등).
	ErrInvalid = errors.New("modelguard: protected value invalid")
	// ErrUnknownSource는 표에 없는 출처다.
	ErrUnknownSource = errors.New("modelguard: unknown source")
)

// ValueError는 넣지 못한 보호 값의 종류와 까닭이다. 값은 싣지 않는다.
type ValueError struct {
	Kind Kind
	Err  error
}

func (e *ValueError) Error() string { return "modelguard: " + string(e.Kind) + ": " + e.Err.Error() }
func (e *ValueError) Unwrap() error { return e.Err }

// ErrorKind는 err에 실린 보호 값 종류다. ValueError가 아니면 false다.
func ErrorKind(err error) (Kind, bool) {
	var v *ValueError
	if errors.As(err, &v) {
		return v.Kind, true
	}
	return "", false
}

type entry struct {
	kind  Kind
	fold  bool
	forms [][]byte
}

// List는 한 회차(또는 한 호출 묶음)의 보호 값 목록이다. 여러 고루틴이 함께 쓴다. 값은 밖으로 내보내지 않는다.
type List struct {
	mu      sync.RWMutex
	entries []entry
	// seen은 같은 출처의 같은 값을 다시 넣지 않으려는 표다. 값 사본 대신 해시만 둔다.
	seen map[[sha256.Size]byte]struct{}
}

// NewList는 빈 목록이다.
func NewList() *List { return &List{seen: map[[sha256.Size]byte]struct{}{}} }

func (*List) String() string                 { return "modelguard.List[protected]" }
func (l *List) GoString() string             { return l.String() }
func (l *List) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, l.String()) }
func (l *List) LogValue() slog.Value         { return slog.StringValue(l.String()) }
func (*List) MarshalJSON() ([]byte, error)   { return []byte(`"[protected]"`), nil }
func (*List) MarshalText() ([]byte, error)   { return []byte("[protected]"), nil }
func (*List) MarshalBinary() ([]byte, error) { return nil, ErrInvalid }

// Add는 꼭 지킬 보호 값을 넣는다. 빈 값은 값이 없는 설정이라 건너뛴다. 하나라도 MinValueBytes보다 짧거나 모양으로 바꾸지
// 못하면 아무것도 넣지 않고 그 종류를 실은 ValueError다.
func (l *List) Add(src Source, values ...[]byte) error { return l.add(src, false, values) }

// AddOptional은 빠져도 되는 파생 값을 넣는다. MinValueBytes보다 짧은 값은 검사에서 뺀다(오류 아님).
func (l *List) AddOptional(src Source, values ...[]byte) error { return l.add(src, true, values) }

func (l *List) add(src Source, optional bool, values [][]byte) error {
	s, ok := sources[src]
	if !ok {
		return ErrUnknownSource
	}
	if l == nil {
		return &ValueError{Kind: s.kind, Err: ErrInvalid}
	}
	type prepared struct {
		key   [sha256.Size]byte
		forms [][]byte
	}
	ready := make([]prepared, 0, len(values))
	for _, v := range values {
		if len(v) == 0 {
			continue
		}
		if len(v) < MinValueBytes {
			if optional {
				continue
			}
			return &ValueError{Kind: s.kind, Err: ErrTooShort}
		}
		forms, err := s.forms(v)
		if err != nil || len(forms) == 0 {
			return &ValueError{Kind: s.kind, Err: ErrInvalid}
		}
		if s.fold {
			for i := range forms {
				forms[i] = asciiLower(forms[i])
			}
		}
		h := sha256.New()
		h.Write([]byte(src))
		h.Write([]byte{0})
		h.Write(v)
		var key [sha256.Size]byte
		copy(key[:], h.Sum(nil))
		ready = append(ready, prepared{key: key, forms: unique(forms)})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[[sha256.Size]byte]struct{}{}
	}
	for _, p := range ready {
		if _, dup := l.seen[p.key]; dup {
			continue
		}
		l.seen[p.key] = struct{}{}
		l.entries = append(l.entries, entry{kind: s.kind, fold: s.fold, forms: p.forms})
	}
	return nil
}

// Find는 input에 목록 값의 어느 모양이든 있으면 처음 걸린 값의 종류를 돌려준다. 검사 함수는 이것 하나다(보내기 전 검사와
// ⑥-2c 기록 전 검사가 함께 쓴다). 빈 목록이나 nil 목록은 늘 false다.
func (l *List) Find(input []byte) (Kind, bool) {
	if l == nil || len(input) == 0 {
		return "", false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	var folded []byte
	for _, e := range l.entries {
		hay := input
		if e.fold {
			if folded == nil {
				folded = asciiLower(input)
			}
			hay = folded
		}
		for _, f := range e.forms {
			if bytes.Contains(hay, f) {
				return e.kind, true
			}
		}
	}
	return "", false
}

// asciiLower는 ASCII 대문자만 소문자로 바꾼 사본이다. Unicode 대소문자 접기는 바이트 길이를 바꿀 수 있어 쓰지 않는다.
func asciiLower(b []byte) []byte {
	out := bytes.Clone(b)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + ('a' - 'A')
		}
	}
	return out
}

func unique(forms [][]byte) [][]byte {
	out := make([][]byte, 0, len(forms))
	seen := map[string]bool{}
	for _, f := range forms {
		if len(f) == 0 || seen[string(f)] {
			continue
		}
		seen[string(f)] = true
		out = append(out, f)
	}
	return out
}

// jsonBody는 s를 JSON 문자열로 쓴 본문(따옴표 뺌)이다. escapeHTML은 Go encoding/json 기본값(<·>·&를 < 등으로)이다.
func jsonBody(s string, escapeHTML bool) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(escapeHTML)
	// 문자열 인코딩은 실패하지 않는다(잘못된 UTF-8은 U+FFFD로 바뀐다).
	_ = enc.Encode(s)
	out := strings.TrimSuffix(b.String(), "\n")
	return out[1 : len(out)-1]
}

// textForms는 글 값의 원문과 JSON 이스케이프 모양이다. 모델 요청은 Go encoding/json으로 직렬화해 검사하므로(서버 예산
// reserve) 한 겹은 Go 기본 이스케이프로, 도구 결과처럼 이미 JSON으로 한 번 쓴 글이 다시 직렬화되는 두 겹은 앞 겹이 Go 기본 ·
// HTML 이스케이프 없음인 두 경우를 넣는다. 원문과 HTML 이스케이프 없는 한 겹은 다른 직렬화(⑥-2c wire 바이트)용이다.
func textForms(v []byte) ([][]byte, error) {
	s := string(v)
	once, onceNoHTML := jsonBody(s, true), jsonBody(s, false)
	return [][]byte{bytes.Clone(v), []byte(once), []byte(onceNoHTML), []byte(jsonBody(once, true)), []byte(jsonBody(onceNoHTML, true))}, nil
}

// markerForms는 E③ 표식의 모양이다: e3contract.MarkerFormsOf(원문 · 대문자 · JSON \u · URL %XX · HTML 숫자 엔티티 10진 · 16진)
// 각각에 textForms를 덧씌운다(HTML 엔티티의 &는 직렬화하면 &이 된다). 대소문자는 무시하고 찾는다(spec.fold).
func markerForms(v []byte) ([][]byte, error) {
	base := e3contract.MarkerFormsOf(v)
	if base == nil {
		return nil, ErrInvalid
	}
	var out [][]byte
	for _, b := range base {
		forms, _ := textForms(b)
		out = append(out, forms...)
	}
	return out, nil
}

// privateKeyPEMForms는 PEM 개인키의 모양이다: 파일의 본문 그대로(머리 · 꼬리 줄 사이), 표준 64자 줄 본문, 줄바꿈 없앤 본문,
// 그리고 Ed25519면 32바이트 시드의 hex(소문자 · 대문자) · base64(표준 · URL, 채움 있음 · 없음). PKCS#8 Ed25519 키의 본문
// 앞부분은 모든 키가 같으므로 본문은 통째로만 찾는다. 각 모양에 textForms를 덧씌운다.
func privateKeyPEMForms(v []byte) ([][]byte, error) {
	var base []string
	rest := v
	blocks := 0
	for {
		var block *pem.Block
		start := len(v) - len(rest)
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		blocks++
		if body, ok := pemFileBody(v[start : len(v)-len(rest)]); ok {
			base = append(base, body)
		}
		base = append(base, strings.TrimSpace(pemCanonicalBody(block)), base64.StdEncoding.EncodeToString(block.Bytes))
		if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if ed, ok := key.(ed25519.PrivateKey); ok {
				seed := ed.Seed()
				h := hex.EncodeToString(seed)
				base = append(base, h, strings.ToUpper(h), base64.StdEncoding.EncodeToString(seed), base64.RawStdEncoding.EncodeToString(seed),
					base64.URLEncoding.EncodeToString(seed), base64.RawURLEncoding.EncodeToString(seed))
			}
		}
	}
	if blocks == 0 {
		return nil, ErrInvalid
	}
	var out [][]byte
	for _, b := range base {
		if len(b) < MinValueBytes {
			continue
		}
		forms, _ := textForms([]byte(b))
		out = append(out, forms...)
	}
	return out, nil
}

// pemFileBody는 PEM 블록 하나의 원문에서 머리 줄과 꼬리 줄 사이 본문을 그대로 꺼낸다(줄바꿈 포함, 앞뒤 공백만 뺌).
func pemFileBody(raw []byte) (string, bool) {
	text := string(raw)
	begin := strings.Index(text, "-----BEGIN ")
	if begin < 0 {
		return "", false
	}
	nl := strings.IndexByte(text[begin:], '\n')
	if nl < 0 {
		return "", false
	}
	bodyStart := begin + nl + 1
	end := strings.Index(text[bodyStart:], "-----END ")
	if end < 0 {
		return "", false
	}
	body := strings.TrimSpace(text[bodyStart : bodyStart+end])
	return body, body != ""
}

// pemCanonicalBody는 블록을 표준 PEM(64자 줄)으로 다시 쓴 본문이다. 파일이 다른 줄 폭이어도 표준 모양으로 새는 것을 찾는다.
func pemCanonicalBody(block *pem.Block) string {
	encoded := string(pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes}))
	body, _ := pemFileBody([]byte(encoded))
	return body
}

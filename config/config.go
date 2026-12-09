// Package config loads runtime configuration from a JSON file, with environment
// variables taking precedence. Currently it carries the PostgreSQL connection.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Database is the PostgreSQL connection config. Either set DSN directly, or set
// the component fields and a DSN is assembled from them.
type Database struct {
	DSN      string `json:"dsn"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	DBName   string `json:"dbname"`
	SSLMode  string `json:"sslmode"`
}

// Config is the on-disk config file shape.
type Config struct {
	Database Database `json:"database"`
	SkillDir string   `json:"skill_dir"`
	// Language is the bootstrap/default user-facing output language for the
	// artex-global ("en"/"ko"/"zh"/"es"/"ja"). Empty → DefaultLanguage. At
	// runtime a value stored in the settings table (edited in the UI) overrides it.
	Language string `json:"language"`
}

// SupportedLanguages lists the user-facing output languages artex-global can
// switch between. Agent output, UI strings and backend messages all key off these.
var SupportedLanguages = []string{"ko"}

// DefaultLanguage is the only user-facing language. 사람이 보는 글은 한국어 하나다(CLAUDE.md 엔진 언어 규칙).
const DefaultLanguage = "ko"

// NormalizeLanguage lower-cases and validates a language code, returning "" when
// the code is empty or unsupported (so callers can fall through to the next source).
func NormalizeLanguage(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	for _, c := range SupportedLanguages {
		if c == code {
			return c
		}
	}
	return ""
}

// SetCurrentLanguage wires the runtime resolver for the active user-facing
// output language picked at runtime (settings table) layered over the bootstrap
// default. It is the single source backend display strings (enum labels, etc.)
// read through ActiveLanguage. A nil resolver (unit tests / standalone) makes
// ActiveLanguage fall back to "ko", which keeps the Korean localization golden
// tests green.
var currentLanguage struct {
	sync.RWMutex
	fn func() string
}

// SetCurrentLanguage installs the process-wide runtime language resolver and
// returns the previously installed resolver. The resolver is snapshotted under
// the lock, but always invoked after releasing it so callbacks may re-enter
// this package (including by replacing the resolver).
func SetCurrentLanguage(fn func() string) (previous func() string) {
	currentLanguage.Lock()
	previous = currentLanguage.fn
	currentLanguage.fn = fn
	currentLanguage.Unlock()
	return previous
}

// ActiveLanguage resolves the language for backend display strings. Precedence:
// the runtime hook (settings table, via the server) over an unwired fallback of
// "ko". Production always wires SetCurrentLanguage, so a fresh deploy resolves to the
// configured default (DefaultLanguage = "en") through that hook; the "ko" fallback
// only applies when the hook is absent (unit tests / standalone), so the Korean
// localization golden tests hold without each having to pin the language.
func ActiveLanguage() string {
	currentLanguage.RLock()
	fn := currentLanguage.fn
	currentLanguage.RUnlock()
	if fn != nil {
		if v := NormalizeLanguage(fn()); v != "" {
			return v
		}
	}
	return "ko"
}

// Language resolves the default user-facing output language with precedence:
//
//	env ARTEX_LANG  >  config file (language)  >  DefaultLanguage
//
// This is the bootstrap default only. The runtime value a user picks in the UI is
// stored in the settings table and takes precedence over this — the server layers
// the two and wires the result into the agent and message catalogs.
func Language() string {
	if v := NormalizeLanguage(os.Getenv("ARTEX_LANG")); v != "" {
		return v
	}
	if v := NormalizeLanguage(Load().Language); v != "" {
		return v
	}
	return DefaultLanguage
}

// BaseDir is the directory that anchors all runtime artifacts (config.json and
// the data/ store). It is the directory the running binary lives in, so a
// distributed executable keeps its files next to itself on any OS (Windows,
// Linux, …) regardless of the working directory it is launched from.
//
// When launched via `go run`, the binary is throwaway: it sits either in a temp
// build dir (cache miss → fresh link) OR straight inside the Go build cache
// (cache hit → run from $GOCACHE/.../...-d). We detect both and fall back to the
// current working directory so dev artifacts (data/, transcripts) and config
// resolve against the project dir, not the throwaway binary's location.
func BaseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir := filepath.Dir(exe)
	if isGoRunDir(dir) {
		return "." // throwaway `go run` binary → use CWD
	}
	return dir
}

// isGoRunDir reports whether dir is where `go run` parked its executable: under
// the system temp dir (cache miss), or anywhere inside a Go build cache
// (…/go-build/…, the cache-hit case — NOT under os.TempDir(), which is why the
// old temp-only check failed intermittently). In both cases the binary is
// throwaway, so config/data must resolve against the CWD.
func isGoRunDir(dir string) bool {
	if tmp := os.TempDir(); tmp != "" {
		if rel, err := filepath.Rel(tmp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == "go-build" {
			return true
		}
	}
	return false
}

// Path returns the config file path. Resolution order:
//  1. env ARTEX_CONFIG (explicit override)
//  2. ./config.json in the current working directory (running from the project
//     dir — robust no matter where `go run` placed the temp/cached binary)
//  3. config.json next to the executable (a distributed binary keeps it beside)
//
// The first existing file wins. If none exist, the CWD path is returned so the
// "not found" message points at the project dir the user most likely expected.
func Path() string {
	if v := strings.TrimSpace(os.Getenv("ARTEX_CONFIG")); v != "" {
		return v
	}
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "config.json"))
	}
	candidates = append(candidates, filepath.Join(BaseDir(), "config.json"))
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[0]
}

// Load reads and parses the config file. A missing/unreadable file yields a zero
// Config (so callers fall back to defaults) rather than an error.
func Load() Config {
	var c Config
	b, err := os.ReadFile(Path())
	if err != nil {
		return c
	}
	_ = json.Unmarshal(b, &c)
	return c
}

// SkillDir returns the skill root directory with precedence:
//
//	env ARTEX_SKILL_DIR  >  config file (skill_dir)  >  BaseDir()/skills
//
// The directory is created if it does not exist.
func SkillDir() string {
	var d string
	if v := strings.TrimSpace(os.Getenv("ARTEX_SKILL_DIR")); v != "" {
		d = v
	} else if v := strings.TrimSpace(Load().SkillDir); v != "" {
		d = v
	} else {
		d = filepath.Join(BaseDir(), "skills")
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

// PostgresDSN resolves the connection string with precedence:
//
//	env ARTEX_PG_DSN  >  config file (database.dsn, or assembled from fields)
//
// There is NO built-in fallback: when neither source supplies a database config,
// it returns an error naming the config path it inspected, so startup fails loudly
// instead of silently connecting to a wrong default. source describes where the
// DSN came from (for startup logging).
func PostgresDSN() (dsn, source string, err error) {
	if v := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")); v != "" {
		return v, trCfg("환경 변수 ARTEX_PG_DSN"), nil
	}
	db := Load().Database
	if d := strings.TrimSpace(db.DSN); d != "" {
		return d, fmt.Sprintf(trCfg("설정 파일 %s (database.dsn)"), Path()), nil
	}
	if db.Host != "" || db.DBName != "" || db.User != "" {
		return db.buildDSN(), fmt.Sprintf(trCfg("설정 파일 %s (database 필드)"), Path()), nil
	}
	return "", "", fmt.Errorf(trCfg("데이터베이스 설정을 찾을 수 없습니다: 환경 변수 ARTEX_PG_DSN 이 설정되어 있지 않고, 설정 파일 %s 에도 database (dsn 또는 host/user/dbname) 설정이 없습니다. 설정 파일을 만들거나 환경 변수를 설정한 뒤 다시 시도하세요"), Path())
}

func (d Database) buildDSN() string {
	host := d.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := d.Port
	if port == 0 {
		port = 5432
	}
	ssl := d.SSLMode
	if ssl == "" {
		ssl = "disable"
	}
	u := url.URL{
		Scheme: "postgres",
		Host:   host + ":" + strconv.Itoa(port),
		Path:   "/" + d.DBName,
	}
	if d.User != "" {
		if d.Password != "" {
			u.User = url.UserPassword(d.User, d.Password)
		} else {
			u.User = url.User(d.User)
		}
	}
	u.RawQuery = url.Values{"sslmode": {ssl}}.Encode()
	return u.String()
}

// redactedDSN은 읽지 못한 DSN 대신 로그에 남기는 고정 표시다. 비밀번호가 어디 있는지 모르는 원문을 남기지 않는다.
const redactedDSN = "[unparsable DSN]"

func dsnSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

// redactKeywordDSN은 libpq keyword/value의 값 경계를 따라가며 password 값만 바꾼다.
// 형식이 깨진 뒤에는 비밀번호 경계를 알 수 없으므로 원문을 표시하지 않는다.
func redactKeywordDSN(dsn string) string {
	var result strings.Builder
	last, i := 0, 0
	masked := false
	for i < len(dsn) {
		for i < len(dsn) && dsnSpace(dsn[i]) {
			i++
		}
		if i == len(dsn) {
			break
		}
		keyStart := i
		for i < len(dsn) && !dsnSpace(dsn[i]) && dsn[i] != '=' {
			i++
		}
		keyEnd := i
		for i < len(dsn) && dsnSpace(dsn[i]) {
			i++
		}
		if keyStart == keyEnd || i == len(dsn) || dsn[i] != '=' {
			return redactedDSN
		}
		i++
		for i < len(dsn) && dsnSpace(dsn[i]) {
			i++
		}
		valueStart := i
		if i < len(dsn) && dsn[i] == '\'' {
			i++
			for {
				if i == len(dsn) {
					return redactedDSN
				}
				if dsn[i] == '\\' {
					i++
					if i == len(dsn) {
						return redactedDSN
					}
					i++
					continue
				}
				if dsn[i] == '\'' {
					i++
					break
				}
				i++
			}
			if i < len(dsn) && !dsnSpace(dsn[i]) {
				return redactedDSN
			}
		} else {
			for i < len(dsn) && !dsnSpace(dsn[i]) {
				if dsn[i] == '\\' {
					i++
					if i == len(dsn) {
						return redactedDSN
					}
				}
				i++
			}
		}
		if strings.EqualFold(dsn[keyStart:keyEnd], "password") {
			result.WriteString(dsn[last:valueStart])
			result.WriteString("****")
			last = i
			masked = true
		}
	}
	if !masked {
		return dsn
	}
	result.WriteString(dsn[last:])
	return result.String()
}

// Redact는 로그용 DSN 표시다(비밀번호를 가림). URL 형식(postgres://)은 사용자 정보의 비밀번호와 password 질의를, keyword/value
// 형식은 password 값을 가린다. 예전에는 URL만 가려 keyword 형식 DSN(제품 설치가 쓰는 모양)의 비밀번호가 db.Open 연결 실패
// 오류에 그대로 실렸다(2026-12-09, PR #1243 리뷰). URL 형식인데 읽지 못하면 원문 대신 고정 표시를 돌려준다.
func Redact(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "postgres://") && !strings.HasPrefix(lower, "postgresql://") {
		return redactKeywordDSN(dsn)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return redactedDSN
	}
	masked := false
	if u.User != nil {
		if _, hasPw := u.User.Password(); hasPw {
			u.User = url.UserPassword(u.User.Username(), "****")
			masked = true
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return redactedDSN
	}
	queryMasked := false
	for key := range q {
		if strings.EqualFold(key, "password") {
			q[key] = []string{"****"}
			masked = true
			queryMasked = true
		}
	}
	if !masked {
		return dsn
	}
	if queryMasked {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

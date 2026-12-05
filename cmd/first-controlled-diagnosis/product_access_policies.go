package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/server"
)

// 후보별 접근통제 정책 확인(계약 docs/contracts/access-policy-confirmation.md). 접근통제 후보를 판단하는 데 필요한 정상 권한 정책을
// 운영자가 답하면 대상 단위 저널(access-policies/)에 판(版)으로 남긴다. 정책은 대상 판·종류·메서드·경로 틀에 묶이고, 대상 판이
// 바뀌거나 승인이 만료되면 무효다. 정책 답변은 송신 승인이 아니고 취약점 확정도 아니다. 끝난 회차의 동결 정책·판정은 바꾸지 않는다.

const (
	accessPolicyVersion = "access-policy/v1"
	// accessPolicyNoteMaxRunes는 운영자 메모 상한이다(가리지 않는 원문).
	accessPolicyNoteMaxRunes = 500
	// accessPolicyMaxPerTarget은 대상 하나의 정책 판 상한이다(저널·메모리 상한).
	accessPolicyMaxPerTarget = 4096
	// accessPolicyTemplateMaxBytes는 경로 틀 상한이다(관찰 경로 원문 상한과 같다).
	accessPolicyTemplateMaxBytes = 2048
)

// 정책 종류: 객체 수준(BOLA·IDOR)과 기능 수준(BFLA).
const (
	accessPolicyObject   = server.AccessPolicyObject
	accessPolicyFunction = server.AccessPolicyFunction
)

// 운영자 선택지(계약 §3). unknown은 '잘 모르겠어요'다 — 정책이 아니어서 질문을 닫지 않는다.
var accessPolicyChoices = map[string]map[string]bool{
	accessPolicyObject:   {"owner_only": true, "same_org": true, "delegated": true, "public": true, "other": true, "unknown": true},
	accessPolicyFunction: {"admin_only": true, "role_specific": true, "any_authenticated": true, "public": true, "other": true, "unknown": true},
}

// accessPolicyStructured는 선택지를 판정 입력 모양으로 옮긴 것이다(계약 §5). 프로그램이 정하고 모델·운영자 원문으로 바꾸지 않는다.
type accessPolicyStructured struct {
	// object: expected_access(owner_only·shared_scope·public·unknown), sharing(resolved_none·unresolved·not_applicable)
	ExpectedAccess string `json:"expected_access,omitempty"`
	Sharing        string `json:"sharing,omitempty"`
	// function: member_access(deny·allow·unknown), exception(resolved_none·unknown)
	MemberAccess string `json:"member_access,omitempty"`
	Exception    string `json:"exception,omitempty"`
}

func accessPolicyStructuredOf(kind, choice string) accessPolicyStructured {
	switch kind + "/" + choice {
	case "object/owner_only":
		return accessPolicyStructured{ExpectedAccess: "owner_only", Sharing: "resolved_none"}
	case "object/same_org", "object/delegated":
		return accessPolicyStructured{ExpectedAccess: "shared_scope", Sharing: "unresolved"}
	case "object/public":
		return accessPolicyStructured{ExpectedAccess: "public", Sharing: "not_applicable"}
	case "function/admin_only":
		return accessPolicyStructured{MemberAccess: "deny", Exception: "resolved_none"}
	case "function/any_authenticated", "function/public":
		return accessPolicyStructured{MemberAccess: "allow", Exception: "resolved_none"}
	case "function/role_specific", "function/other", "function/unknown":
		return accessPolicyStructured{MemberAccess: "unknown", Exception: "unknown"}
	}
	return accessPolicyStructured{ExpectedAccess: "unknown", Sharing: "unresolved"}
}

// accessPolicyScope는 정책이 붙는 범위다(대상·판은 저장 줄이 따로 가진다).
type accessPolicyScope struct {
	Kind         string `json:"kind"`
	Method       string `json:"method"`
	PathTemplate string `json:"path_template"`
}

// accessPolicySource는 그 답을 받은 후보다(감사·연결용, 판정 입력 아님).
type accessPolicySource struct {
	TaskID         string `json:"task_id"`
	CandidateID    int64  `json:"candidate_id"`
	EvidenceDigest string `json:"evidence_digest"`
	CallRef        string `json:"call_ref"`
}

// productAccessPolicy는 정책 판 하나(저널 줄)다. Digest는 Digest 칸을 비운 정본 바이트의 SHA-256이다.
type productAccessPolicy struct {
	Version        string `json:"version"`
	ID             string `json:"id"`
	TargetID       string `json:"target_id"`
	TargetRevision uint64 `json:"target_revision"`
	accessPolicyScope
	Choice string `json:"choice"`
	Note   string `json:"note,omitempty"`
	// ReadOnly는 운영자가 이 기능이 데이터·설정을 바꾸지 않는 조회라고 진술했는지다(기능 수준만, 사용자 결정 D1). 메서드 이름으로
	// 추정하지 않는다. 거짓이면 칸이 빠져 기존 판의 정본 바이트·digest가 그대로다.
	ReadOnly bool `json:"read_only,omitempty"`
	// DataPath는 운영자가 이 기능의 관리자 전용 보호 데이터라고 확인한 응답 JSON 위치다(기능 수준만, R4). 원본 후보의 응답 구조
	// 근거에 있는 위치만 받고(정책 저장 때 대조), 후속 비교 전에 이 판 digest로 동결된다. 비우면 본문 전체(.)를 비교한다(기존
	// 동작). 비우면 칸이 빠져 기존 판의 정본 바이트·digest가 그대로다.
	DataPath   string                 `json:"data_path,omitempty"`
	Structured accessPolicyStructured `json:"structured"`
	StatedBy   string                 `json:"stated_by"`
	StatedAt   time.Time              `json:"stated_at"`
	Supersedes string                 `json:"supersedes,omitempty"`
	Source     accessPolicySource     `json:"source"`
	Digest     string                 `json:"digest"`
}

func (p productAccessPolicy) digest() (string, error) {
	p.Digest = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

var (
	accessPolicyMethod = regexp.MustCompile(`^[A-Z]{1,16}$`)
	accessPolicyID     = regexp.MustCompile(`^ap-[0-9a-f]{32}$`)
	accessPolicyCall   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	accessPolicyTask   = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

// validAccessPolicyScope는 범위 모양 검사다. 경로 틀은 '/'로 시작하고 질의·조각·공백·제어 문자가 없으며 {id} 말고 중괄호가 없다.
func validAccessPolicyScope(s accessPolicyScope) bool {
	if accessPolicyChoices[s.Kind] == nil || !accessPolicyMethod.MatchString(s.Method) || !strings.HasPrefix(s.PathTemplate, "/") ||
		len(s.PathTemplate) > accessPolicyTemplateMaxBytes || strings.ContainsAny(s.PathTemplate, "?# \t\r\n") {
		return false
	}
	rest := strings.ReplaceAll(s.PathTemplate, "{id}", "")
	return !strings.ContainsAny(rest, "{}")
}

func validAccessPolicyNote(note string) bool {
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > accessPolicyNoteMaxRunes {
		return false
	}
	for _, r := range note {
		if r < 0x20 && r != '\n' || r == 0x7f {
			return false
		}
	}
	return true
}

// accessPolicyTemplate·accessPolicyKindOf는 서버 패키지의 같은 규칙이다(후속 검토 선택 API가 같은 판단을 쓴다).
func accessPolicyTemplate(path string) string { return server.AccessPolicyTemplate(path) }

func accessPolicyKindOf(labels ...string) string { return server.AccessPolicyKindOf(labels...) }

// accessPolicyState는 대상 하나의 정책 판들이다(저널 순서).
type accessPolicyState struct {
	versions []productAccessPolicy
	byID     map[string]int
}

func (r *productTargetRegistry) replayAccessPolicy(p productAccessPolicy) error {
	rec, ok := r.records[p.TargetID]
	if !ok || p.Version != accessPolicyVersion || !accessPolicyID.MatchString(p.ID) || p.StatedBy != rec.Principal || p.StatedAt.IsZero() ||
		p.TargetRevision < 1 || p.TargetRevision > rec.Target.Revision || !validAccessPolicyScope(p.accessPolicyScope) ||
		!accessPolicyChoices[p.Kind][p.Choice] || !validAccessPolicyNote(p.Note) || p.Structured != accessPolicyStructuredOf(p.Kind, p.Choice) ||
		p.ReadOnly && p.Kind != accessPolicyFunction || p.DataPath != "" && (p.Kind != accessPolicyFunction || !validFunctionDataPath(p.DataPath)) || !accessPolicyTask.MatchString(p.Source.TaskID) || p.Source.CandidateID <= 0 || !urlDigestValid(p.Source.EvidenceDigest) ||
		!accessPolicyCall.MatchString(p.Source.CallRef) {
		return errPreparation
	}
	if d, err := p.digest(); err != nil || d != p.Digest {
		return errPreparation
	}
	st := r.accessPolicies[p.TargetID]
	if st == nil {
		st = &accessPolicyState{byID: map[string]int{}}
		r.accessPolicies[p.TargetID] = st
	}
	if _, dup := st.byID[p.ID]; dup || len(st.versions) >= accessPolicyMaxPerTarget {
		return errPreparation
	}
	// 앞 판을 잇는 줄은 그 판이 같은 범위의 지금 판일 때만 받는다(조용한 덮어쓰기·갈래 금지).
	current, has := st.current(p.TargetRevision, p.accessPolicyScope)
	switch {
	case p.Supersedes == "" && has:
		return errPreparation
	case p.Supersedes != "" && (!has || current.ID != p.Supersedes):
		return errPreparation
	}
	st.byID[p.ID] = len(st.versions)
	st.versions = append(st.versions, p)
	return nil
}

// current는 대상 판·범위의 마지막 정책 판이다.
func (st *accessPolicyState) current(revision uint64, scope accessPolicyScope) (productAccessPolicy, bool) {
	if st == nil {
		return productAccessPolicy{}, false
	}
	for i := len(st.versions) - 1; i >= 0; i-- {
		p := st.versions[i]
		if p.TargetRevision == revision && p.accessPolicyScope == scope {
			return p, true
		}
	}
	return productAccessPolicy{}, false
}

// errAccessPolicyConflict는 지금 정책과 다른 답을 앞 판 지정 없이 넣으려 한 경우다(조용히 덮지 않음).
var errAccessPolicyConflict = errors.New("access_policy_conflict")

// accessPolicyInput은 운영자 답 하나다(범위·출처는 서버가 후보 관찰에서 만든다).
type accessPolicyInput struct {
	Scope      accessPolicyScope
	Choice     string
	Note       string
	ReadOnly   bool
	DataPath   string
	Supersedes string
	Source     accessPolicySource
}

// currentAccessPolicy는 지금 대상 판에 유효한 정책 판이다. 대상이 승인 상태가 아니거나 만료됐으면 없다.
func (r *productTargetRegistry) currentAccessPolicy(principal, targetID string, scope accessPolicyScope) (productAccessPolicy, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, targetID)
	if err != nil {
		return productAccessPolicy{}, false, err
	}
	if rec.Target.State != "approved" || !r.now().Before(rec.Target.ExpiresAt) {
		return productAccessPolicy{}, false, nil
	}
	p, ok := r.accessPolicies[targetID].current(rec.Target.Revision, scope)
	return p, ok, nil
}

// putAccessPolicy는 운영자 답을 지금 대상 판의 정책 판으로 남긴다. 같은 답(선택·메모)이 지금 판이면 그 판을 그대로 돌려준다(멱등).
// 지금 판과 다른 답은 Supersedes가 지금 판 id일 때만 받는다. 승인된·만료 전 대상에만 남긴다.
func (r *productTargetRegistry) putAccessPolicy(principal, targetID string, in accessPolicyInput) (productAccessPolicy, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, targetID)
	if err != nil {
		return productAccessPolicy{}, err
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	if rec.Target.State != "approved" || !now.Before(rec.Target.ExpiresAt) {
		return productAccessPolicy{}, errors.New("target_not_approved")
	}
	if !validAccessPolicyScope(in.Scope) || !accessPolicyChoices[in.Scope.Kind][in.Choice] || !validAccessPolicyNote(in.Note) ||
		in.ReadOnly && in.Scope.Kind != accessPolicyFunction ||
		in.DataPath != "" && (in.Scope.Kind != accessPolicyFunction || !validFunctionDataPath(in.DataPath)) {
		return productAccessPolicy{}, errors.New("invalid_access_policy")
	}
	current, has := r.accessPolicies[targetID].current(rec.Target.Revision, in.Scope)
	switch {
	case has && current.Choice == in.Choice && current.Note == in.Note && current.ReadOnly == in.ReadOnly && current.DataPath == in.DataPath:
		return current, nil
	case has && in.Supersedes != current.ID:
		return productAccessPolicy{}, errAccessPolicyConflict
	case !has && in.Supersedes != "":
		return productAccessPolicy{}, errAccessPolicyConflict
	}
	p := productAccessPolicy{Version: accessPolicyVersion, ID: "ap-" + productRandom(16), TargetID: targetID, TargetRevision: rec.Target.Revision,
		accessPolicyScope: in.Scope, Choice: in.Choice, Note: in.Note, ReadOnly: in.ReadOnly, DataPath: in.DataPath, Structured: accessPolicyStructuredOf(in.Scope.Kind, in.Choice),
		StatedBy: principal, StatedAt: now, Supersedes: in.Supersedes, Source: in.Source}
	if p.Digest, err = p.digest(); err != nil {
		return productAccessPolicy{}, errPreparation
	}
	raw, err := json.Marshal(p)
	if err != nil || r.check() != nil {
		return productAccessPolicy{}, errPreparation
	}
	if err := r.accessPolicyJournal.Append(raw); err != nil {
		return productAccessPolicy{}, errPreparation
	}
	if err := r.replayAccessPolicy(p); err != nil {
		return productAccessPolicy{}, errPreparation
	}
	return p, nil
}

// functionDataPathPattern은 기능 비교 데이터 위치(점으로 이은 JSON 객체 칸 경로)다. 배열 원소 경로([])는 받지 않는다(E² 위치 읽기는
// 객체 칸만 따라간다).
var functionDataPathPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// validFunctionDataPath는 정책 저널에 남길 수 있는 기능 데이터 위치다. 본문 전체(.)는 기본값이라 저장하지 않는다(빈 값).
func validFunctionDataPath(p string) bool {
	return p != "." && functionDataPathPattern.MatchString(p) && !strings.Contains(p, "..") && !strings.HasSuffix(p, ".")
}

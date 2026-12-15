package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
)

// 검토 명세의 저장 응답 대조(계약 selected-access-review §4-3). 원래 회차의 화면용 요청/응답 기록(state/attempt-exchanges)과
// 시도 경로 기록, 서명 검증한 E② 사건(상태 코드)만 읽는다. 송신은 없다. 화면용 기록은 서명 감사 기록이 아니어서 판정 근거로 쓰지
// 않고, 모델 제안을 받을지(아니면 운영자에게 물을지)만 가른다. 실제 신원·소유 확인은 후속 실행의 E③가 E② 봉인 관찰로 한다.

const (
	// reviewIdentityMaxPaths는 모델 입력에 싣는 신원 후보 경로 수 상한이다.
	reviewIdentityMaxPaths = 16
	// reviewIdentityBodyBytes·reviewOriginalBodyBytes는 모델 입력에 싣는 응답 본문 길이 상한이다(UTF-8 경계에서 자른다).
	reviewIdentityBodyBytes = 2 << 10
	reviewOriginalBodyBytes = 8 << 10
	// reviewStoredReadTimeout은 원래 회차 기록 읽기(사건 서명 검증 포함) 시간 상한이다.
	reviewStoredReadTimeout = 20 * time.Second
)

// reviewStoredResponse는 원래 회차에서 대상이 실제로 돌려준 응답 하나다(화면용 기록).
type reviewStoredResponse struct {
	attempt string
	index   uint64
	account string
	path    string
	status  int
	body    string
	// complete는 본문이 잘리지 않았고 application/json 하나의 JSON 값이라 칸을 읽을 수 있다는 뜻이다.
	complete bool
	root     any
}

// reviewStoredRun은 후보 하나의 대조 재료다. original은 후보 원본 관찰의 응답(없으면 nil), identities는 등록 계정이 질의 없이
// GET해 2xx JSON을 받은 경로마다 계정별 마지막 응답이다(신원 후보).
type reviewStoredRun struct {
	original   *reviewStoredResponse
	identities map[string]map[string]reviewStoredResponse
}

// identityPaths는 신원 후보 경로다. 계정이 많은 경로 먼저, 같으면 이름순이다.
func (s reviewStoredRun) identityPaths() []string {
	out := make([]string, 0, len(s.identities))
	for p := range s.identities {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(s.identities[out[i]]) != len(s.identities[out[j]]) {
			return len(s.identities[out[i]]) > len(s.identities[out[j]])
		}
		return out[i] < out[j]
	})
	return out
}

// readReviewStoredRun은 원래 회차 결속 디렉터리에서 대조 재료를 읽는다. 결속을 열지 못하면 빈 재료다(대조 실패 — 운영자 질문으로 간다).
func readReviewStoredRun(ctx context.Context, runsDir, jobID, originalAttempt string) reviewStoredRun {
	out := reviewStoredRun{identities: map[string]map[string]reviewStoredResponse{}}
	binding, err := openRunBinding(runsDir, jobID)
	if err != nil {
		return out
	}
	defer binding.Close()
	labels := map[string]string{}
	if binding.policy.Auth != nil {
		for _, a := range binding.policy.Auth.Accounts {
			if ref := server.CandidateAccountRevision(a.Label, a.Credential.SHA256); ref != "" {
				labels[ref] = a.Label
			}
		}
	}
	rows := reviewAttemptRows(binding)
	ctx, cancel := context.WithTimeout(ctx, reviewStoredReadTimeout)
	defer cancel()
	events, ok, err := e2FlowEvents(ctx, binding)
	if err != nil || !ok {
		events = nil
	}
	status := map[string]int{}
	for _, e := range sentRequests(events) {
		status[e.AttemptID] = e.StatusCode
		row, known := rows[e.AttemptID]
		if e.Program != "" || e.Method != "GET" || e.StatusCode < 200 || e.StatusCode >= 300 || !known ||
			row.path.State != server.PathDetailExact || !row.path.QueryAbsent || labels[row.accountRef] == "" {
			continue
		}
		resp := reviewStoredResponseOf(binding, e.AttemptID, row.path.Path, e.StatusCode)
		if resp == nil || !resp.complete {
			continue
		}
		if _, isObject := resp.root.(map[string]any); !isObject {
			continue
		}
		resp.index, resp.account = e.Index, labels[row.accountRef]
		byAccount := out.identities[resp.path]
		if byAccount == nil {
			byAccount = map[string]reviewStoredResponse{}
			out.identities[resp.path] = byAccount
		}
		// 계정마다 마지막 응답 하나(신원 응답은 그 계정의 지금 정보다).
		if prev, seen := byAccount[resp.account]; !seen || prev.index < resp.index {
			byAccount[resp.account] = *resp
		}
	}
	if attemptRefValid(originalAttempt) {
		if row, known := rows[originalAttempt]; known && row.path.State == server.PathDetailExact {
			out.original = reviewStoredResponseOf(binding, originalAttempt, row.path.Path, status[originalAttempt])
			if out.original != nil {
				out.original.account = labels[row.accountRef]
			}
		}
	}
	return out
}

// reviewAttemptRow는 시도 경로 기록 한 줄의 경로와 요청 계정 판이다.
type reviewAttemptRow struct {
	path       attemptPath
	accountRef string
}

// reviewAttemptRows는 시도 경로 기록을 attemptPatterns와 같은 규칙(형식 맞는 줄만, 같은 ID 두 번이면 불신)으로 읽고 요청 계정 판을
// 함께 돌려준다.
func reviewAttemptRows(b *runBinding) map[string]reviewAttemptRow {
	out := map[string]reviewAttemptRow{}
	seen := map[string]bool{}
	raw, err := readRunFile(b.root, "state/"+server.E2AttemptPatternsFile, maxRunAttemptPatterns)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		var row server.E2AttemptPatternRow
		if line == "" || e2config.StrictJSON([]byte(line), &row) != nil || !attemptRefValid(row.AttemptID) {
			continue
		}
		if seen[row.AttemptID] {
			delete(out, row.AttemptID)
			continue
		}
		seen[row.AttemptID] = true
		if p, ok := attemptPathOf(row); ok {
			out[row.AttemptID] = reviewAttemptRow{path: p, accountRef: row.RequestAccountRef}
		}
	}
	return out
}

// reviewStoredResponseOf는 시도의 화면용 기록에서 응답 본문을 읽는다. 응답을 싣지 않았거나 본문이 글이 아니면 nil이다. 칸
// 대조(complete·root)는 기록이 본문을 자르지 않았고 JSON일 때만 한다. 모델 입력 길이는 입력을 만들 때 자른다.
func reviewStoredResponseOf(b *runBinding, attempt, path string, status int) *reviewStoredResponse {
	row := attemptExchange(b, attempt)
	if row == nil || !row.ResponseShown || row.ResponseBody == nil || row.ResponseBody.Withheld != "" || row.ResponseBody.Text == "" {
		return nil
	}
	out := &reviewStoredResponse{attempt: attempt, path: path, status: status, body: row.ResponseBody.Text}
	if !row.ResponseBody.Truncated && reviewJSONMedia(row.ResponseHeaders) {
		out.root, out.complete = reviewParseJSON(row.ResponseBody.Text)
	}
	return out
}

func reviewJSONMedia(h *server.E2ExchangeHeaders) bool {
	if h == nil {
		return false
	}
	media := ""
	for _, line := range h.Lines {
		if strings.EqualFold(line.Name, "Content-Type") {
			if media != "" {
				return false
			}
			media = line.Value
		}
	}
	// E② 신원 추출과 같은 판단(media type이 정확히 application/json).
	t, _, err := mime.ParseMediaType(media)
	return err == nil && t == "application/json"
}

// reviewParseJSON은 E② 신원 추출과 같게 숫자를 원문 그대로(UseNumber) 하나의 JSON 값만 읽는다.
func reviewParseJSON(body string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var root any
	if decoder.Decode(&root) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return root, true
}

// reviewJSONAt은 점으로 나눈 칸 경로의 값이다(객체 칸만 따라간다, 배열 색인 없음 — E② 신원·소유자 칸 읽기와 같은 규칙).
func reviewJSONAt(root any, path string) (any, bool) {
	value := root
	for _, field := range strings.Split(path, ".") {
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		if value, ok = obj[field]; !ok {
			return nil, false
		}
	}
	return value, true
}

// reviewJSONScalar는 칸이 비지 않은 문자열·숫자일 때 그 값이다(E② 신원 값 규칙).
func reviewJSONScalar(root any, path string) (string, bool) {
	v, ok := reviewJSONAt(root, path)
	if !ok {
		return "", false
	}
	switch x := v.(type) {
	case string:
		return x, x != ""
	case json.Number:
		return string(x), x != ""
	}
	return "", false
}

// reviewJSONPresent는 칸이 있고 비지 않았는지다(null·빈 문자열·빈 배열·빈 객체가 아님).
func reviewJSONPresent(root any, path string) bool {
	v, ok := reviewJSONAt(root, path)
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return x != ""
	case []any:
		return len(x) != 0
	case map[string]any:
		return len(x) != 0
	}
	return true
}

// reviewJSONFieldPaths는 응답의 객체 칸 경로다(배열 안은 내려가지 않음, 깊이·수 상한). 운영자 입력 선택지로만 쓰고 값은 싣지 않는다.
func reviewJSONFieldPaths(root any, max int) []string {
	var out []string
	var walk func(v any, prefix string, depth int)
	walk = func(v any, prefix string, depth int) {
		obj, ok := v.(map[string]any)
		if !ok || depth > 6 {
			return
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			if !reviewFieldPathPattern.MatchString(p) || strings.Contains(k, ".") {
				continue
			}
			if len(out) >= max {
				return
			}
			out = append(out, p)
			walk(obj[k], p, depth+1)
		}
	}
	walk(root, "", 0)
	return out
}

// reviewSubjects는 신원 경로·칸으로 읽은 계정별 신원 값이다. 응답을 읽지 못한 계정은 빠진다.
func (s reviewStoredRun) reviewSubjects(id reviewSpecIdentity) (map[string]string, string) {
	byAccount, ok := s.identities[id.Path]
	if !ok || len(byAccount) == 0 {
		return nil, reviewRejectIdentityUnobserved
	}
	subjects := map[string]string{}
	seen := map[string]bool{}
	for label, resp := range byAccount {
		v, ok := reviewJSONScalar(resp.root, id.SubjectIDPath)
		if !ok {
			return nil, reviewRejectIdentitySubject
		}
		// 계정이 둘 이상이면 신원 값이 서로 달라야 계정 식별 칸이다(공통 상수 칸을 고르지 않게).
		if seen[v] {
			return nil, reviewRejectIdentityNotDistinct
		}
		seen[v] = true
		subjects[label] = v
	}
	return subjects, ""
}

// reviewObjectMatchesObservation은 객체 칸의 조회 틀·쿼리 키가 원본 관찰의 정확한 경로·쿼리에 객체 ID 하나로 맞는지다(규칙 4).
func reviewObjectMatchesObservation(o reviewSpecObject, obs *candidateAccessObservationView) bool {
	if obs == nil || obs.Method != "GET" || obs.Path == "" {
		return false
	}
	if o.IDQuery != "" {
		_, ok := e3contract.ObjectIDFromQuery(o.IDQuery, obs.query)
		return ok && len(obs.queryKeys) == 1 && obs.queryKeys[0] == o.IDQuery
	}
	if !obs.queryAbsent || obs.query != "" || len(obs.queryKeys) != 0 {
		return false
	}
	_, _, ok := e3contract.ObjectIDFromPath(o.ReadPathTemplate, obs.Path)
	return ok
}

// reviewObjectFieldsPresent는 소유자 칸이 비지 않은 스칼라이고 소유자 전용 칸이 모두 비지 않았는지다(원본 응답 기준).
func reviewObjectFieldsPresent(o reviewSpecObject, original *reviewStoredResponse) bool {
	if original == nil || !original.complete {
		return false
	}
	if _, ok := reviewJSONScalar(original.root, o.OwnerPath); !ok {
		return false
	}
	for _, f := range o.OwnerOnlyFields {
		if !reviewJSONPresent(original.root, f) {
			return false
		}
	}
	return true
}

// reviewProposalCheck는 모델 제안을 저장 응답과 대조한 결과다.
type reviewProposalCheck struct {
	identityAccepted bool
	objectAccepted   bool
	ownerAccount     string
	rejected         []string
}

// checkReviewProposal은 모델 제안 칸을 저장 응답과 대조한다(계약 §4-3). 신원: 신원 후보 경로이고 계정별 신원 값이 비지 않고
// 서로 다름. 객체: 조회 틀이 원본 관찰에 맞고, 소유자 칸·소유자 전용 칸이 원본 응답에 있고, 소유자 칸 값이 어떤 등록 계정의 저장
// 신원 값과 같음(받은 신원으로만 — 신원을 못 받으면 객체도 받지 않는다).
func checkReviewProposal(kind string, identity *reviewSpecIdentity, object *reviewSpecObject, stored reviewStoredRun, obs *candidateAccessObservationView) reviewProposalCheck {
	var out reviewProposalCheck
	reject := func(code string) {
		if !containsString(out.rejected, code) {
			out.rejected = append(out.rejected, code)
		}
	}
	var subjects map[string]string
	if identity != nil {
		var code string
		if subjects, code = stored.reviewSubjects(*identity); code != "" {
			reject(code)
		} else {
			out.identityAccepted = true
		}
	}
	if kind != accessPolicyObject || object == nil {
		return out
	}
	switch {
	case !reviewObjectMatchesObservation(*object, obs):
		reject(reviewRejectObjectTemplate)
	case stored.original == nil || !stored.original.complete:
		reject(reviewRejectResponse)
	case !reviewObjectFieldsPresent(*object, stored.original):
		reject(reviewRejectObjectFields)
	case out.identityAccepted:
		owner, _ := reviewJSONScalar(stored.original.root, object.OwnerPath)
		var matched []string
		for label, v := range subjects {
			if v == owner {
				matched = append(matched, label)
			}
		}
		if len(matched) != 1 {
			reject(reviewRejectOwnerValue)
			break
		}
		out.objectAccepted, out.ownerAccount = true, matched[0]
	}
	return out
}

// validateReviewAnswer는 운영자 답의 모양과 원본 관찰·응답 대조(규칙 4)를 본다. 값 대조(소유자=신원)는 운영자 진술로 대신하고
// 후속 실행 E③가 실제로 확인한다. 원본 응답을 못 읽었으면 칸 존재는 진술로 받는다.
func validateReviewAnswer(kind string, identity *reviewSpecIdentity, object *reviewSpecObject, stored reviewStoredRun, obs *candidateAccessObservationView) bool {
	if identity == nil && object == nil || identity != nil && !validReviewIdentity(identity) {
		return false
	}
	if object == nil {
		return true
	}
	if kind != accessPolicyObject || !validReviewObject(object) || !reviewObjectMatchesObservation(*object, obs) {
		return false
	}
	if stored.original != nil && stored.original.complete && !reviewObjectFieldsPresent(*object, stored.original) {
		return false
	}
	return true
}

// truncateUTF8은 UTF-8 경계에서 limit 바이트 안으로 자른다.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// reviewCompactJSON은 모델 입력용으로 JSON 본문 공백을 줄인다(실패하면 원문).
func reviewCompactJSON(body string) string {
	var buf bytes.Buffer
	if json.Compact(&buf, []byte(body)) != nil {
		return body
	}
	return buf.String()
}

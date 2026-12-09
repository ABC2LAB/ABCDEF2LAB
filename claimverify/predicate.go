package claimverify

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/responseevidence"
)

// 관찰 술어 종류다. 술어는 취약점 이름과 무관한 관찰 능력이고, 여러 주장이 같은 술어를 다시 쓴다. 새 관찰 능력은 여기에
// 종류 하나와 평가 함수 하나로 더한다(주장별 분기를 만들지 않는다).
const (
	// 관찰 하나에 대한 술어. 원본과 모든 재현에서 같은 값이어야 한다.
	PredStatusClass            = "status_class"
	PredHeaderPresent          = "header_present"
	PredHeaderAttribute        = "header_attribute"
	PredCookieIssued           = "cookie_issued"
	PredCookieAttributeMissing = "cookie_attribute_missing"
	PredMediaClass             = "media_class"
	PredBodyEmpty              = "body_empty"
	PredJSONFieldPresent       = "json_field_present"
	PredJSONFieldType          = "json_field_type"
	PredJSONFieldNonEmpty      = "json_field_nonempty"
	PredJSONErrorShape         = "json_error_shape"
	PredHTMLPasswordInput      = "html_password_input"
	PredHTMLInputPresent       = "html_input_present"
	PredErrorSignal            = "error_signal"
	// 두 관찰 비교 술어. 비교 짝의 모든 쌍에서 같은 값이어야 한다.
	PredStructureDiffers = "structure_differs"
	PredValueDiffers     = "value_differs"
	PredStatusDiffers    = "status_differs"
	// 문맥 사실: 운영자가 업무 질문에 답했다. 대상 응답이 채우지 못한다.
	PredOperatorStatement = "operator_statement"
	// 모델 판단: 프로그램이 평가하지 않는 의미 사실. 확정·반박의 프로그램 근거가 되지 못한다.
	PredModelJudgment = "model_judgment"
)

// 비교 짝이다.
const (
	// CompareReproductionControl은 재현(원본 조건)과 같은 기능·다른 조건의 정상 대조를 짝짓는다.
	CompareReproductionControl = "reproduction_vs_control"
	// CompareOriginalReproduction은 원본과 각 재현을 짝짓는다(같은 조건에서 바뀌는 것을 볼 때).
	CompareOriginalReproduction = "original_vs_reproduction"
)

// 술어 자리 수다.
const (
	aritySingle  = "single"
	arityPair    = "pair"
	arityContext = "context"
	arityModel   = "model"
)

// Predicate는 사실 하나를 관찰로 확인하는 방법이다. Field·Value·Compare의 뜻은 종류마다 정해져 있다.
type Predicate struct {
	Kind    string `json:"kind"`
	Field   string `json:"field,omitempty"`
	Value   string `json:"value,omitempty"`
	Compare string `json:"compare,omitempty"`
}

// PredicateSpec은 모델에게 주는 관찰 능력 설명이다. 프로그램 목록에서 만들므로 능력이 늘면 설명도 같이 는다.
type PredicateSpec struct {
	Kind        string   `json:"kind"`
	Arity       string   `json:"arity"`
	Field       string   `json:"field,omitempty"`
	FieldValues []string `json:"field_values,omitempty"`
	Values      []string `json:"values,omitempty"`
	Compare     []string `json:"compare,omitempty"`
	Holds       string   `json:"holds_when"`
}

var (
	jsonPathPattern  = regexp.MustCompile(`^(\$|[A-Za-z0-9_$@-]{1,64}(\[\])?(\.[A-Za-z0-9_$@-]{1,64}(\[\])?){0,15})$`)
	inputNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]{1,64}$`)
)

var (
	statusClasses     = []string{"1xx", "2xx", "3xx", "4xx", "5xx"}
	mediaClasses      = []string{"binary", "html", "json", "none", "other", "plain_text", "unknown", "xml"}
	jsonTypes         = []string{"array", "bool", "null", "number", "object", "string"}
	cookieAttributes  = []string{"http_only", "same_site", "secure"}
	headerAttributes  = map[string][]string{"cache_no_store": {"true", "false"}, "content_type_options": {"nosniff", "other", "missing"}, "cors_allow_origin": {"wildcard", "null", "specific", "missing"}, "cors_credentials": {"true", "false"}, "csp_frame_ancestors": {"true", "false"}, "frame_options": {"deny", "sameorigin", "other", "missing"}}
	pairComparisons   = []string{CompareOriginalReproduction, CompareReproductionControl}
	maxQuestionNumber = 4
)

func headerAttributeNames() []string {
	out := make([]string, 0, len(headerAttributes))
	for name := range headerAttributes {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Catalog는 지금 지원하는 관찰 능력 전체다(정렬). 모델 입력과 술어 검사가 같은 목록을 쓴다.
func Catalog() []PredicateSpec {
	return []PredicateSpec{
		{Kind: PredStatusClass, Arity: aritySingle, Values: statusClasses, Holds: "the response status is in the class given by value"},
		{Kind: PredHeaderPresent, Arity: aritySingle, Field: "header name", FieldValues: responseevidence.TrackedHeaders(), Holds: "the response carries the header; only the listed headers are recorded"},
		{Kind: PredHeaderAttribute, Arity: aritySingle, Field: "attribute", FieldValues: headerAttributeNames(), Values: []string{"see attribute: true/false, nosniff/other/missing, deny/sameorigin/other/missing, wildcard/null/specific/missing"}, Holds: "the parsed header attribute equals value"},
		{Kind: PredCookieIssued, Arity: aritySingle, Holds: "the response sets at least one cookie"},
		{Kind: PredCookieAttributeMissing, Arity: aritySingle, Field: "cookie attribute", FieldValues: cookieAttributes, Holds: "at least one issued cookie lacks the attribute"},
		{Kind: PredMediaClass, Arity: aritySingle, Values: mediaClasses, Holds: "the response media class equals value"},
		{Kind: PredBodyEmpty, Arity: aritySingle, Holds: "the response body is empty"},
		{Kind: PredJSONFieldPresent, Arity: aritySingle, Field: "JSON path such as $, user.email or items[].id", Holds: "the JSON body has the field path"},
		{Kind: PredJSONFieldType, Arity: aritySingle, Field: "JSON path", Values: jsonTypes, Holds: "the JSON field has the type given by value"},
		{Kind: PredJSONFieldNonEmpty, Arity: aritySingle, Field: "JSON path", Holds: "the JSON field exists and is not empty"},
		{Kind: PredJSONErrorShape, Arity: aritySingle, Holds: "the JSON body has an error object shape"},
		{Kind: PredHTMLPasswordInput, Arity: aritySingle, Holds: "the HTML body has a password input (a login form)"},
		{Kind: PredHTMLInputPresent, Arity: aritySingle, Field: "form input name", Holds: "an HTML form has an input with the name"},
		{Kind: PredErrorSignal, Arity: aritySingle, Field: "signal code", FieldValues: responseevidence.SignalCodes(), Holds: "the body matched the fixed error-signal pattern; it is an observation, not a verdict"},
		{Kind: PredStructureDiffers, Arity: arityPair, Field: "optional JSON path or form/field path prefix", Compare: pairComparisons, Holds: "the successful bodies of every pair differ in structure (fields, forms, HTML or text structure), not only in status, scalar values or error shape"},
		{Kind: PredValueDiffers, Arity: arityPair, Field: "JSON path", Compare: pairComparisons, Holds: "the value digest at the path differs in every pair; per-request normalized values are not counted"},
		{Kind: PredStatusDiffers, Arity: arityPair, Compare: pairComparisons, Holds: "the status code differs in every pair"},
		{Kind: PredOperatorStatement, Arity: arityContext, Field: "business question number (1-4) in this hypothesis", Holds: "the operator answered that business question; a target response never satisfies it"},
		{Kind: PredModelJudgment, Arity: arityModel, Holds: "a semantic judgment the program cannot check; it never counts as program evidence"},
	}
}

func specOf(kind string) (PredicateSpec, bool) {
	for _, spec := range Catalog() {
		if spec.Kind == kind {
			return spec, true
		}
	}
	return PredicateSpec{}, false
}

// validatePredicate는 술어가 지금 관찰 능력으로 표현되는지 본다. 지원하지 않는 관찰을 지원하는 것처럼 받지 않는다.
func validatePredicate(p Predicate, questions int) error {
	spec, ok := specOf(p.Kind)
	if !ok {
		return fmt.Errorf("predicate_kind_unsupported")
	}
	if p.Compare != "" && spec.Arity != arityPair || spec.Arity == arityPair && !slices.Contains(pairComparisons, p.Compare) {
		return fmt.Errorf("predicate_compare_invalid")
	}
	fieldless := map[string]bool{PredStatusClass: true, PredCookieIssued: true, PredMediaClass: true, PredBodyEmpty: true, PredJSONErrorShape: true,
		PredHTMLPasswordInput: true, PredStatusDiffers: true, PredModelJudgment: true}
	valued := map[string]bool{PredStatusClass: true, PredMediaClass: true, PredJSONFieldType: true, PredHeaderAttribute: true}
	if fieldless[p.Kind] && p.Field != "" || !valued[p.Kind] && p.Value != "" {
		return fmt.Errorf("predicate_arguments_invalid")
	}
	switch p.Kind {
	case PredStatusClass:
		if !slices.Contains(statusClasses, p.Value) {
			return fmt.Errorf("predicate_value_invalid")
		}
	case PredMediaClass:
		if !slices.Contains(mediaClasses, p.Value) {
			return fmt.Errorf("predicate_value_invalid")
		}
	case PredHeaderPresent:
		if !slices.Contains(responseevidence.TrackedHeaders(), p.Field) {
			return fmt.Errorf("predicate_header_untracked")
		}
	case PredHeaderAttribute:
		if values, ok := headerAttributes[p.Field]; !ok || !slices.Contains(values, p.Value) {
			return fmt.Errorf("predicate_value_invalid")
		}
	case PredCookieAttributeMissing:
		if !slices.Contains(cookieAttributes, p.Field) {
			return fmt.Errorf("predicate_value_invalid")
		}
	case PredJSONFieldPresent, PredJSONFieldNonEmpty, PredValueDiffers:
		if !jsonPathPattern.MatchString(p.Field) {
			return fmt.Errorf("predicate_field_invalid")
		}
	case PredJSONFieldType:
		if !jsonPathPattern.MatchString(p.Field) || !slices.Contains(jsonTypes, p.Value) {
			return fmt.Errorf("predicate_field_invalid")
		}
	case PredHTMLInputPresent:
		if !inputNamePattern.MatchString(p.Field) {
			return fmt.Errorf("predicate_field_invalid")
		}
	case PredErrorSignal:
		if !slices.Contains(responseevidence.SignalCodes(), p.Field) {
			return fmt.Errorf("predicate_signal_unknown")
		}
	case PredStructureDiffers:
		if p.Field != "" && !jsonPathPattern.MatchString(p.Field) {
			return fmt.Errorf("predicate_field_invalid")
		}
	case PredOperatorStatement:
		n, err := strconv.Atoi(p.Field)
		if err != nil || n < 1 || n > questions || strconv.Itoa(n) != p.Field {
			return fmt.Errorf("predicate_question_invalid")
		}
	}
	return nil
}

// observable은 프로그램이 대상 관찰로 평가하는 술어인지다(문맥 사실·모델 판단 말고).
func observable(p Predicate) bool {
	spec, ok := specOf(p.Kind)
	return ok && (spec.Arity == aritySingle || spec.Arity == arityPair)
}

func pairPredicate(p Predicate) bool {
	spec, ok := specOf(p.Kind)
	return ok && spec.Arity == arityPair
}

// tri는 관찰 하나의 평가 결과다.
type tri struct {
	known  bool
	value  bool
	reason string
}

func yes(v bool) tri            { return tri{known: true, value: v} }
func unknown(reason string) tri { return tri{reason: reason} }

// 구조가 잘렸으면 없음을 확인할 수 없다.
func jsonLimited(ev responseevidence.Evidence) bool {
	if ev.JSON != nil && ev.JSON.FieldsOmitted > 0 {
		return true
	}
	for _, l := range ev.Limits {
		switch l {
		case responseevidence.LimitBodyBytes, responseevidence.LimitDepth, responseevidence.LimitFields,
			responseevidence.LimitArrayItems, responseevidence.LimitDuplicate:
			return true
		}
	}
	return false
}

func jsonField(ev responseevidence.Evidence, path string) (responseevidence.JSONField, bool) {
	if ev.JSON == nil {
		return responseevidence.JSONField{}, false
	}
	for _, f := range ev.JSON.Fields {
		if f.Path == path {
			return f, true
		}
	}
	return responseevidence.JSONField{}, false
}

// evalSingle은 관찰 하나에 술어를 적용한다. 근거가 그 사실을 담을 수 없으면 모름이다(없음으로 바꾸지 않는다).
func evalSingle(p Predicate, ev responseevidence.Evidence) tri {
	if responseevidence.Validate(ev) != nil {
		return unknown("evidence_invalid")
	}
	// A partial or withheld response can carry a status line and headers, but it is
	// not a completed observation of the asserted behavior.
	if ev.State == responseevidence.StateNotReceived || ev.State == responseevidence.StateNotRecorded ||
		ev.State == responseevidence.StateTruncated || ev.State == responseevidence.StateIncomplete || ev.StatusCode == 0 {
		return unknown("response_unavailable")
	}
	switch p.Kind {
	case PredStatusClass:
		return yes(strconv.Itoa(ev.StatusCode/100)+"xx" == p.Value)
	case PredMediaClass:
		return yes(ev.MediaClass == p.Value)
	}
	headersRead := ev.Headers != nil && (ev.State.Structured() || ev.State == responseevidence.StateUnsupportedMedia)
	switch p.Kind {
	case PredHeaderPresent:
		if !headersRead {
			return unknown("headers_unavailable")
		}
		return yes(slices.Contains(ev.Headers.Present, p.Field))
	case PredHeaderAttribute:
		if !headersRead {
			return unknown("headers_unavailable")
		}
		return yes(headerAttribute(*ev.Headers, p.Field) == p.Value)
	case PredCookieIssued:
		if !headersRead {
			return unknown("headers_unavailable")
		}
		return yes(ev.Headers.Cookies != nil && ev.Headers.Cookies.Count > 0)
	case PredCookieAttributeMissing:
		if !headersRead {
			return unknown("headers_unavailable")
		}
		c := ev.Headers.Cookies
		if c == nil || c.Count == 0 {
			return unknown("no_cookie_issued")
		}
		switch p.Field {
		case "secure":
			return yes(c.Secure < c.Count)
		case "http_only":
			return yes(c.HTTPOnly < c.Count)
		default:
			return yes(c.SameSiteMissing > 0)
		}
	case PredBodyEmpty:
		if !ev.State.Structured() && ev.State != responseevidence.StateUnsupportedMedia {
			return unknown("body_unavailable")
		}
		return yes(ev.Empty)
	}
	if !ev.State.Structured() {
		return unknown("structure_unavailable")
	}
	switch p.Kind {
	case PredErrorSignal:
		found := slices.Contains(ev.Signals, p.Field)
		if !found && ev.State == responseevidence.StateLimited {
			return unknown("structure_limited")
		}
		return yes(found)
	case PredJSONErrorShape:
		if ev.JSON == nil && ev.MediaClass == "json" && jsonLimited(ev) {
			return unknown("structure_limited")
		}
		found := ev.JSON != nil && ev.JSON.ErrorShape
		if !found && ev.State == responseevidence.StateLimited && ev.MediaClass == "json" {
			return unknown("structure_limited")
		}
		return yes(found)
	case PredJSONFieldPresent, PredJSONFieldType, PredJSONFieldNonEmpty:
		f, found := jsonField(ev, p.Field)
		if !found {
			if ev.MediaClass == "json" && jsonLimited(ev) {
				return unknown("structure_limited")
			}
			return yes(false)
		}
		switch p.Kind {
		case PredJSONFieldType:
			return yes(f.Type == p.Value)
		case PredJSONFieldNonEmpty:
			return yes(!f.Empty)
		}
		return yes(true)
	case PredHTMLPasswordInput:
		found := ev.HTML != nil && ev.HTML.PasswordInput
		if !found && ev.State == responseevidence.StateLimited && ev.MediaClass == "html" {
			return unknown("structure_limited")
		}
		return yes(found)
	case PredHTMLInputPresent:
		if ev.HTML == nil {
			if ev.State == responseevidence.StateLimited && ev.MediaClass == "html" {
				return unknown("structure_limited")
			}
			return yes(false)
		}
		limited := ev.HTML.FormsOmitted > 0
		for _, form := range ev.HTML.Forms {
			limited = limited || form.InputsOmitted > 0
			for _, input := range form.Inputs {
				if input.Name == p.Field {
					return yes(true)
				}
			}
		}
		if limited || ev.State == responseevidence.StateLimited && ev.MediaClass == "html" {
			return unknown("structure_limited")
		}
		return yes(false)
	}
	return unknown("predicate_not_single")
}

func headerAttribute(h responseevidence.HeaderStructure, name string) string {
	boolText := func(v bool) string { return strconv.FormatBool(v) }
	orMissing := func(v string) string {
		if v == "" {
			return "missing"
		}
		return v
	}
	switch name {
	case "cache_no_store":
		return boolText(h.CacheNoStore)
	case "content_type_options":
		return orMissing(h.ContentTypeOptions)
	case "cors_allow_origin":
		return orMissing(h.CORSAllowOrigin)
	case "cors_credentials":
		return boolText(h.CORSCredentials)
	case "csp_frame_ancestors":
		return boolText(h.CSPFrameAncestors)
	case "frame_options":
		return orMissing(h.FrameOptions)
	}
	return ""
}

func successfulBody(ev responseevidence.Evidence) bool {
	return ev.State.Structured() && ev.StatusCode >= 200 && ev.StatusCode < 300 && !(ev.JSON != nil && ev.JSON.ErrorShape)
}

// 구조 차이로 보지 않는 차이다. 상태·실패 모양·헤더·스칼라 값 변화는 별도 술어(status_differs·value_differs 등)로 묻는다.
var nonStructural = map[string]bool{responseevidence.DiffStatus: true, responseevidence.DiffEmpty: true, responseevidence.DiffSignal: true,
	responseevidence.DiffErrorShape: true, responseevidence.DiffMedia: true, responseevidence.DiffHeader: true, responseevidence.DiffHeaderValue: true,
	responseevidence.DiffValue: true, responseevidence.DiffBool: true, responseevidence.DiffShape: true, responseevidence.DiffEmptyValue: true}

// 구조 일부를 상한으로 잃은 비교는 차이 없음을 말하지 못한다.
func coverageIncomplete(c responseevidence.Comparison) bool {
	if c.DifferencesOmitted > 0 {
		return true
	}
	for _, code := range c.NotCompared {
		if code == "body_structure" || strings.HasPrefix(code, "limit:") || strings.HasSuffix(code, "_omitted") || code == "json_duplicate_keys" {
			return true
		}
	}
	return false
}

func pathMatches(diffPath, field string) bool {
	return field == "" || diffPath == field || strings.HasPrefix(diffPath, field+".") || strings.HasPrefix(diffPath, field+"[]")
}

// evalPair는 두 관찰에 비교 술어를 적용한다.
func evalPair(p Predicate, left, right Observed) tri {
	l, r := left.Evidence, right.Evidence
	if responseevidence.Validate(l) != nil || responseevidence.Validate(r) != nil {
		return unknown("evidence_invalid")
	}
	if l.StatusCode == 0 || r.StatusCode == 0 ||
		l.State == responseevidence.StateTruncated || r.State == responseevidence.StateTruncated ||
		l.State == responseevidence.StateIncomplete || r.State == responseevidence.StateIncomplete ||
		l.State == responseevidence.StateNotRecorded || r.State == responseevidence.StateNotRecorded {
		return unknown("response_unavailable")
	}
	switch p.Kind {
	case PredStatusDiffers:
		return yes(l.StatusCode != r.StatusCode)
	case PredValueDiffers:
		if !l.State.Structured() || !r.State.Structured() {
			return unknown("structure_unavailable")
		}
		lf, lok := jsonField(l, p.Field)
		rf, rok := jsonField(r, p.Field)
		if !lok || !rok {
			return unknown("field_missing")
		}
		if lf.Protected || rf.Protected || lf.ValueDigest == "" || rf.ValueDigest == "" {
			return unknown("value_not_comparable")
		}
		cmp := responseevidence.Compare(l, r, responseevidence.RoleReproduction, responseevidence.RoleNormalControl)
		for _, n := range cmp.Normalized {
			if n == p.Field || strings.HasPrefix(n, p.Field+":") {
				return unknown("normalized_variation")
			}
		}
		return yes(lf.ValueDigest != rf.ValueDigest)
	case PredStructureDiffers:
		if !successfulBody(l) || !successfulBody(r) {
			return unknown("unsuccessful_response")
		}
		cmp := responseevidence.Compare(l, r, responseevidence.RoleReproduction, responseevidence.RoleNormalControl)
		if cmp.Relation == responseevidence.RelationIncomparable {
			return unknown("incomparable")
		}
		for _, d := range cmp.Differences {
			if !nonStructural[d.Kind] && pathMatches(d.Path, p.Field) {
				return yes(true)
			}
		}
		if coverageIncomplete(cmp) {
			return unknown("structure_limited")
		}
		return yes(false)
	}
	return unknown("predicate_not_pair")
}

package agent

import actool "github.com/Autumn-27/norma/tool"

// 도구 감싸개(12/4 #1122 동찬 리뷰 P1). 이 패키지의 도구는 여러 겹으로 감싸인다: 원본 조립(AugmentTools)은 별칭
// (aliasTool)을 만든 뒤 모든 도구를 guardPanic으로 감싸고, 진단 경로는 diagnosticTool을, 제품 경로는 E② 감싸개를
// 덧씌운다. 그래서 바깥 값의 타입만 보면(t.(*aliasTool)·t.(interface{ AcceptsRawInput() bool })) 안쪽 성질을 놓친다.
// 감싸개는 모두 toolWrapper를 구현하고, 성질은 아래 도우미로 맨 안쪽까지 풀어서 본다.

// toolWrapper는 이 패키지의 도구 감싸개다. 감싼 도구를 돌려준다.
type toolWrapper interface{ unwrapTool() actool.CoreTool }

// rawInputTool은 하네스 스키마 검사를 건너뛰고 스스로 입력을 검사하는 도구다(norma tool.Spec.RawInput).
type rawInputTool interface{ AcceptsRawInput() bool }

// innermostTool은 감싸개를 모두 벗긴 도구다.
func innermostTool(t actool.CoreTool) actool.CoreTool {
	for t != nil {
		w, ok := t.(toolWrapper)
		if !ok {
			return t
		}
		inner := w.unwrapTool()
		if inner == nil {
			return t
		}
		t = inner
	}
	return t
}

// toolAcceptsRawInput은 감싸개와 상관없이 맨 안쪽 도구가 입력을 스스로 검사하는지 본다.
func toolAcceptsRawInput(t actool.CoreTool) bool {
	raw, ok := innermostTool(t).(rawInputTool)
	return ok && raw.AcceptsRawInput()
}

// toolAliasTarget은 t가 (감싸개 안쪽 어디서든) 별칭이면 원래 도구 이름을 돌려준다.
func toolAliasTarget(t actool.CoreTool) (string, bool) {
	for t != nil {
		if alias, ok := t.(*aliasTool); ok && alias.CoreTool != nil {
			return alias.CoreTool.Name(), true
		}
		w, ok := t.(toolWrapper)
		if !ok {
			return "", false
		}
		t = w.unwrapTool()
	}
	return "", false
}

func (g *guardedTool) unwrapTool() actool.CoreTool            { return g.CoreTool }
func (t *diagnosticTool) unwrapTool() actool.CoreTool         { return t.CoreTool }
func (a *aliasTool) unwrapTool() actool.CoreTool              { return a.CoreTool }
func (t *settlementHiddenTool) unwrapTool() actool.CoreTool   { return t.CoreTool }
func (o *overriddenTool) unwrapTool() actool.CoreTool         { return o.CoreTool }
func (t *e2HTTPInsertAssetsTool) unwrapTool() actool.CoreTool { return t.CoreTool }
func (t *e2HTTPWebSearchTool) unwrapTool() actool.CoreTool    { return t.CoreTool }
func (t *e2HTTPGraphTool) unwrapTool() actool.CoreTool        { return t.CoreTool }
func (t *explorationTool) unwrapTool() actool.CoreTool        { return t.CoreTool }

// 감싸개는 안쪽 도구의 입력 검사 방식을 그대로 하네스에 알린다(norma harness acceptsRawInput은 바깥 값만 본다).
func (g *guardedTool) AcceptsRawInput() bool            { return toolAcceptsRawInput(g.CoreTool) }
func (t *diagnosticTool) AcceptsRawInput() bool         { return toolAcceptsRawInput(t.CoreTool) }
func (a *aliasTool) AcceptsRawInput() bool              { return toolAcceptsRawInput(a.CoreTool) }
func (t *settlementHiddenTool) AcceptsRawInput() bool   { return toolAcceptsRawInput(t.CoreTool) }
func (o *overriddenTool) AcceptsRawInput() bool         { return toolAcceptsRawInput(o.CoreTool) }
func (t *e2HTTPInsertAssetsTool) AcceptsRawInput() bool { return toolAcceptsRawInput(t.CoreTool) }
func (t *e2HTTPWebSearchTool) AcceptsRawInput() bool    { return toolAcceptsRawInput(t.CoreTool) }
func (t *e2HTTPGraphTool) AcceptsRawInput() bool        { return toolAcceptsRawInput(t.CoreTool) }
func (t *explorationTool) AcceptsRawInput() bool        { return toolAcceptsRawInput(t.CoreTool) }

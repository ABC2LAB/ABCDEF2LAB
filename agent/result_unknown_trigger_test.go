package agent

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// renderTriggers가 결과 불명 깨움을 그 줄로 고르는지 본다. 그 갈래가 빠지면 default("done")로 가서 막힌 의도를
// "finished"로 알린다(#1288 변이 P2). 닫힌 DB를 넣어 의도 요약·사실 조회가 바로 실패하게 해서 PG 없이 돈다.
func TestResultUnknownTriggerRendered(t *testing.T) {
	sqlDB, err := sql.Open("pgx", "postgres://unused")
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	ts := (&db.DB{DB: sqlDB}).Exploration(1)
	out := renderTriggers(ts, []TriggerEvent{{Kind: TriggerResultUnknown, IntentID: 68}})
	for _, want := range []string{
		"[Actual changes that triggered this round",
		"\n- The worker of intent #68 (?) stopped",
		"because one of its requests has an unknown result",
		"Never resend that request, including through a new intent",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("result_unknown 깨움에 %q 없음: %q", want, out)
		}
	}
	if strings.Contains(out, "finished") {
		t.Fatalf("결과 불명 의도를 끝난 의도로 알림: %q", out)
	}
}

// 결과 불명으로 멈춘 진단 Worker의 깨움은 끝(done)이 아니라 막힘으로 알리고, 같은 요청을 다시 보내지 않는다는 것과 연달아
// 멈추면 대상 무응답일 수 있다는 단서를 준다(12/10 NodeGoat 3차: 대상이 멈춘 45분 동안 Planner는 heartbeat로만 깼다).
// 저장소를 읽는 의도 요약·사실 번호는 renderTriggers가 채우고, 여기서는 줄 모양만 본다.
func TestResultUnknownTriggerLine(t *testing.T) {
	line := resultUnknownTriggerLine(68, "ReDoS 시간 측정", "#102, #103")
	for _, want := range []string{
		"\n- The worker of intent #68 (ReDoS 시간 측정) stopped",
		"because one of its requests has an unknown result",
		"The intent is blocked. Never resend that request, including through a new intent",
		"suggests the target has stopped answering",
		" Fact ids it produced before stopping: #102, #103",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("result_unknown 줄에 %q 없음: %q", want, line)
		}
	}
	if strings.Contains(line, "finished. Output conclusion") {
		t.Fatalf("결과 불명 의도를 끝난 의도로 알림: %q", line)
	}
	if bare := resultUnknownTriggerLine(5, "?", ""); strings.Contains(bare, "Fact ids") {
		t.Fatalf("사실이 없는데 사실 번호 문구: %q", bare)
	}
	// 결과 불명 깨움은 구체 변화로 깨운 라운드다(정기 점검 머리말 아님).
	if input := plannerRoundInput(true, true, false, line, ""); !strings.HasPrefix(input, plannerChangedLead) {
		t.Fatalf("lead: %q", input[:80])
	}
}

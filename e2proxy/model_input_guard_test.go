package e2proxy

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/modelguard"
)

// 확정 단계 표식은 등록할 때 보내기 전 검사 목록에 먼저 들어간다. 등록이 거부되면 목록에도 없다.
func TestRegisterProgramMarkerAddsToModelInputGuard(t *testing.T) {
	guard := modelguard.NewList()
	execution := &Execution{cfg: Config{ModelInputGuard: guard}}
	prompt := []byte(`{"text":"reflected ` + fixtureMarker + `"}`)
	if _, found := guard.Find(prompt); found {
		t.Fatal("등록 전에 목록에 있음")
	}
	if err := execution.RegisterProgramMarker([]byte(strings.ToUpper(fixtureMarker))); err != ErrConfig {
		t.Fatalf("모양이 틀린 표식 등록 = %v", err)
	}
	if _, found := guard.Find(prompt); found || len(execution.marker) != 0 {
		t.Fatal("거부한 표식이 목록 · 실행에 남음")
	}
	if err := execution.RegisterProgramMarker([]byte(fixtureMarker)); err != nil {
		t.Fatal(err)
	}
	if kind, found := guard.Find(prompt); !found || kind != modelguard.KindE3Marker {
		t.Fatal("등록한 표식을 목록에서 못 찾음")
	}
	// 같은 표식 재등록은 그대로 성공하고, 목록 없는 실행은 지금처럼 등록만 한다.
	if err := execution.RegisterProgramMarker([]byte(fixtureMarker)); err != nil {
		t.Fatal(err)
	}
	if err := (&Execution{}).RegisterProgramMarker([]byte(fixtureMarker)); err != nil {
		t.Fatal(err)
	}
}

// 시험 계정 비밀번호(이전 비밀번호 정책의 가림 값)와 출력 가림 전용 세션 값은 모델 입력에 넣어도 되는 값이라 보내기 전 검사
// 목록에 들어가지 않는다(절대 규칙 2, 2026-11-23 · 11-26).
func TestTestAccountValuesNeverEnterModelInputGuard(t *testing.T) {
	guard := modelguard.NewList()
	execution := &Execution{cfg: Config{ModelInputGuard: guard, PasswordResponse: PasswordResponseMaskSpans}}
	password, session := []byte("synthetic-account-password"), []byte("synthetic-target-session-value")
	if err := execution.AddProtectedPasswords(password); err != nil {
		t.Fatal(err)
	}
	if err := execution.AddRedactValues(session); err != nil {
		t.Fatal(err)
	}
	if len(execution.passwords) != 1 || len(execution.redactOnly) != 1 {
		t.Fatal("시험 전제: 실행에는 등록돼야 함")
	}
	for _, v := range [][]byte{password, session} {
		if _, found := guard.Find([]byte(`{"text":"` + string(v) + `"}`)); found {
			t.Fatal("시험 계정 값이 보내기 전 검사 목록에 들어감")
		}
	}
}

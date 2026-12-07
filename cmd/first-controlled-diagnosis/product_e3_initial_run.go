package main

import (
	"encoding/json"
	"path/filepath"
)

// 최초 회차 E③ 표지(사용자 2026-12-07). 12/1 결정("최초 진단은 자율, 재현은 고른 후보만", #1064)대로 최초 회차는 대상에
// 유효한 정책 선언이 있어도 동결하지 않는다. 그 회차의 확정 단계가 "선언 없음"(declaration_missing)으로 보이면 선언을
// 저장하지 않은 대상과 구분되지 않으므로, 준비 단계가 실행 시작 때 선언이 있었다는 사실만 회차 디렉터리에 남긴다.
// 확정 단계는 동결본이 없고 이 표지가 있으면 initial_run_no_e3로 끈다. 선언 내용·digest는 싣지 않는다(동결본이 아니다).
const (
	productE3InitialRunFile     = "e3-initial-run.json"
	productE3InitialRunVersion  = "e3-initial-run/v1"
	productE3InitialRunMaxBytes = 256
)

type productE3InitialRun struct {
	Version string `json:"version"`
	// DeclarationActive는 실행을 발급한 순간 대상 판에 유효한 선언이 있었는지다. 거짓이면 표지를 쓰지 않는다.
	DeclarationActive bool `json:"declaration_active"`
}

func marshalProductE3InitialRun() ([]byte, error) {
	return json.Marshal(productE3InitialRun{Version: productE3InitialRunVersion, DeclarationActive: true})
}

// readProductE3InitialRun은 표지가 있고 모양이 맞을 때만 참이다. 없거나 깨졌으면 거짓(선언 없음으로 남는다)이다.
func readProductE3InitialRun(runsDir, jobID string) bool {
	raw, err := readPrivateFile(filepath.Join(runsDir, jobID, productE3InitialRunFile), productE3InitialRunMaxBytes)
	if err != nil {
		return false
	}
	var m productE3InitialRun
	return decodeFrozen(raw, &m) == nil && m.Version == productE3InitialRunVersion && m.DeclarationActive
}

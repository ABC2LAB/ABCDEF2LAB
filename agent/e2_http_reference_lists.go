package agent

import (
	"log"
	"os"

	"github.com/Autumn-27/artex/e2sandbox"
)

// e2HTTPJWTSecretListRule은 진단 Bash 지침에 붙는 공개 JWT 서명 비밀 목록 안내다. 2026-12-09 VAmPI 체인에서 Worker가 즉석에서
// 떠올린 비밀 16개만 대조하고 토큰 서명을 '정상'으로 기록했다. 목록 대조는 격리 안 계산이라 대상에 아무것도 보내지 않고,
// 찾은 비밀로 다시 서명한 토큰을 대상에 보내 확인하는 요청만 E②를 지난다.
const e2HTTPJWTSecretListRule = "A read-only list of common JWT HMAC signing secrets, one per line, is at " + e2sandbox.JWTSecretListFile +
	". To check a captured HS256, HS384 or HS512 token for a weak signing secret, verify its signature against every line of that list offline in this shell; the check sends nothing to the target."

// e2HTTPReferenceListPrompt는 격리에 공개 참조 목록이 실제로 붙을 때만 그 안내를 돌려준다. 격리 helper는 이 프로세스와 같은
// 제품 이미지에서 돌고, 이미지에 없는 경로는 붙이지 않는다(e2sandbox.sandboxRuntimePaths). 없는 목록을 안내하면 모델이 없는
// 파일을 읽느라 턴을 버린다.
func e2HTTPReferenceListPrompt(stat func(string) (os.FileInfo, error)) string {
	info, err := stat(e2sandbox.JWTSecretListFile)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("진단 Bash 참조 목록 확인 실패(안내 생략): %v", err)
		}
		return ""
	}
	if !info.Mode().IsRegular() {
		return ""
	}
	return " " + e2HTTPJWTSecretListRule
}

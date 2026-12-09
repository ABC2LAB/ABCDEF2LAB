package e2sandbox

// ReferenceListDir는 격리 안 명령이 읽기 전용으로 보는 공개 참조 목록 디렉터리다. 제품 이미지가 빌드 때 고정 출처·해시로
// 채운다(deploy/product/Dockerfile). 대상에 보내는 입력이 아니라 격리 안에서 오프라인으로 대조하는 자료다. 이미지에 없으면
// 다른 도구 경로처럼 격리에 붙이지 않는다(sandboxRuntimePaths).
const ReferenceListDir = "/usr/share/jindo/wordlists"

// JWTSecretListFile은 흔한 JWT HMAC 서명 비밀 목록이다(wallarm/jwt-secrets, MIT, 한 줄에 하나). 모델이 즉석에서 떠올린
// 짧은 추측만 대조하고 토큰 서명을 '정상'으로 기록하던 문제(2026-12-09 VAmPI 체인) 때문에 넣었다.
const JWTSecretListFile = ReferenceListDir + "/jwt-secrets.txt"

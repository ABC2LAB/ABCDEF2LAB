# 과거 자가 업데이트 User-Agent

`selfupdate-user-agent`는 원본 ARTEX와 이 저장소의 이전 빌드를 찾기 위한 지표다. 현재 엔진은
자가 업데이트를 제거해서 이 값을 새로 내보내지 않는다. 원문 출처는 ABC2LAB/ABCDEF2LAB 커밋
`9e28b30734d3f5002885562ee5f8a8b54106badd`의 `selfupdate/github.go`(`FetchLatest`, 최신 릴리스 조회)와
`selfupdate/stage.go`(릴리스 파일 내려받기)다.

```text
artex-selfupdate
```

이 값은 엔진이 GitHub 릴리스를 조회하거나 내려받을 때 HTTP User-Agent로 보냈다. 송신 로그에서
이 UA로 코드 저장소 호스트에 나간 요청이 보이면 원본 ARTEX나 이전 빌드가 그 호스트에서 돌았음을
시사한다. 운영자가 바꿀 수 있는 문자열이므로 없다고 해서 안전하다고 보지 않는다.

Sigma 규칙과 합성 시험은 이 값을 그대로 유지한다. CSV 지표 ID와 MISP 속성 UUID도 유지한다.

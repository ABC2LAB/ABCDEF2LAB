# E② 관찰의 비교용 경로 칸(`request_compare_path`)

이슈 #1214(2026-12-09). E②(이동찬) ↔ 회차 끝 근거 고르기(`candidateverify`, 최민준) 경계.

## 1. 칸

- `HTTPObservation.RequestComparePath`(`request_compare_path`): 보낸 시도(`forward_attempted`)의 실제 `EscapedPath`에서
  질의만 뺀 경로다.
- 기존 `request_path`와 같은 검사를 거친다: `/`로 시작, 1024바이트 이하, 경로(인코딩을 푼 모양까지)에 우리 제어 비밀·E③
  표식이 없음. 질의에만 보호 값이 있으면 경로는 남는다(질의는 싣지 않음).
- 질의가 없으면 `request_path`와 같은 값이다. 질의가 있으면 `request_path`는 지금처럼 비고 이 칸만 남는다.
- 보내지 않은 시도(거부·미지원)와 검사를 통과하지 못한 경로는 빈 값이다. 이 칸이 생기기 전 관찰도 빈 값이다.

## 2. 쓰는 곳과 싣지 않는 곳

- 쓰는 곳: 회차 끝 신뢰 결과(메모리의 `e2runner.TrustedResult`)로 하는 근거 고르기와 E② 관찰 기록.
- 모델 입력에는 싣지 않는다. `e2proxy.ModelObservations`가 칸을 비운 사본을 만들고, 다음 세 곳이 그 사본을 쓴다.
  - 진단 Worker 도구 결과(`agent.encodeE2HTTPResult`)
  - 후보 근거 원문(`agent` `observeDiagnostic`): 뒤에 후보 검증 모델 입력으로 갈 수 있다.
  - 후보 검증 모델 입력의 관찰(`server.modelObservation`)
- 저장 관찰(`diagnostic_candidate_observations_v2`)에도 싣지 않는다(`candidateverify.makeSource`가 비움). 저장 관찰은 후보 검증
  모델 입력으로 가고, 후보 근거와 바이트로 대조하며(`selectedOriginalObservation`), 행 하나가 4096바이트 상한이다.
- passive v2 판정은 후보 근거(칸 없음)와 신뢰 결과 호출을 같은 모델 사본으로 맞춰 대조한다.
- 범용 재현 검증(`claimverify`)은 모델 입력 칸을 명시해서 고르므로 이 칸과 무관하다.

## 3. 범위 밖

- 근거 고르기(`candidateverify.SelectedEvidenceAttempts`)가 이 칸을 쓰게 바꾸는 일은 최민준 몫이다.
- 경로 ID 객체를 질의 없이 다시 읽어도 같은 객체로 볼지(crAPI 후보 89 갈래, `readComparableObject`)는 판정 쪽에서 따로 정한다.

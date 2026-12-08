# DLP 구조화 데이터 투영

상태: 공통 Go 코어(`dlp` 패키지)다. `llmrec.Recorder`의 DB 기록 경계에는 더 적용하지 않는다(2026-11-30 DLP 폐기 ⑥-2c, 아래 [llmrec 저장 경계](#llmrec-저장-경계)). 연결시험·공유 리포트 출력 보호는 아래에 연결한 별도 계약을 따른다. 외부 모델 사용 허가나 완전한 DLP 적용을 의미하지 않는다.

`llm_records` 본문 기록은 **기본 off 옵트인**이다. 엔진(원본) 모드는 `settings.llm_record`로, 제품은 설치 입력 `llm_records.enabled`로만 켠다(제품 Manager는 `settings.llm_record`를 읽지 않는다). 이 스위치와 별도로 생성되는 **transcripts**(원문 대화 파일, `<dir>/transcripts`)와 **intercept `tool_input`**(원본 도구 입력의 DB 저장·목록 API 응답)은 이 문서 범위 밖이다.

## 목적과 신뢰 경계

민감 응답을 이미 받은 뒤 마스킹하는 것은 그 응답에 접근하지 않았다는 증명이 아니다. E②의 실행 허용 및 E③의 원본 증거 판정은 이 투영과 별도다. 판정용 원본을 마스킹된 출력으로 덮어쓰지 않는다.

이번 코어는 자유 문장에서 모든 개인정보를 찾아낸다고 가정하지 않는다. 서버가 지정한 구조와 값만 출력하고, 자격증명·개인정보·실응답은 필드 전체를 `[REDACTED]`로 바꾼다. 미분류 데이터는 출력하지 않는다. 원문을 보내고 나중에 로그만 가리는 순서로 외부 전송을 보호할 수 없다.

정책은 호스트가 고정한 코드·설정에서 만든다. LLM·대상 응답·요청 JSON이 필드 분류나 enum 허용값을 정하게 해서는 안 된다. `Enum`은 안전성을 추측하는 검사기가 아니라 호스트가 미리 선택한 상수 목록이다. 임의 문장을 enum에 넣으면 보호 전제가 깨진다. 정수 범위에도 상태 코드·시도 횟수 등 해당 필드에 맞는 최소 범위를 둔다. 정책은 출력 목적별로 최소화하고, 진단용 내부 주소 등은 외부 입력용 정책에 자동 포함하지 않는다.

## API

- `New(Limits, map[string]Rule)`은 불변 정책 사본을 만든다. 필수 한도가 없거나 유효하지 않은 규칙은 거부한다. nil/zero 정책도 출력할 수 없다.
- `Redact()`는 타입과 관계없이 값 전체를 바꾼다. 원래 값이 `null`이어도 결과는 `[REDACTED]`다.
- `Bool()`, `Integer(min, max)`, `Enum(fixed...)`은 지정한 메타데이터 값만 유지한다. Integer는 지수·소수 표현을 허용하지 않는다.
- `Object(fields)`, `Array(item)`은 중첩 구조에도 같은 정책을 적용한다. 미등록 키는 전체 문서를 차단한다. 없는 필드는 생성하지 않는다. 필수 증거의 완전성 검사는 E③ 등 호출자의 책임이다.
- `Policy.Project(ctx, input)`은 단일 JSON 객체를 검사하고 `SafeJSON`을 반환한다. 실패 시 빈 결과와 원문 없는 오류만 반환한다.
- `SafeJSON.Bytes()`는 사본을 반환한다. `SafeJSON.Write(ctx, writer)`는 유효한 결과만 writer에 한 번 전달한다. 실패한 투영의 zero 결과는 쓸 수 없다.

키는 대소문자를 구분해 조회한다. 호스트 schema 이름은 영문자로 시작하는 ASCII 영문·숫자·`_`·`-`로 제한하고 최대 64바이트다. 정규화 시 대소문자와 `_`·`-`를 무시했을 때 같은 필드는 한 schema에 중복 등록할 수 없다.

자격증명·개인정보·원문용 주요 이름은 같은 정규화 기준으로 `Redact`만 등록할 수 있다. 예: `Authorization`, `Cookie`, `api_key`, `access_token`, `password`, `email`, `account_id`, `card_number`, `body`, `raw_request`, `raw_response`, `messages`, `error`. 이 목록은 닫힌 schema에 더하는 보조 방어다. 모든 민감 필드 별칭을 찾아낸다는 보장이 아니며, 목록에 없는 이름도 미등록이면 차단된다.

## 차단과 한도

- 미등록 키, 타입·범위·enum 불일치, JSON 중복 키, 후속 문서, 문법 오류는 차단한다. `\u`로 이스케이프한 동일 키도 중복이다.
- 원문 UTF-8 오류와 잘못된 UTF-16 escape는 차단한다. Go JSON 디코더의 보정으로 입력이 달라지지 않도록 디코딩된 U+FFFD도 거부한다.
- 입력·출력 바이트, 값의 깊이, 객체당 필드 수, 배열당 원소 수 한도를 모두 명시한다. 깊이는 root 객체가 1이다. 가려질 값 내부에도 깊이·중복·크기 검사를 적용한다.
- 호스트 schema 깊이 상한은 별도로 64다. 입력 한도가 작다는 이유로 준비된 schema 자체를 바꾸지 않는다.
- 파싱 전·토큰 처리 중·직렬화 전후에 취소를 확인한다. 쓰기 직전에 다시 확인하며 취소된 작업은 writer를 호출하지 않는다.
- writer가 일부만 기록하면 오류를 반환한다. 자동 재시도·원문 fallback은 없다. 기록 시작 후 취소나 I/O 실패는 이미 기록된 바이트를 되돌리지 못하므로 원자적 파일 교체·DB transaction·전송 중지는 해당 어댑터가 책임진다.

오류 문자열에는 입력값·필드 경로·parser offset·writer 오류 원문을 넣지 않는다. writer·context 오류는 `errors.Is/As`로 원인을 검사할 수 있지만, unwrap한 원인을 공유 로그에 출력하지 않는다. 마스킹은 실행·판정·DB 저장 권한이 아니다.

## 최소 연결 예

```go
policy, err := dlp.New(limitsFromHostConfig, map[string]dlp.Rule{
    "status":   dlp.Integer(100, 599),
    "decision": dlp.Enum("allow", "block"),
    "body":     dlp.Redact(),
})
if err != nil {
    return err
}
safe, err := policy.Project(ctx, structuredEvidence)
if err != nil {
    return err // 원문 fallback 금지
}
_, err = safe.Write(ctx, destinationWriter)
return err
```

입력 `{"status":200,"decision":"allow","body":{"private":"fixture"}}`의 결과는 `{"body":"[REDACTED]","decision":"allow","status":200}`다. `{"decision":"미등록 문장"}`은 writer 호출 없이 차단한다.

## llmrec 저장 경계

2026-11-30 DLP 폐기 ⑥-2c(CLAUDE.md 절대규칙 2: 제품 기록은 대상 응답·시험 계정 자격·세션 값을 가리지 않는다)로 `llm_records`에 투영·가림을 걸지 않는다. 대신 아래 기록 규칙을 따른다(`llmrec/record.go`·`llmrec/budget.go`). provider 요청과 호출자에게 전달되는 응답·이벤트·오류는 그대로다.

**본문은 제공자가 응답한 호출만.** Recorder는 제공자 위(transport 위)에서 감싸므로 보내기 전에 막힌 호출도 지나간다. 그래서 본문 칸은 제공자가 응답한 호출에만 채운다: 스트림은 제공자 응답 사건을 하나라도 받았을 때, 원자 호출(Complete)은 오류 없이 돌아왔을 때다. 프롬프트 직렬화도 그 갈래 안에서만 한다. 응답이 없던 호출(보내기 전 검사·연결 실패·429 등)은 메타데이터와 고정 사유 코드만 남는다. 보내기 전 검사가 막는 보호 값(우리 제어 비밀·E③ 표식)은 실제로 나간 호출에 없으므로 기록에도 없다.

| DB 필드 | 저장값 |
|---|---|
| `request_body` | 봉투 `{"format":"llmrec_text_v1","bytes","sha256","omitted_bytes", "text" 또는 "head"·"tail"}`. 글은 정규화 요청의 JSON(설정 칸 → `system` → `messages` 순, 도구는 이름만). 대화 안의 이전 턴 추론 블록은 싣지 않는다(그 추론은 그 턴을 답한 행의 `response_body`에 있다). 256 KiB를 넘으면 앞 32 KiB·뒤 224 KiB만(UTF-8 글자 경계), `bytes`·`sha256`은 자르기 전 전체 값 |
| `response_body` | 같은 봉투. 글은 `{"stop_reason","usage","thinking_bytes","content","reasoning"}`(도구 호출 블록을 앞으로, 추론 블록은 `content`에서 빼서 맨 뒤 `reasoning`에 순서대로 빈 줄로 이어 싣는다. 서명은 싣지 않는다. 추론이 없으면 `thinking_bytes`·`reasoning` 칸이 없다). 256 KiB를 넘으면 앞 192 KiB·뒤 64 KiB만 남긴다. 긴 답 글·도구 입력이 앞 몫을 다 쓰면 추론 시작은 빠질 수 있다. 모델 동작 분석용으로 추론을 싣는다(사용자 결정 2026-12-08, [엔진 언어 전환 6단계](../engine-language-migration.md#내부-추론-6단계)) |
| `raw_request`·`raw_response` | 비움. 제공자 wire 원문은 PR-2(OpenRouter wire 캡처, 기본 꺼짐·확인 회차만)에서 겹치는 부분을 해시+길이로 바꿔 싣는다 |
| `error` | 고정 사유 코드만: `timeout`·`cancelled`·`model_error`·`http_unauthorized`·`http_rate_limited`·`http_server_error`·`http_client_error`·`no_response`. 오류 글은 싣지 않는다. `http_*`는 그 호출이 받은 마지막 HTTP 상태 숫자로 가른다 — 로컬 모델은 Capture 시도 기록, OpenRouter 기록 전용 감싸기는 transport가 호출 문맥의 상태 칸(`llmpolicy.OpenRouterStatus`)에 남긴 숫자(제공자 감싸기가 HTTP 오류를 오류 하나로 바꾸므로) |

응답이 없던 호출(오류 없이 응답 사건 0개로 끝난 스트림 포함, `no_response`)은 `request_body`·`response_body`가 비고 `status`가 `error`, `error`가 사유 코드다. 직렬화에 실패하면 봉투에 `"dropped":"serialize_failed"`만 남긴다.

**회차당 상한.** 한 회차(`task_id`)가 글 칸(`error`·`request_body`·`response_body`·`raw_*`)에 쓰는 총량은 1 GiB이고(긴 회차도 끝까지 분석하게, 2026-12-08), 표지와 사유 코드도 이 안에서 센다. 프로세스 안의 Recorder가 같이 세고, 처음 보는 회차는 DB에 이미 쓴 양(`LLMRecordBytesForTask`)에서 시작한다(준비·실행이 다른 프로세스여도 총량을 지킴). 회차 밖 호출(선택 후보 검증)은 그 회차의 다른 프로세스가 쓴 뒤에 오므로 행을 쓸 때마다 DB 값을 다시 읽고, 이 프로세스가 잡았지만 아직 쓰지 않은 몫을 더한다(다시 읽지 못하면 글 칸을 비운다). 행을 쓸 때마다 들어갈 모양을 큰 것부터 잡는다: 본문 → 글 없이 `"dropped":"run_record_limit"`와 원래 `bytes`·`sha256`만 남긴 표지 → 본문 칸 비움(사유 코드만) → 글 칸 모두 비움. 행(토큰·상태·지연)은 어느 경우에도 쓴다. 이미 쓴 양을 읽지 못하면 그 행의 글 칸을 모두 비운다.

**제품 연결.** 설치 입력 `llm_records.enabled`가 참이면 launch 설정 `llm_records`가 실리고, 준비·실행 프로세스의 Manager가 그 프로세스에서만 기록을 켠다(`Manager.UseLLMRecords`, settings 표에 쓰지 않음). 로컬 모델 설치는 원래 감싸던 Recorder가 켜진 값을 읽는다. OpenRouter 설치는 지금 Recorder로 감싸지 않으므로(사용량·진단은 OpenRouter 정책이 남김), 켠 때만 `WrapRecordsOnly`로 감싼다. 이 감싸기는 사용량 행·진단 사건·Capture·역할 문맥을 건드리지 않고, 기록하는 호출 문맥에 HTTP 상태 숫자만 받는 칸(`llmpolicy.WithOpenRouterStatus`)을 붙인다. 꺼져 있으면 감싸지 않아 호출 경로가 이 기능 전과 같다(공식 측정·파일럿 조건). 선택 후보 검증 모델(`server/candidate_verification_model.go`, 분석·최종 판정)은 회차 밖에서 따로 만든 제공자다. launch `llm_records`가 모델 옵션(`FirstDiagnosisModelOptions.LLMRecords`)으로 실리고, 켠 때만 `llmrec.WrapOutOfRunRecords`로 감싼다. 이 감싸기도 사용량 행·진단 사건·역할 문맥을 건드리지 않는다(후보 사용량은 그 요청 예산이 후보 표에 저장한다). HTTP 상태는 로컬 모델이면 숫자만 담는 Capture(`NewMetadataCapture`)의 시도 기록에서, OpenRouter면 상태 칸에서 읽는다. 감싸기는 요청 예산 `reserve`(보내기 전 검사) 안쪽이라 막힌 호출은 행이 없다. 행은 원본 회차(`task_id`)에 묶어 회차 삭제·archive·회차당 상한을 따르고, `worker`는 `candidate_analysis`·`candidate_verdict`, `session_id`는 `candidate-<검증 요청 ID>-<worker>`다. 이 session은 행에만 쓰는 문맥 값(`llmrec.WithRecordSession`)이라 제공자 요청(세션 헤더)에 실리지 않는다. 꺼져 있으면 감싸지 않아 호출 경로가 이 기능 전과 같다.

기록은 내부 담당자용 DB 표다. 제품 관리 경로는 설정·기록 API를 내주지 않는다(404). 과거 행(가림 값으로 저장된 행)은 그대로 둔다. archive/restore와 `db.InsertLLMRecord` 직접 호출은 별도 책임이다.

## 후속 연결

연결시험 로그와 `/api/llm/test`의 출력 보호는 [LLM 연결시험 출력 DLP](./llm-connection-output.md)에서 따로 정의한다. 이는 일반 로그 전체를 보호한다는 뜻이 아니다.

보고서 출력(종합 보고서·조치 자료·엔진 내보내기)은 가리지 않는다. 공유용 사본도 없다(2026-11-30 DLP 폐기 ⑥-2a, [보고서 내보내기](./report-export-dlp.md)).

일반 로그·감사는 별도 호스트 분류와 어댑터가 필요하다. 각 adapter는 성공한 투영만 목적지로 보낸다. LLM 입력은 검사하거나 가리지 않는다. 이 저장 경계에서 가렸다는 이유로 이미 모델에 보낸 데이터가 보호됐다고 설명해서는 안 된다.

완전 로컬을 기본 운영 원칙으로 유지한다. 외부 모델 API는 명시적으로 선택할 때만 쓴다. 이때 프롬프트와 대상 응답은 가리지 않은 채 제공자로 가므로, 실제 대상은 시작 전에 고객사 승인을 받는다([사전 공지·승인 양식](../external-llm-notice-ko.md)). 문자열 정규식 마스킹으로 외부 전송이 안전하다고 주장하지 않는다.

평가 회차의 외부 API 조건은 [평가 프로토콜 §6](../evaluation/evaluation-protocol.md#6-모델환경-핀)을 따른다. 공개 연습 대상·합성 계정만 다루므로 고객사 승인 대상이 아니다. 외부 API로 측정한 성능을 로컬 배포 성능으로 주장하지 않는다.

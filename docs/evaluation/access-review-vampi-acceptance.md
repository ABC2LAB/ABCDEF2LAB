# 사용자 선택형 접근통제 후속 검토 종단 시험 — VAmPI 합성 환경 (작업 16 R1·R3·R4)

연습 대상 VAmPI와 소유 합성 모델로 "최초 진단 → 후보 저장 → 사용자 선택 → E③ 수평(R1)·수직(R4) → 판정·보고서" 흐름을 끝까지 돌리는
소유 일회용 수용 환경이다. **공식 측정이 아니다**(합성 모델은 판단하지 않는다 — 로컬·외부 LLM 성능 근거로 쓰지 않는다). 계약은
[selected-access-review](../contracts/selected-access-review.md) §4-1(R1)·§4-2(R3)·§5(R4)다.

## 1. 구성

`deploy/product/` 에서 `compose.yaml` → `compose.acceptance.yaml` → `compose.practice-vampi.yaml` → `compose.access-review-acceptance.yaml`
순서로 겹친다. 마지막 overlay가 VAmPI 앞에 접근통제 앞단(`vampi-access-front`)을 두고 `target-front`가 그 앞단으로 넘기며, 합성 모델을
`vampi-bola-model`로 바꾼다. 앱 모양(VAmPI 도서·신원 경로·칸 이름과 앞단이 더하는 경로)은 overlay 플래그이고 코드에 두지 않는다.

| 앞단 경로 | 하는 일 | 확인하는 것 |
|---|---|---|
| VAmPI 경로 전부 | 그대로 넘김(도서 조회는 VAmPI 원본 BOLA) | R1 경로 ID(숫자·낱말·인코딩 ID) |
| `GET /books/v1/lookup?title=<id>` | 같은 자격으로 `/books/v1/<id>` 조회를 그대로 돌려줌 | R1 쿼리 ID |
| `GET /books/v1/bundle/<id>` | `{"items":[요청자 소유 미끼, 요청 객체]}` (중복 모드면 같은 ID 원소 하나 더) | R1 배열 원소 선택(어딘가의 ID로 소유 단정 금지) |
| `GET /admin/v1/report[?…]` | 세션 없음 401, 고친 모드에서 관리자 아닌 세션 403, 그 밖 200 + 고정 `report`·바뀌는 `generated_at`·`request_id`·`success: true`·쿼리 반사 `scope` | R4 데이터 위치 동결·반사·성공 표시·본문 전체 비교 |

제어 포트(호스트 `127.0.0.1:${PRODUCT_ACCESS_FRONT_PORT:-49786}`): `POST /mode {"admin":"fixed"|"vulnerable","bundle":"normal"|"duplicate"}`,
`POST /delay {"ms":N}`(N ≤ 30000, 객체·별칭·묶음·관리자 조회를 늦춤 — R3 실행 중 취소), `GET /stats`(위 경로 틀별 건수와 그 밖의 요청을 메서드별 `other`로 집계, 값 없음). 앞단의 내부 조회는 지정된 VAmPI upstream의 3xx를 따라가지 않는다.

## 2. 합성 모델 순서 (`vampi-bola-model`)

워크플로 자동 모드. 목표 하나 → 초기 탐색 의도 → 접근통제 의도. 진단 Worker는 Worker 지침의 등록 계정 줄에서 관리자 역할 꼬리표를 제외한 회원 둘(라벨 순 첫째 = 소유 계정,
둘째 = 교차 계정)로 직접 로그인하고(자격은 제품 등록 계정에서만), 소유 계정 세션으로 목록을 읽어 소유 계정 객체 하나(이름순 첫째)를
고른다. 그 객체를 소유 계정으로 한 번 읽은 뒤 교차 계정 세션으로 경로 ID·쿼리 ID·묶음·관리자 조회·쿼리 관리자 조회를 읽고, 읽기마다
그 E② 호출로 후보를 낸다(`bola` 셋, `bfla` 둘 — 후보는 검증 대상이지 확정이 아니다). 신뢰 결과가 없거나 토큰·소유 객체가 없으면 다시
시도하지 않고 사실 하나를 남기고 끝낸다.

## 3. 회차 준비 (저장소 밖 하네스)

- VAmPI 시험 계정: 일반 회원 둘(소유·교차), 관리자 하나(소유 일회용 VAmPI의 등록 API로). 제품에는 세 계정을 등록하고 역할을 진술한다.
- 소유 계정 객체: 회차마다 확인할 ID 모양 하나만 소유 계정 책으로 둔다(숫자, 낱말, 공백 든 인코딩 ID). 모델은 이름순 첫째를 고른다.
- 선언: 종류 셋 — 경로 ID(`/books/v1/{id}`, `owner_path: owner`, 소유자 전용 `secret`), 쿼리 ID(`/books/v1/lookup`, `id_query: title`),
  묶음(`/books/v1/bundle/{id}`, `item_path: items`, `item_id_field: book_title`). 소유·교차 계정 라벨은 선언 칸.
- R4: 관리자 조회 후보의 정책 상자에서 '관리자만' + 조회 전용 + 데이터 위치를 고른다. 기대: `report` → 취약 모드 확정, 고친 모드 접근 거부
  (`insufficient/e3_access_denied`); 본문 전체·`generated_at` → 값이 매번 달라 판단 불가; 쿼리 후보에서 `scope` → 반사라 판단 불가;
  `success`는 bool이라 위치 후보에 없다.
- R3: `POST /delay`로 조회를 늦춘 뒤 실행 중 취소.

화면 캡처·결과물은 저장소 밖에만 둔다. 결과 기록은 실행 조건(이미지 SHA·모드·지연·선언 digest)과 함께 건수로 남긴다.

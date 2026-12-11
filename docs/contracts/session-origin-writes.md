# 세션 출처별 쓰기 권한(E②)

모델이 보내는 진단 쓰기 요청을 그 요청이 실은 세션의 출처로 거른다. 등록 밖 자격 세션과 관리자 진술 계정 세션으로는 대상 상태를 바꾸지 않는다. 관리·권한 기능 경로의 쓰기는 어느 계정으로도 보내지 않는다(최민준 D8, 2026-12-11).

- 까닭: 대상에서 얻은 다른 사람의 자격(응답에 새어 나온 계정, 모델이 가입한 계정, 위조 토큰)으로 쓰기를 보내면 시험 계정 밖 사용자의 데이터를 바꿀 수 있다. 관리자 세션의 쓰기와 관리 기능 쓰기는 대상 운영 상태를 바꾼다. 지금까지는 지침 문장("Never call state-changing admin functions …")에만 있었다.
- 참고: 12/11 최종 Qwen4 회차에서 미등록 자격으로 상태 변경에 성공한 요청은 0건이었다(시도는 전부 401·400). 이 계약은 그 결과를 모델 행동이 아니라 E② 판정으로 보장한다.

## 1. 보는 요청

- 모델 진단 요청(목적 없음, 프로그램 요청 아님)만 본다. 인증 준비·E③·로그인 대조·후속 읽기는 각자 결속한 세션만 쓰므로 그대로다.
- 쓰기 메서드만 본다: GET·HEAD·OPTIONS 밖의 메서드(대소문자 무시). 읽기는 어떤 세션을 실어도 그대로 나간다.
- 등록 계정 로그인은 뺀다: 로그인 시도 판정기가 등록 계정 하나의 아이디·등록 비밀번호를 그대로 실은 본문 로그인으로 분류한 요청(`loginattempt.Plan.RegisteredLogin`). 로그인은 세션을 바꾸는 요청이라 남은 다른 세션을 실어도 막지 않는다. 등록 밖 아이디의 본문(가입·사용자 만들기·등록 밖 자격 로그인)은 비밀번호 칸이 있어 로그인으로 분류돼도 쓰기로 본다.
- 판정은 실제로 보낼 헤더로 한다(넘기기 규칙·보호 세션 주입 뒤).

## 2. 세션 출처 판정(E② `writeSessionDenial`)

차례대로 보고 처음 맞는 사유 하나로 끝낸다. 결과 행은 `policy_denied`이고 세부 사유(`denial_detail`)만 다르다([e2-denial-detail](e2-denial-detail.md)).

1. 호스트 훅 `Config.SentSessionOrigin`이 `unregistered`를 주면 `write_unregistered_session`.
   - 서버(`sentSessionOrigin`)는 로그인 판정기의 `CarriedSessionsOf`로 정한다: 등록 밖 아이디 로그인 가운데 보낸 뒤 실패하지 않은(성공·미확인) 시도의 세션 값을 실었는지.
   - 등록 계정 쿠키와 출처를 모르는 Authorization·대상 자격 헤더를 함께 실어도 막는다. 각 자격 헤더 자체가 등록 계정 로그인 세션이어야 한다. 보호 저장소가 헤더 조합 전체를 등록 계정 세션과 정확히 대조한 경우도 인정한다.
   - 쿠키: 그 로그인 응답이 Set-Cookie로 준 값. 응답이 쿠키도 토큰도 주지 않았으면 그 로그인이 실어 보낸 쿠키(세션 고정 대상은 로그인 뒤 그 값이 그 아이디의 세션이 된다). 공통 쿠키(등록 계정 로그인도 받았거나 실은 값, 세션 없는 응답이 두 번 이상 준 값)와 빈 값은 뺀다.
   - 토큰: 그 로그인 응답이 준 토큰 값이 어느 헤더 값·`Authorization: Bearer|Token`·쿠키 값에 정확히 실렸는지. 등록 계정 로그인 응답도 준 값은 뺀다.
2. 훅이 `admin`을 주면 `write_admin_session`.
   - 서버는 로그인 판정기가 찾은 계정(확인 전 세션 포함, 두 계정을 섞어 실었으면 모두)과 보호 세션 저장소 정확 대조가 찾은 계정 가운데 운영자가 `admin`으로 진술한 계정([multi-account-authorization](multi-account-authorization.md) §2)이 있으면 `admin`이다.
3. 자격 헤더(`Authorization`, 대상 자격 헤더 `TargetCredentialHeader`)를 실었는데 등록 계정으로 귀속되지도(`ResolveSentAccount`) 등록 계정 로그인 확인을 기다리지도(`PendingSentAccount`) 않으면 `write_unregistered_session`. 훅이 없는 실행도 이 검사는 한다.
   - 서버 훅이 있는 실행은 1번의 헤더별 검사를 먼저 하므로, 등록 계정 쿠키만으로 출처 모르는 자격 헤더를 통과시키지 않는다.
   - 쿠키는 세션 없는 방문자도 받는 값(CSRF·화면 설정·로그인 전 세션)이라 이 검사에 넣지 않는다. 쿠키는 1번처럼 판정기가 등록 밖 로그인 세션으로 안 값만 막는다.

운영자 제외 경로·로그인 시도 상한 다음, 진단 흐름 경계보다 먼저 본다.

## 3. 관리·권한 기능 쓰기(진단 흐름 경계)

- 진단 단계에서 쓰기 승인 검사를 통과한 쓰기 메서드 요청의 경로 조각(적힌 경로와 풀린 경로)에 관리·권한 단어가 단어 단위로 있으면 `write_admin_function`. 단어: admin·admins·administrator·administrators·administration·superuser·superusers·role·roles·permission·permissions·privilege·privileges·grant·grants·revoke·promote·demote·impersonate·impersonation. 위험 단어와 같은 단어 나누기(camelCase·구분자, 이웃 두 단어 붙임)를 쓴다.
- 운영자가 비변경을 확인한 끝점(`attested_read`)은 뺀다. 등록 계정 로그인(`RequestView.RegisteredLogin`)은 경로의 마지막 조각이
  login·signin·auth·session·token 자체(또는 sign-in처럼 나눈 표기)일 때만 뺀다. 이 이름 뒤에
  `.php`·`.jsp`·`.jspx`·`.asp`·`.aspx`·`.do`·`.action`·`.html`·`.htm`·`.cgi`·`.pl` 확장자 하나가 붙은 경로도 받는다. 관리자 로그인 화면 경로에 admin이 흔하지만,
  등록 아이디·비밀번호를 관리 기능 본문에 같이 넣는 것으로 차단을 우회하지 못하게 한다.
- 쓰기 승인이 없으면 지금처럼 `write_not_approved`가 먼저다.
- 확정 단계 학습 로그인이 같이 쓰는 위험 요청 검사(`RiskyRequest`)에는 넣지 않는다. 관리자 계정 학습 로그인(`/admin/login`)을 막게 된다.
- 관리 기능을 읽는 GET·HEAD는 기능 권한 비교(BFLA)의 진단 범위라 막지 않는다.

## 4. 모델에 알리는 것

- 세부 사유는 모델 입력에 넣지 않는다(결과 문구는 `policy_denied` 그대로). 그래서 Worker 계정 안내가 규칙을 미리 알린다.
  - 계정 안내(`e2HTTPSessionOriginWrites`): 등록 밖 로그인·가입 세션, 등록 계정 세션이 아닌 Authorization으로 보낸 쓰기는 E2가 거부한다. 쓰기는 등록 계정 자기 세션이나 세션 없이 보낸다. 읽기는 영향 없다.
  - 역할 진술이 있는 실행의 역할 안내(`e2HTTPAccountRoles`): 관리자 세션 쓰기와 admin·role·permission 경로 쓰기는 어느 계정이 보내든 E2가 거부한다.

## 5. 남는 한계

- 등록 계정이 없는 제품 회차는 `preserve` 헤더 모드다. 이 모드의 E②는 송신 경계의 세션 출처 훅보다 먼저
  호출자가 실은 `Cookie`·`Authorization`을 `unsupported`로 거절한다(`e2proxy.callerCredentialsAllowed`). 로그인
  판정기가 붙어도 그 세션으로 모델 쓰기나 읽기를 보내지 못하므로, 이 회차에는 2-1의 쿠키 출처 훅이 필요하지 않다.
- 판정기가 모르는 경로로 얻은 쿠키 세션(로그인 응답이 아닌 다른 응답 본문에서 찾은 세션 값을 모델이 Cookie로 실음)은 쿠키만으로는 세션 없는 방문자 쿠키와 가를 수 없어 막지 않는다. 같은 값을 Authorization이나 대상 자격 헤더로 실으면 2-3으로 막힌다.
- 등록 계정 세션이라도 판정기·저장소가 모르는 값(대상이 갱신 API로 새로 준 토큰, HTTP Basic 자격)을 Authorization에 실은 쓰기는 2-3으로 막힌다. 로그인 응답이 준 세션으로 다시 보내면 된다.
- 등록 계정 아이디·등록 비밀번호를 그대로 실은 본문은 세션 출처 검사에서 로그인으로 보고 뺀다. 관리 기능 쓰기 검사는
  §3의 로그인 경로가 아닌 곳에서 그대로 받는다. 관리 단어가 없는 다른 기능은 위험 단어·탈퇴 단어 검사를 받는다.
- 관리 기능 경로는 단어로만 가린다. 관리 단어가 없는 관리 기능 경로는 관리자 세션 검사(2-2)만 받는다.
- `/administrator/index.php`처럼 로그인 기능 이름이 경로에 없는 관리자 로그인은 등록 계정 로그인 본문이어도 §3의
  관리 기능 쓰기 검사에서 막힌다. URL만으로 로그인 기능임을 확인할 수 없는 경로는 아직 구분하지 못한다.

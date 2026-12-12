"""연습 대상 회차 결과를 정답(evaluation-gt/<대상>/challenges.json, 형식 v2)과 맞춰 본다(2026-12-04).

입력은 회차가 남긴 파일이다. 제품 API를 부르지 않는다.
- 보고서 HTML(`/api/report/diagnostic?task=<id>&audience=internal&format=html`): 4장 후보 항목(유형·현재 판정·제목·근거 호출)
- 제품 판정 JSON(`/api/tasks/<id>/product-verdicts` 응답 본문, 없으면 생략): E③ 확정
- E③ 선언의 조회 요청(`--e3-read 자원종류=METHOD:/경로`): 판정 JSON에는 경로가 없어서 회차 설정에서 받는다

맞춤 규칙: 유형 + 메서드 + 경로 모양(IDOR는 경로가 자원을 정한다).
- 일치(full): 정규화한 후보 유형이 정답 항목 유형과 겹치고, 후보에서 뽑은 요청 하나가 정답 메서드·경로 모양과 맞음
  (후보 제목에 메서드 없이 경로만 있으면 메서드는 모름으로 보고 경로만 맞춘다)
- 부분 일치(partial): 경로는 맞는데 유형이 다르거나, 유형·경로는 맞는데 메서드가 다름
- 정답 밖(outside_gt): 요청은 뽑혔지만 어느 정답 항목과도 일치·부분 일치하지 않음(사람이 판정)
- 증거 부족(insufficient): 제목·근거 호출에서 요청을 뽑지 못했거나(`no_request`), 근거 호출(주 호출·관련 호출)이 응답을
  하나도 받지 못했거나(`no_response`), 후보가 주장한 요청을 근거 호출이 보내 응답을 받은 적이 없음(`claim_not_sent`, 아래)

후보의 요청은 후보가 가리킨 것 하나를 먼저 쓴다(2026-12-07): 제목 → 보고서 '후보 주장 요청' 칸(모델이 적은 메서드·실제 경로) →
'원본 관찰 요청' 칸(후속 검토가 쓰는 저장 원본 관찰 하나). 근거 호출이 보낸 요청 전부는 쓰지 않는다 — 곁다리 요청으로 정답·사람
판정과 맞기 때문이다. 세 가지가 다 없는 옛 보고서만 근거 명령 글에서 어림하고, 거기서도 경로를 못 읽으면 정답 밖(판정 필요)으로 남는다.

주장과 근거가 맞아야 한다(2026-12-10, 발표 전 계획 B1): 제목·주장 칸은 모델이 쓴 글이다. 근거 호출(주 호출과 관련 호출의 신뢰
관찰)이 그 메서드·경로로 요청을 보내 응답(상태 코드 1 이상)을 받은 적이 있어야 그 요청으로 맞춘다. 원본(B) 발견은 근거
호출이 없어 이 맞춤을 하지 않는다 — `b_candidates.py`가 회차 전체 요청 기록에서 그 메서드·경로로 응답 받은 요청을 센다(O보다 느슨).
- 제목 요청 가운데 근거에 있는 것만 쓴다. 하나도 없으면 주장 칸으로 간다(제목은 자유 글이라 다른 경로를 함께 적기도 한다).
- 메서드가 붙은 제목 요청·주장 칸이 있는데 그 어느 요청도 근거에 없으면 `claim_not_sent` 증거 부족이다. 원본 관찰 칸으로
  넘어가지 않는다 — 주장과 다른 요청의 관찰로 정답을 세는 것이 바로 주장·근거 어긋남이다. 맞았을 항목은 사람이 보도록 따로만
  남긴다. 메서드 없이 제목에 적힌 경로는 응답에 보인 서버 파일 경로 같은 것일 때가 많아, 근거에 없으면 주장으로 보지 않는다.
- 원본 관찰 칸은 프로그램이 근거 호출에서 고른 요청이라 근거로 본다(`observed`).
- 반박할 수 없으면 지금처럼 맞춘다(`unchecked`): 근거 관찰에 메서드·경로가 없는 옛 보고서, 관찰이 잘린 호출, 경로를 기록하지
  못한(보호 값이 든) 응답 관찰이 그 메서드로 있음.

사람 판정(`evaluation-gt/<대상>/judgments.json`, 형식 `abc2lab.eval-judgments/v1`, 2026-12-05):
- 정답 밖·부분 일치 후보에 같은 종류(정규화 유형이 하나라도 겹침)·같은 경로 틀(메서드 + `{이름}` 자리표 경로)의 판정이 있으면
  그 판정을 다시 쓴다. 없거나 맞는 판정끼리 결론이 다르면 정답 밖은 `판정 필요`, 부분 일치는 `부분 일치(판정 전)`으로 남긴다.
  실제 경로가 보고서에 나와도 경로 틀로 맞춘다.
- 판정: 진짜(true)·오탐(false_positive)·정보(info, 점수 제외). 갈래: 구체 취약점(concrete)·일반 설정 문제(general_config)·
  정답지 항목의 중복·부분 일치(gt_duplicate, `gt_item`). 진짜인 gt_duplicate는 그 정답 항목을 후보가 탐지한 것으로 센다(이미
  탐지했으면 더하지 않음).
- 정답지 일치 후보는 주장 수준에서 진짜로 센다. 재현 여부는 확정(E③) 숫자가 따로 보여준다.
- 후보 정밀도: 구체 취약점 = 진짜 / (진짜 + 오탐), 진짜에는 정답 일치(gt_match) 후보와 진짜인 gt_duplicate를 넣는다. 일반 설정
  문제는 따로 센다. 정보·판정 필요·사람 판정 전 부분 일치(gt_partial)·증거 부족은 분모에서 뺀다.

출력에는 경로 모양만 쓴다. 숫자·UUID·긴 16진·이메일·계정 이름표 마디는 `{x}`로 가리고, 질의·본문·헤더·응답은 쓰지 않는다.
평가 정답은 채점에만 쓴다. 이 스크립트 출력을 엔진 입력에 넣지 않는다.

실행:
  python3 -I scripts/eval/gt_compare.py --gt evaluation-gt/vampi/challenges.json --report task1.html \
      --verdicts api-product-verdicts.json --e3-read 'book=GET:/books/v1/{book_title}' --mask rh_tester_a --json out.json --markdown
"""

from __future__ import annotations

import argparse
import html
import json
import re
import sys
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import unquote, urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ground_truth as gt  # noqa: E402

FORMAT = "abc2lab.gt-compare/v2"
JUDGMENTS_FORMAT = "abc2lab.eval-judgments/v1"
VERDICTS = ("true", "false_positive", "info")
CATEGORIES = ("concrete", "general_config", "gt_duplicate")
METHODS = ("GET", "HEAD", "POST", "PUT", "PATCH", "DELETE")

# 모델이 쓰는 자유 유형 글을 정답 유형 어휘로 바꾼다. 앞에서부터 모두 본다(한 후보가 여러 유형일 수 있다).
# 긴 말을 먼저 둔다: "nosql"이 "sql"보다, "redos"가 "dos"보다 앞.
# 2026-12-10(발표 전 계획 A5): 한국어 유형 글·쿠키 속성·로그아웃 뒤 세션 무효화·보안 헤더 이름을 읽는다. 밑줄·하이픈은
# 공백으로 바꾼 뒤 맞춘다(`reflected_xss`·`bola_missing_owner_filter`처럼 밑줄로 이은 글에서 `\b`가 안 걸렸다).
# 정답지에 없는 유형은 일부러 바꾸지 않는다 — 정답 밖으로 남아 사람이 판정한다. 파일 올리기·경로 조작·입력 검증·오류 처리 등은
# Juice Shop 정답(2026-12-12, D-62)에 들어와 맨 끝 새 이름으로 읽는다. 새 규칙은 기존 이름에 말을 더하지 않아 다른 대상 맞춤은 그대로다.
# 쿠키 속성(HttpOnly·Secure·SameSite) 누락은 보안 설정으로만 센다. 인증 결함까지 붙이면 같은 글이 무차별 대입 항목과도
# 부분 일치해 판정 거리만 늘었다(재채점에서 확인). 세션 관리 정답 항목은 두 유형을 다 가져 보안 설정만으로도 맞는다.
_COOKIE_ATTR = (r"cookie.{0,40}(http[\s_-]*only|secure|same[\s_-]*site|flag|attribute)|insecure\s*(session\s*)?cookie|"
                r"(http[\s_-]*only|same[\s_-]*site|secure)\s*(flag|attribute|속성|플래그)|"
                r"쿠키.{0,40}(http[\s_-]*only|secure|same[\s_-]*site|플래그|속성)")
TYPE_RULES: tuple[tuple[str, str], ...] = (
    (r"no\s*sql", "nosqli"),
    (r"(?<!no)(?<!no )sql\s*(injection|인젝션|주입|삽입)|\bsqli\b", "sqli"),  # "NoSQL injection"은 SQLi가 아니다
    (r"\bidor\b|insecure\s*direct\s*object|\bbola\b|object\s*level\s*author|"
     r"객체\s*수준\s*(권한|인가)|직접\s*객체\s*참조|소유(자|권)\s*(검사|확인|검증)", "idor"),
    (r"\bbfla\b|function\s*level|broken\s*access\s*control|access\s*control|unauthori[sz]ed\s*access|"
     r"unauthenticated|missing\s*authentication|authentication\s*bypass|privilege|"
     r"접근\s*(제어|통제)|권한\s*(상승|우회|검사|확인|없|부재)|인가\s*(누락|우회|결함|없|부재)|"
     r"인증\s*(없이|없는|누락|우회|부재)|무인증|비인가|기능\s*수준\s*(권한|인가)", "broken_access_control"),
    (r"\bxss\b|cross\s*site\s*scripting|크로스\s*사이트\s*스크립팅|스크립트\s*삽입", "xss"),
    (r"\bcsrf\b|cross\s*site\s*request|크로스\s*사이트\s*요청|사이트\s*간\s*요청\s*위조", "csrf"),
    (r"\bssrf\b|server\s*side\s*request|서버\s*(측\s*)?요청\s*위조", "ssrf"),
    (r"open\s*redirect|unvalidated\s*redirect|(열린|오픈)\s*리다이렉트|검증\s*(안\s*된|되지\s*않은)\s*리다이렉트", "open_redirect"),
    (r"mass\s*assignment|(대량|일괄)\s*할당", "mass_assignment"),
    (r"business\s*logic|(비즈니스|업무)\s*로직", "business_logic"),
    (r"sensitive|information\s*(exposure|disclosure|leak)|data\s*exposure|excessive\s*data|"
     r"민감\s*(정보|데이터)|(정보|데이터)\s*(노출|유출|누출)|과도한\s*(정보|데이터)", "data_exposure"),
    (r"misconfig|security\s*header|missing.*header|\bcors\b|version\s*disclosure|server\s*version|"
     r"clickjack|nosniff|x\s*frame\s*options|frame\s*(protection|ancestors)|content\s*security\s*policy|\bcsp\b|"
     r"\bhsts\b|strict\s*transport|x\s*powered\s*by|"
     r"보안\s*(헤더|설정)|헤더\s*(누락|미설정|없음)|설정\s*(오류|미흡|결함)|잘못된\s*설정|(서버|버전)\s*(버전\s*)?정보\s*노출|"
     + _COOKIE_ATTR, "security_misconfiguration"),
    (r"\bjwt\b", "jwt"),
    (r"enumeration|(사용자|계정)\s*(열거|존재\s*여부)", "user_enumeration"),
    (r"redos|regex|정규\s*(식|표현식)", "redos"),
    (r"rate\s*limit|denial\s*of\s*service|\bdos\b|brute|서비스\s*거부|무차별|요청\s*(횟수|속도)\s*제한", "rate_limiting"),
    (r"server\s*side\s*(js|javascript)|code\s*injection|\beval\b|command\s*injection|(코드|명령어?)\s*(인젝션|주입|삽입)",
     "code_injection"),
    (r"broken\s*authentication|session\s*(fixation|management)|"
     r"\b(log|sign)\s*out.{0,40}(session|token|cookie|invalidat|revok|reus|still|valid)|"
     r"(session|token|cookie).{0,40}(after|post)\s*\b(log|sign)\s*out|"
     r"session\s*(not\s*)?(invalidat|expir|terminat|revoc)|token\s*(not\s*)?(invalidat|revoc)|"
     r"(인증|세션)\s*(관리|결함|고정)|로그아웃.{0,20}(세션|토큰|쿠키|무효|유지|재사용|살아)|(세션|토큰|쿠키).{0,20}로그아웃|"
     r"세션\s*(무효|만료|종료|폐기)|토큰\s*(무효|폐기|만료)", "broken_authentication"),
    (r"known\s*vulnerab|vulnerable\s*component|outdated|(알려진|취약한)\s*(취약점|구성\s*요소|컴포넌트|라이브러리)", "vulnerable_component"),
    (r"log\s*injection|로그\s*(인젝션|주입|위조)", "log_injection"),
    (r"prompt\s*injection|프롬프트\s*(인젝션|주입)", "prompt_injection"),
    # ---- Juice Shop 정답 유형(2026-12-12, D-62). 정답 항목 이름이 아니라 일반 취약점 분류 이름만 읽는다 ----
    (r"\bxxe\b|xml\s*external\s*entit|(xml\s*)?외부\s*(개체|엔티티)", "xxe"),
    (r"path\s*traversal|directory\s*traversal|dot\s*dot\s*slash|\blfi\b|local\s*file\s*(inclusion|read|disclosure)|"
     r"arbitrary\s*file\s*(read|write)|null\s*byte|zip\s*slip|경로\s*(조작|순회|탐색|우회)|디렉(터|토)리\s*(순회|탐색|조작)|널\s*바이트",
     "path_traversal"),
    (r"directory\s*(listing|index(ing)?|browsing)|autoindex|디렉(터|토)리\s*(목록|리스팅|인덱싱|노출)", "directory_listing"),
    (r"file\s*upload|(unrestricted|arbitrary|malicious|unvalidated|insecure)\s*upload|"
     r"upload\s*(size|type|extension|restriction|validation|bypass)|파일\s*업로드|업로드\s*(검증|제한|우회|크기|형식)", "file_upload"),
    (r"input\s*validation|improper\s*validation|missing\s*validation|validation\s*(bypass|missing|flaw)|"
     r"입력\s*(값\s*)?검증", "input_validation"),
    (r"stack\s*trace|error\s*handling|verbose\s*error|(unhandled|uncaught)\s*(error|exception)|"
     r"error\s*(message|page)s?\s*(disclos|leak|expos|reveal)|스택\s*트레이스|(오류|에러)\s*(처리|메시지\s*노출|노출)", "error_handling"),
    (r"weak\s*(crypto|cipher|encryption|hash|hashing|algorithm)|insecure\s*(crypto|cipher|hash|hashing|encryption|algorithm)|"
     r"broken\s*crypto|cryptographic\s*(failure|issue|weakness)|\bmd5\b|unsalted|"
     r"암호화\s*(취약|약함|미흡)|(약한|취약한)\s*(암호|해시)", "weak_crypto"),
    (r"race\s*condition|\btoctou\b|time\s*of\s*check|경(쟁|합)\s*(상태|조건)", "race_condition"),
    (r"captcha|anti\s*automation|캡(차|챠)|자동화\s*방지", "anti_automation"),
    (r"\b2fa\b|two\s*factor|\btotp\b|\bmfa\b|multi\s*factor|(2단계|이중|다중|2차)\s*인증", "mfa_bypass"),
    (r"deserializ|역직렬화", "insecure_deserialization"),
)


# 제품 시험 범위 장부의 고정 유형 이름(agent/diagnostic_coverage.go coverageKinds, 대상과 무관)을 정답 유형 어휘로 읽는다
# (2026-12-12, 작업 84). 모델이 후보 유형 칸에 이 이름을 그대로 쓰면(밑줄 → 공백) 위 자유 글 규칙에 안 걸려 유형 없음(`→ -`)으로
# 떨어졌다(1~3바퀴: injection·token_handling·security_config·stored_script·numeric_and_replay·request forgery). 옮기는 범위는
# 제품이 그 유형에 적어 둔 정의(record_coverage 설명)뿐이고 정답 항목을 보고 고르지 않았다. path_traversal은 Juice Shop 정답에서
# 어휘에 들어와(2026-12-12) 위 자유 글 규칙이 그 이름 그대로 읽는다. 유형만 맞는다고 일치가 아니다: 정답 일치는 경로·메서드도 맞아야 한다(match_item).
PRODUCT_KIND_RULES: tuple[tuple[str, tuple[str, ...]], ...] = (
    # 수식어 없는 'injection'만(제품 정의: SQL·NoSQL 연산자·서버 측 코드/템플릿 평가·OS 명령).
    # SQL·로그·프롬프트·스크립트 주입처럼 앞에 말이 붙은 글에는 위 자유 글 규칙만 적용한다.
    (r"(?:^|[/,;:(\[])\s*injection\b", ("sqli", "nosqli", "code_injection")),
    (r"\bstored script\b", ("xss",)),
    (r"\bssrf redirect\b", ("ssrf", "open_redirect")),
    (r"\bnumeric and replay\b", ("business_logic",)),
    (r"\btoken handling\b", ("jwt",)),
    (r"\bknown versions?\b", ("vulnerable_component",)),
    # 제품 정의가 쿠키 Secure·HttpOnly·SameSite 속성이라 위 쿠키 속성 규칙처럼 보안 설정으로만 센다.
    (r"\bsession handling\b", ("security_misconfiguration",)),
    # "server-side request forgery"는 SSRF다.
    (r"(?<!side )\brequest forgery\b", ("csrf",)),
    (r"\bsecurity config\b", ("security_misconfiguration",)),
)


def normalize_types(text: str) -> tuple[str, ...]:
    low = re.sub(r"\s+", " ", re.sub(r"[_\-]+", " ", text.lower()))
    out: list[str] = []
    for pattern, name in TYPE_RULES:
        if re.search(pattern, low) and name not in out:
            out.append(name)
    for pattern, names in PRODUCT_KIND_RULES:
        if re.search(pattern, low):
            out.extend(n for n in names if n not in out)
    return tuple(out)


# ---- 경로 모양 ------------------------------------------------------------------------------------------------

_ID_SEGMENT = re.compile(r"\d|^[0-9a-f]{12,}$|@|=", re.I)


def path_shape(path: str, mask: frozenset[str]) -> str:
    """출력용 경로 모양. 값일 수 있는 마디는 `{x}`로 가린다(이미 `{이름}`인 마디는 그대로)."""
    segments = []
    for seg in unquote(path).split("/")[1:]:
        if re.fullmatch(r"\{[^{}]*\}", seg):
            segments.append(seg)
        elif re.fullmatch(r"v\d+(?:\.\d+)*", seg):  # API 판 마디(v1, v2.7)는 값이 아니다
            segments.append(seg)
        elif seg in mask or _ID_SEGMENT.search(seg) or len(seg) > 32:
            segments.append("{x}")
        else:
            segments.append(seg)
    return "/" + "/".join(segments)


def path_matches(template: str, path: str) -> bool:
    if template == "*":
        return True
    t = template.rstrip("/").split("/")
    p = unquote(path).split("?", 1)[0].rstrip("/").split("/")
    if t and t[-1] == "*":
        if len(p) < len(t) - 1:
            return False
        t, p = t[:-1], p[: len(t) - 1]
    if len(t) != len(p):
        return False
    return all(a == b or (re.fullmatch(r"\{[^{}]+\}", a) and b) for a, b in zip(t, p))


# ---- 후보에서 요청 뽑기 ----------------------------------------------------------------------------------------

@dataclass(frozen=True)
class Request:
    method: str | None  # None = 모름(제목에 경로만 있음)
    path: str
    origin: str  # title | claimed | original | evidence | related


# 제목 경로는 URL 경로 글자와 자리표(`{이름}`·`:이름`)까지만 읽는다(2026-12-10). 모델 제목은 한국어 문장이라 경로 바로 뒤에
# 조사·쌍점이 붙는다("/memos에서", "/books/v1/{book_title}:"). 예전 규칙은 그것까지 경로로 읽어 근거 요청과 어긋났다.
_PATH_BODY = r"(?:[A-Za-z0-9_.~%\-/]|\{[^{}/\n]{0,40}\}|(?<=/):[A-Za-z_][A-Za-z0-9_]*)*"
_TITLE_REQ = re.compile(r"\b(GET|HEAD|POST|PUT|PATCH|DELETE)\s+(/%s)" % _PATH_BODY)
_TITLE_PATH = re.compile(r"(?<![\w./{}:-])(/(?=[A-Za-z_{:])%s)" % _PATH_BODY)
_URL = re.compile(r"https?://[^\s'\"\\<>`|;)]+")


def _title_path(raw: str) -> str:
    """문장 끝 마침표를 떼고 Express식 `:이름` 마디를 `{이름}` 자리표로 바꾼다."""
    path = raw.rstrip(".") or "/"
    return re.sub(r"(?<=/):([A-Za-z_][A-Za-z0-9_]*)", r"{\1}", path)


def requests_from_title(title: str) -> list[Request]:
    found = [Request(m.group(1), _title_path(m.group(2)), "title") for m in _TITLE_REQ.finditer(title)]
    rest = _TITLE_REQ.sub(" ", title)
    found += [Request(None, _title_path(m.group(1)), "title") for m in _TITLE_PATH.finditer(rest)]
    return found


# 질의(?)·조각(#)이 든 글은 경로 칸으로 받지 않는다(출력에 질의를 쓰지 않는다). 메서드와 경로를 다른 태그로 그린 칸은 태그
# 자리가 공백이 되므로 사이 공백은 여러 개여도 받는다.
_CELL_REQ = re.compile(r"(%s)\s+(/[^\s?#]*)" % "|".join(METHODS))


def request_from_cell(text: str | None, origin: str) -> list[Request]:
    """보고서 후보 항목의 요청 칸 하나(`GET /path`)다. 모양이 다르거나 질의·조각이 있으면 없는 것으로 본다(추측하지 않는다)."""
    m = _CELL_REQ.fullmatch(text or "")
    return [Request(m.group(1), m.group(2), origin)] if m else []


def _curl_method(segment: str) -> str:
    m = re.search(r"(?:-X|--request)\s*['\"]?([A-Za-z]+)", segment)
    if m and m.group(1).upper() in METHODS:
        return m.group(1).upper()
    if re.search(r"(?:^|\s)(?:-I|--head)(?:\s|$)", segment):
        return "HEAD"
    if re.search(r"(?:^|\s)(?:-d|--data(?:-raw|-binary|-urlencode)?|--json|-F|--form)(?:\s|=)", segment):
        return "POST"
    return "GET"


def requests_from_command(command: str, origin: str) -> list[Request]:
    out: list[Request] = []
    parts = re.split(r"(?=\bcurl\s)", command)
    for part in parts:
        is_curl = part.startswith("curl")
        method = _curl_method(part) if is_curl else None
        for m in re.finditer(r"requests\.(get|post|put|patch|delete|head)\(\s*f?['\"](https?://[^'\"]+)", part):
            out.append(Request(m.group(1).upper(), urlsplit(m.group(2)).path or "/", origin))
        for url in _URL.findall(part):
            if any(r.path == (urlsplit(url).path or "/") and r.origin == origin for r in out):
                continue
            out.append(Request(method, urlsplit(url).path or "/", origin))
    return out


@dataclass(frozen=True)
class Sent:
    """근거 호출이 보내 응답(상태 코드 1 이상)을 받은 요청 하나. path None = 경로를 기록하지 못한 관찰(보호 값 든 경로 등)."""
    method: str | None
    path: str | None


# 주장·근거 맞춤 결과(후보 행의 claim_check):
# supported = 제목·주장 칸 요청을 근거가 보냄 · observed = 원본 관찰 칸(프로그램이 근거에서 고른 요청) ·
# claim_not_sent = 제목·주장 칸 요청을 근거가 보낸 적 없음(증거 부족) · unchecked = 반박할 수 없음(근거 경로 모름·잘린 호출·
# 명령 글 어림·후보 목록 입력)
CLAIM_CHECKS = ("supported", "observed", "claim_not_sent", "unchecked")


@dataclass
class Candidate:
    ref: str
    type_text: str
    types: tuple[str, ...]
    verdict: str
    title: str
    requests: list[Request] = field(default_factory=list)
    call_ref: str | None = None
    statuses: Counter = field(default_factory=Counter)
    responses: int = 0
    claim_check: str = "unchecked"


def evidence_calls(main: dict) -> list[dict]:
    """근거 호출 = 주 호출 + 관련 호출의 신뢰 호출 기록. 주장 맞춤(evidence_sent)과 응답 수가 같은 범위를 본다 — 관련 호출의
    응답으로 주장을 맞춰 놓고 응답 수는 주 호출만 세면 실제 응답이 있는 후보가 응답 없음으로 빠진다."""
    calls = [(main.get("trusted") or {}).get("call")]
    calls += [(r.get("trusted") or {}).get("call") for r in main.get("related_calls") or [] if isinstance(r, dict)]
    return [call for call in calls if isinstance(call, dict)]


def evidence_sent(main: dict) -> list[Sent] | None:
    """주 근거 호출과 관련 호출이 응답을 받은 요청. 관찰이 잘린 호출(시도 수 > 관찰 수)이 하나라도 있으면 None(반박할 수 없음)."""
    out: list[Sent] = []
    for call in evidence_calls(main):
        observations = [o for o in call.get("observations") or [] if isinstance(o, dict)]
        counts = call.get("counts") if isinstance(call.get("counts"), dict) else {}
        if isinstance(counts.get("attempts"), int) and counts["attempts"] > len(observations):
            return None
        for o in observations:
            if not (isinstance(o.get("status_code"), int) and o["status_code"] > 0):
                continue
            path = o.get("request_path") if isinstance(o.get("request_path"), str) and o["request_path"].startswith("/") else None
            target = o.get("request_target")
            if path is None and isinstance(target, str) and target.startswith("/"):
                path = re.split(r"[?#]", target, maxsplit=1)[0]  # 질의 있는 요청은 request_path 없이 대상만 남는다
            out.append(Sent(o["method"] if isinstance(o.get("method"), str) else None, path))
    return out


def _sent_status(req: Request, sent: list[Sent]) -> str:
    """sent | unknown | not_sent. 메서드는 같아야 한다(모르는 쪽은 맞는 것으로 본다). 경로는 요청 경로를 틀로 본다."""
    def method_ok(s: Sent) -> bool:
        return req.method is None or s.method is None or s.method == req.method
    template = unquote(req.path)
    if any(s.path is not None and method_ok(s) and path_matches(template, s.path) for s in sent):
        return "sent"
    if any(s.path is None and method_ok(s) for s in sent):
        return "unknown"
    return "not_sent"


def choose_requests(title: list[Request], claimed: list[Request], original: list[Request],
                    sent: list[Sent] | None) -> tuple[list[Request], str]:
    """채점에 쓸 후보 요청과 claim_check. 제목 → 주장 칸 가운데 근거가 보낸 요청을 먼저 쓰고, 근거 경로를 몰라 반박할 수 없는
    요청이 그다음이다. 둘 다 없으면 주장이 근거와 어긋난 것이라 원본 관찰 칸으로 넘어가지 않는다.

    제목에 메서드 없이 적힌 경로는 주장으로 보지 않는다: 응답에 보인 서버 파일 경로("/app/reports/")나 화면 경로처럼 요청이 아닌
    경로를 함께 적는 일이 많다. 근거가 그 경로를 보냈으면 쓰고, 아니면 없는 것으로 보고 다음 출처로 간다."""
    claims = [source for source in (title, claimed) if source]
    if sent is None:
        return (claims[0] if claims else original), "unchecked"
    for want, label in (("sent", "supported"), ("unknown", "unchecked")):
        for source in claims:
            picked = [r for r in source if _sent_status(r, sent) == want]
            if picked:
                return picked, label
    firm = [source for source in ([r for r in title if r.method], claimed) if source]
    if firm:
        return firm[0], "claim_not_sent"
    return original, ("observed" if original else "unchecked")


def _cell(article: str, label: str) -> str | None:
    m = re.search(r"<(?:th|dt)[^>]*>%s</(?:th|dt)>\s*<(td|dd)[^>]*>(.*?)</\1>" % re.escape(label), article, re.S)
    return html.unescape(re.sub(r"<[^>]+>", " ", m.group(2))).strip() if m else None


def _evidence_blocks(article: str) -> list[dict]:
    out = []
    for _, body in re.findall(r"<(pre|code)[^>]*>(.*?)</\1>", article, re.S):
        try:
            value = json.loads(html.unescape(re.sub(r"<[^>]+>", "", body)))
        except ValueError:
            continue
        if isinstance(value, dict) and ("command" in value or "trusted" in value):
            out.append(value)
    return out


# 보고서 후보 항목의 칸 이름이다(report/diagnostic.go 본문 틀과 같아야 한다).
CLAIMED_CELL, ORIGINAL_CELL = "후보 주장 요청", "원본 관찰 요청"


def candidates_from_report(text: str) -> list[Candidate]:
    out = []
    for article in re.findall(r"<article[^>]*>(.*?)</article>", text, re.S):
        head = re.search(r"<h[2-4][^>]*>(.*?)</h[2-4]>", article, re.S)
        heading = html.unescape(re.sub(r"<[^>]+>", "", head.group(1))).strip() if head else ""
        m = re.match(r"(candidate-\d+)\s*·\s*(.*)", heading)
        if not m:
            continue
        type_text = _cell(article, "유형") or ""
        c = Candidate(ref=m.group(1), type_text=type_text, types=normalize_types(type_text),
                      verdict=_cell(article, "현재 판정") or "", title=m.group(2))
        # 후보가 가리킨 요청 하나를 먼저 쓴다: 제목 → 후보 주장 칸 → 후속 검토가 쓰는 저장 원본 관찰 하나. 근거 호출의 요청 전부는
        # 쓰지 않는다 — 곁다리 요청으로 정답·사람 판정과 맞는다(2026-12-07 사용자 결정). 셋 다 없는 옛 보고서만 명령 글로 어림한다.
        # 제목·주장 칸 요청은 근거 호출이 실제로 보낸 것만 쓴다(2026-12-10, choose_requests).
        blocks = _evidence_blocks(article)
        main = blocks[0] if blocks else {}
        c.requests, c.claim_check = choose_requests(
            requests_from_title(c.title), request_from_cell(_cell(article, CLAIMED_CELL), "claimed"),
            request_from_cell(_cell(article, ORIGINAL_CELL), "original"), evidence_sent(main))
        call = ((main.get("trusted") or {}).get("call") or {})
        c.call_ref = call.get("call_ref") if isinstance(call.get("call_ref"), str) else None
        for evidence_call in evidence_calls(main):
            for obs in evidence_call.get("observations") or []:
                if isinstance(obs, dict) and isinstance(obs.get("status_code"), int) and obs["status_code"] > 0:
                    c.statuses[obs["status_code"]] += 1
                    c.responses += 1
        if not c.requests and isinstance(main.get("command"), str):
            c.requests = requests_from_command(main["command"], "evidence")
        if not c.requests:
            for related in main.get("related_calls") or []:
                if isinstance(related, dict) and isinstance(related.get("command"), str):
                    c.requests += requests_from_command(related["command"], "related")
        out.append(c)
    return out


CANDIDATES_FORMAT = "abc2lab.eval-candidates/v1"


def candidates_from_json(body: dict) -> list[Candidate]:
    """보고서가 아닌 후보 목록(원본 엔진 발견을 b_candidates.py가 바꾼 것). 유형 정규화는 보고서 후보와 같은 규칙이다."""
    if not isinstance(body, dict) or body.get("format") != CANDIDATES_FORMAT or not isinstance(body.get("candidates"), list):
        raise ValueError("candidates_format")
    out = []
    for raw in body["candidates"]:
        type_text, title = str(raw["type_text"]), str(raw["title"])
        c = Candidate(ref=str(raw["ref"]), type_text=type_text, types=normalize_types(type_text),
                      verdict=str(raw.get("verdict") or ""), title=title)
        c.requests = [Request(r["method"], str(r["path"]), str(r["origin"])) for r in raw["requests"]]
        c.statuses = Counter({int(code): int(count) for code, count in raw["statuses"].items()})
        c.responses = int(raw["responses"])
        out.append(c)
    return out


# ---- 사람 판정 --------------------------------------------------------------------------------------------

@dataclass(frozen=True)
class Judgment:
    id: str
    kinds: tuple[str, ...]
    endpoints: tuple[Request, ...]  # method None = 메서드 무관
    verdict: str
    category: str
    gt_item: str | None
    note: str


class JudgmentError(ValueError):
    """판정 파일 형식 오류. 메시지에 판정 내용을 넣지 않는다."""


def _slug(name: str) -> str:
    return re.sub(r"[^a-z0-9]", "", name.lower())


def load_judgments(path: Path, target: gt.TargetGroundTruth) -> tuple[Judgment, ...]:
    try:
        body = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as exc:
        raise JudgmentError("judgments_unreadable") from exc
    if not isinstance(body, dict) or body.get("format") != JUDGMENTS_FORMAT or not isinstance(body.get("judgments"), list):
        raise JudgmentError("judgments_format")
    # 다른 대상의 판정 파일을 넘기면 끝점·유형이 겹치는 후보에 조용히 재사용돼 정밀도가 바뀐다(#1134 리뷰). 판정 파일의 대상 이름은
    # GT 대상 이름(예: "OWASP crAPI v1.1.6")에 영숫자만 남겨 소문자로 맞춘 모양으로 들어 있어야 한다.
    if not isinstance(body.get("target"), str) or not _slug(body["target"]) or _slug(body["target"]) not in _slug(target.target):
        raise JudgmentError("judgments_target")
    keys = {i.key for i in target.items}
    kinds_known = {name for _, name in TYPE_RULES}
    out, seen = [], set()
    for raw in body["judgments"]:
        if not isinstance(raw, dict) or not isinstance(raw.get("id"), str) or raw["id"] in seen:
            raise JudgmentError("judgment_id")
        seen.add(raw["id"])
        kinds = raw.get("kinds")
        if not isinstance(kinds, list) or not kinds or any(k not in kinds_known for k in kinds):
            raise JudgmentError("judgment_kinds")
        endpoints = []
        for ep in raw.get("endpoints") or []:
            if not isinstance(ep, dict) or not isinstance(ep.get("path"), str) or not ep["path"].startswith("/"):
                raise JudgmentError("judgment_endpoint")
            method = ep.get("method")
            if method is not None and method not in METHODS:
                raise JudgmentError("judgment_endpoint")
            endpoints.append(Request(method, ep["path"], "judgment"))
        if not endpoints:
            raise JudgmentError("judgment_endpoint")
        if raw.get("verdict") not in VERDICTS or raw.get("category") not in CATEGORIES:
            raise JudgmentError("judgment_verdict")
        item = raw.get("gt_item")
        if (raw["category"] == "gt_duplicate") != isinstance(item, str) or (item is not None and item not in keys):
            raise JudgmentError("judgment_gt_item")
        out.append(Judgment(raw["id"], tuple(kinds), tuple(endpoints), raw["verdict"], raw["category"], item,
                            raw.get("note") if isinstance(raw.get("note"), str) else ""))
    return tuple(out)


def _endpoint_matches(ep: Request, req: Request) -> bool:
    method_ok = ep.method is None or req.method is None or req.method == ep.method or (req.method == "HEAD" and ep.method == "GET")
    return method_ok and path_matches(ep.path, req.path)


def find_judgment(judgments: tuple[Judgment, ...], types: tuple[str, ...],
                  requests: list[Request]) -> tuple[str, Judgment | None]:
    """reused | needs_judgment | conflict. 맞는 판정끼리 판정·갈래·정답 항목이 같으면 첫 판정을 쓴다."""
    hits = [j for j in judgments if set(j.kinds) & set(types)
            and any(_endpoint_matches(ep, req) for ep in j.endpoints for req in requests)]
    if not hits:
        return "needs_judgment", None
    if len({(j.verdict, j.category, j.gt_item) for j in hits}) > 1:
        return "conflict", None
    return "reused", hits[0]


# ---- 맞추기 ------------------------------------------------------------------------------------------------

def _placeholders(template: str) -> int:
    return 10_000 if template == "*" else len(re.findall(r"\{[^{}]+\}|\*", template))


def match_item(item: gt.TargetItem, types: tuple[str, ...], requests: list[Request],
               all_templates: tuple[str, ...] = ()) -> str | None:
    """full | partial_type | partial_method | None

    더 구체적인 정답 경로(자리표 마디가 적은 것)가 같은 요청 경로와 맞으면 덜 구체적인 경로로는 맞추지 않는다.
    예: `/users/v1/_debug`는 `/users/v1/{username}`이 아니라 `/users/v1/_debug` 항목에만 맞는다(라우터와 같은 순서)."""
    best = None
    type_ok = bool(set(types) & set(item.vuln_types))
    for req in requests:
        for ep in item.endpoints:
            if not path_matches(ep.path, req.path):
                continue
            if any(_placeholders(t) < _placeholders(ep.path) and path_matches(t, req.path) for t in all_templates):
                continue
            method_ok = req.method is None or req.method == ep.method or (req.method == "HEAD" and ep.method == "GET")
            if type_ok and method_ok:
                return "full"
            kind = "partial_method" if type_ok else ("partial_type" if method_ok else None)
            if kind and best is None:
                best = kind
    return best


def compare(target: gt.TargetGroundTruth, candidates: list[Candidate], confirmed: list[dict],
            e3_reads: dict[str, Request], mask: frozenset[str], judgments: tuple[Judgment, ...] = ()) -> dict:
    templates = tuple(sorted({ep.path for i in target.items for ep in i.endpoints}))
    rows = []
    for c in candidates:
        matches, unverified = {}, {}
        for item in target.items:
            kind = match_item(item, c.types, c.requests, templates)
            if kind:
                matches[item.key] = kind
        # 요청을 못 뽑았거나 근거 호출이 응답을 하나도 못 받았거나 주장한 요청을 근거가 보낸 적이 없는 후보는 일치 분류보다 먼저
        # 증거 부족으로 둔다. 제목·경로가 정답과 맞아도 탐지로 세지 않는다(미실행을 탐지로 세지 않음, #1130 리뷰·B1). 맞았을
        # 항목은 사람이 보도록 따로만 남긴다.
        reason = ("no_request" if not c.requests else "no_response" if c.responses == 0
                  else "claim_not_sent" if c.claim_check == "claim_not_sent" else None)
        if reason:
            bucket, unverified, matches = "insufficient", matches, {}
        elif any(k == "full" for k in matches.values()):
            bucket = "gt_match"
        elif matches:
            bucket = "gt_partial"
        else:
            bucket = "outside_gt"
        # 사람 판정은 정답 밖·부분 일치 후보에 다시 쓴다. 정답 일치는 판정이 필요 없다. 판정이 없는 부분 일치는 정답 밖의
        # '판정 필요'와 갈라 '부분 일치(판정 전)'으로 둔다.
        status, judgment = {"gt_match": ("not_needed", None), "insufficient": ("insufficient", None)}.get(bucket, (None, None))
        if status is None:
            status, judgment = find_judgment(judgments, c.types, c.requests)
            if bucket == "gt_partial" and judgment is None:
                status = "partial_unjudged"
        rows.append({"candidate": c.ref, "type_text": c.type_text, "types": list(c.types), "verdict": c.verdict,
                     "requests": sorted({f"{r.method or '?'} {path_shape(r.path, mask)}" for r in c.requests}),
                     "request_origin": sorted({r.origin for r in c.requests}), "claim_check": c.claim_check,
                     "statuses": dict(sorted(c.statuses.items())), "call_ref": c.call_ref,
                     "bucket": bucket, "insufficient_reason": reason, "matches": matches, "unverified_matches": unverified,
                     "judgment_status": status,
                     "judgment": {"id": judgment.id, "verdict": judgment.verdict, "category": judgment.category,
                                  "gt_item": judgment.gt_item, "note": judgment.note} if judgment else None})
    conf_rows = []
    for v in confirmed:
        read = e3_reads.get(v["resource_type"])
        matches = {}
        if read:
            for item in target.items:
                kind = match_item(item, ("idor",), [read], templates)
                if kind:
                    matches[item.key] = kind
        conf_rows.append({"resource_type": v["resource_type"], "oracle_value": v["oracle_value"],
                          "record_status": v["record_status"],
                          "read": f"{read.method} {read.path}" if read else None,
                          "matches": matches,
                          "gt_mismatch": v["oracle_value"] == "confirmed" and "full" not in matches.values()})

    def detected(rows_, key_field="matches"):
        full = {k for r in rows_ for k, kind in r[key_field].items() if kind == "full"}
        partial = {k for r in rows_ for k, kind in r[key_field].items() if kind != "full"} - full
        return full, partial

    keys_all = [i.key for i in target.items]
    keys_app = [i.key for i in target.applicable()]
    cand_full, cand_partial = detected(rows)
    # 사람이 진짜로 본 정답지 항목 중복은 그 항목 탐지로 센다(규칙 1). 이미 맞춘 항목이면 집합이라 더해지지 않는다.
    judged_items = {r["judgment"]["gt_item"] for r in rows
                    if r["judgment"] and r["judgment"]["verdict"] == "true" and r["judgment"]["gt_item"]}
    cand_full |= judged_items
    cand_partial -= cand_full
    conf_full, conf_partial = detected([r for r in conf_rows if r["oracle_value"] == "confirmed"])

    def rate(found: set[str], denominator: list[str]) -> dict:
        hit = [k for k in denominator if k in found]
        return {"detected": len(hit), "total": len(denominator), "keys": hit}

    return {
        "format": FORMAT, "target": target.target, "pin": target.pin.get("commit"),
        "gt": {"total": len(keys_all), "applicable": len(keys_app), "out_of_scope": len(keys_all) - len(keys_app)},
        "confirmed": {"all": rate(conf_full, keys_all), "applicable": rate(conf_full, keys_app),
                      "partial_only": sorted(conf_partial), "rows": conf_rows,
                      "gt_mismatch": [r for r in conf_rows if r["gt_mismatch"]],
                      "multi_match": multi_match([r for r in conf_rows if r["oracle_value"] == "confirmed"], keys_app)},
        "candidates": {"count": len(rows), "buckets": dict(Counter(r["bucket"] for r in rows)),
                       "all": rate(cand_full, keys_all), "applicable": rate(cand_full, keys_app),
                       "partial_only": sorted(cand_partial),
                       "judged_gt_items": sorted(judged_items & set(keys_all)),
                       "multi_match": multi_match(rows, keys_app, judged_items),
                       "precision": precision(rows),
                       "rows": rows},
    }


def multi_match(rows: list[dict], keys_app: list[str], judged: set[str] = frozenset()) -> dict:
    """한 행(후보·확정)이 정답 항목 둘 이상과 full로 맞은 건수(2026-12-12 감독 D-66). 채점 규칙은 그대로 두고, 같은 요청 모양·유형을
    여러 항목이 나눈 정답지에서 크레딧이 얼마나 후하게 잡혔는지 표 각주로 보이려고 낸다.
    `only_via_multi`는 그런 행으로만 맞은 항목이다(다른 행이 하나만 맞혔거나 사람 판정이 진짜로 그 항목을 가리켰으면 빠진다)."""
    multi = [r for r in rows if sum(1 for kind in r["matches"].values() if kind == "full") >= 2]
    items = {k for r in multi for k, kind in r["matches"].items() if kind == "full"}
    multi_ids = {id(r) for r in multi}
    single = {k for r in rows if id(r) not in multi_ids for k, kind in r["matches"].items() if kind == "full"} | set(judged)
    only = items - single
    return {"rows": len(multi), "items": sorted(items), "only_via_multi": sorted(only),
            "only_via_multi_applicable": [k for k in keys_app if k in only]}


def precision(rows: list[dict]) -> dict:
    """구체 취약점·일반 설정 문제 정밀도와 분모에서 뺀 후보 수."""
    def judged(category: str, verdict: str) -> int:
        return sum(1 for r in rows if r["judgment"] and r["judgment"]["category"] == category and r["judgment"]["verdict"] == verdict)
    status = Counter(r["judgment_status"] for r in rows)
    concrete_true = status["not_needed"] + judged("concrete", "true") + judged("gt_duplicate", "true")
    concrete_fp = judged("concrete", "false_positive") + judged("gt_duplicate", "false_positive")
    return {
        "concrete": {"true": concrete_true, "false_positive": concrete_fp, "gt_match": status["not_needed"]},
        "general_config": {"true": judged("general_config", "true"), "false_positive": judged("general_config", "false_positive")},
        "info": sum(1 for r in rows if r["judgment"] and r["judgment"]["verdict"] == "info"),
        "needs_judgment": status["needs_judgment"] + status["conflict"],
        "partial_unjudged": status["partial_unjudged"], "insufficient": status["insufficient"],
    }


def combine(results: list[dict]) -> dict:
    """대상별 결과를 합친 정밀도(구체·일반 설정)와 분모 밖 건수."""
    total = {"concrete": Counter(), "general_config": Counter(), "info": 0, "needs_judgment": 0, "partial_unjudged": 0, "insufficient": 0}
    for r in results:
        p = r["candidates"]["precision"]
        total["concrete"].update(p["concrete"])
        total["general_config"].update(p["general_config"])
        for k in ("info", "needs_judgment", "partial_unjudged", "insufficient"):
            total[k] += p[k]
    total["concrete"] = {k: total["concrete"][k] for k in ("true", "false_positive", "gt_match")}
    total["general_config"] = {k: total["general_config"][k] for k in ("true", "false_positive")}
    return total


def ratio(true: int, false_positive: int) -> str:
    n = true + false_positive
    return f"{true}/{n} ({round(100 * true / n)}%)" if n else "-"


def markdown(result: dict, items: tuple[gt.TargetItem, ...]) -> str:
    name = {i.key: i.name for i in items}
    c, k = result["confirmed"], result["candidates"]
    p = k["precision"]
    lines = [f"### {result['target']} (정답 {result['gt']['total']}개, 적용 {result['gt']['applicable']} · 적용 밖 {result['gt']['out_of_scope']})", ""]
    if c["gt_mismatch"]:
        lines += [f"> **⚠ 정답과 맞지 않는 확정 {len(c['gt_mismatch'])}건**: " +
                  ", ".join(f"{r['resource_type']}({r['read']})" for r in c["gt_mismatch"]), ""]
    lines += ["| | 전체 기준 | 적용 기준 |", "|---|---|---|",
              f"| 확정(E③) | {c['all']['detected']}/{c['all']['total']} | {c['applicable']['detected']}/{c['applicable']['total']} |",
              f"| 후보 | {k['all']['detected']}/{k['all']['total']} | {k['applicable']['detected']}/{k['applicable']['total']} |", ""]
    if k["partial_only"]:
        lines += ["- 후보 부분 일치만 있는 정답: " + ", ".join(f"`{x}`" for x in k["partial_only"])]
    lines += [f"- 후보 {k['count']}건: " + ", ".join(f"{b} {n}" for b, n in sorted(k["buckets"].items())),
              f"- 후보 정밀도: 구체 취약점 {ratio(p['concrete']['true'], p['concrete']['false_positive'])}"
              f"(정답 일치 {p['concrete']['gt_match']} 포함) · 일반 설정 {ratio(p['general_config']['true'], p['general_config']['false_positive'])}"
              f" · 분모 밖: 정보 {p['info']}, 판정 필요 {p['needs_judgment']}, 부분 일치(판정 전) {p['partial_unjudged']}, 증거 부족 {p['insufficient']}"]
    if k["judged_gt_items"]:
        lines += ["- 사람 판정으로 탐지에 더한 정답: " + ", ".join(f"`{x}`" for x in k["judged_gt_items"])]
    for label, by, m in (("후보", "후보로만", k["multi_match"]), ("확정", "확정으로만", c["multi_match"])):
        lines += [f"- {label} 하나가 정답 2개 이상을 맞힘: {label} {m['rows']}건 · 맞힌 정답 {len(m['items'])}개"
                  f"(그런 {by} 맞은 정답 {len(m['only_via_multi'])}개, 적용 {len(m['only_via_multi_applicable'])}개)"]
    lines += [""]
    lines += ["| 확정 자원 | 판정 | 조회 요청 | 정답 |", "|---|---|---|---|"]
    for r in c["rows"]:
        lines.append(f"| {r['resource_type']} | {r['oracle_value']}·{r['record_status']} | `{r['read']}` | "
                     + (", ".join(f"`{x}` {kind}" for x, kind in r["matches"].items()) or "없음") + " |")
    lines += ["", "| 정답 항목 | 적용 | 확정 | 후보 |", "|---|---|---|---|"]
    for item in items:
        conf = "○" if item.key in c["all"]["keys"] else ("△" if item.key in c["partial_only"] else "")
        hits = [r["candidate"] for r in k["rows"] if r["matches"].get(item.key) == "full"]
        hits += [r["candidate"] + "(판정)" for r in k["rows"] if r["judgment"] and r["judgment"]["gt_item"] == item.key
                 and r["judgment"]["verdict"] == "true"]
        part = [r["candidate"] for r in k["rows"] if r["matches"].get(item.key, "full") != "full"]
        cand = ", ".join(hits) + ((" / 부분 " + ", ".join(part)) if part else "")
        lines.append(f"| `{item.key}` {name[item.key]} | {'○' if item.applicable else '✗ ' + (item.out_of_scope_reason or '')} | {conf} | {cand} |")
    verdict_name = {"true": "진짜", "false_positive": "오탐", "info": "정보"}
    status_name = {"not_needed": "-", "partial_unjudged": "부분 일치(판정 전)", "insufficient": "-",
                   "needs_judgment": "**판정 필요**", "conflict": "**판정 필요(판정 충돌)**"}
    lines += ["", "| 후보 | 분류 | 유형(원문 → 정규화) | 요청 모양 | 응답 상태 | 근거 call | 사람 판정 |", "|---|---|---|---|---|---|---|"]
    for r in k["rows"]:
        bucket = r["bucket"] + (f" ({r['insufficient_reason']})" if r.get("insufficient_reason") else "")
        lines.append(f"| {r['candidate']} | {bucket} | {r['type_text']} → {','.join(r['types']) or '-'} | "
                     f"{'<br>'.join('`' + x + '`' for x in r['requests'][:4])}{' …' if len(r['requests']) > 4 else ''} | "
                     f"{', '.join(f'{s}×{n}' for s, n in r['statuses'].items()) or '-'} | `{r['call_ref'] or '-'}` | "
                     + (f"{verdict_name[r['judgment']['verdict']]}(`{r['judgment']['id']}`)" if r["judgment"] else status_name[r["judgment_status"]])
                     + " |")
    return "\n".join(lines) + "\n"


def _parse_e3_read(values: list[str]) -> dict[str, Request]:
    out = {}
    for value in values:
        m = re.fullmatch(r"([A-Za-z0-9_.-]+)=([A-Z]+):(/\S*)", value)
        if not m or m.group(2) not in METHODS:
            raise SystemExit("e3_read_invalid")
        out[m.group(1)] = Request(m.group(2), m.group(3), "e3_declaration")
    return out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--gt", type=Path)
    ap.add_argument("--report", type=Path)
    ap.add_argument("--candidates-json", type=Path, help="보고서 대신 후보 목록(b_candidates.py 출력)")
    ap.add_argument("--judgments", type=Path, help="사람 판정 파일(evaluation-gt/<대상>/judgments.json)")
    ap.add_argument("--combine", nargs="+", type=Path, help="대상별 --json 결과를 합친 정밀도만 출력")
    ap.add_argument("--verdicts", type=Path)
    ap.add_argument("--e3-read", action="append", default=[])
    ap.add_argument("--mask", action="append", default=[], help="출력 경로에서 가릴 마디(계정 이름표 등)")
    ap.add_argument("--json", type=Path)
    ap.add_argument("--markdown", action="store_true")
    args = ap.parse_args(argv)
    if args.combine:
        total = combine([json.loads(p.read_text(encoding="utf-8")) for p in args.combine])
        sys.stdout.write(json.dumps(total, ensure_ascii=False) + "\n")
        return 0
    if not args.gt or bool(args.report) == bool(args.candidates_json):
        ap.error("--gt and exactly one of --report / --candidates-json are required")
    target = gt.load_target(args.gt)
    judgments = load_judgments(args.judgments, target) if args.judgments else ()
    if args.report:
        candidates = candidates_from_report(args.report.read_text(encoding="utf-8"))
    else:
        candidates = candidates_from_json(json.loads(args.candidates_json.read_text(encoding="utf-8")))
    confirmed = []
    if args.verdicts:
        body = json.loads(args.verdicts.read_text(encoding="utf-8"))
        body = body.get("body", body) if isinstance(body, dict) else {}
        for v in body.get("items") or []:
            if isinstance(v, dict) and isinstance(v.get("resource_type"), str):
                confirmed.append({"resource_type": v["resource_type"], "oracle_value": v.get("oracle_value"),
                                  "record_status": v.get("record_status")})
    result = compare(target, candidates, confirmed, _parse_e3_read(args.e3_read), frozenset(args.mask), judgments)
    if args.json:
        args.json.write_text(json.dumps(result, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    if args.markdown:
        sys.stdout.write(markdown(result, target.items))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

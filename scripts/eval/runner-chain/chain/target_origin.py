#!/usr/bin/env python3
"""대상 origin 비교: 계획(ui-plan.<대상>.json)의 target_url과 제품 등록 목록의 origin을 스킴·호스트·포트로 정확히 맞춘다.

호스트 부분 문자열로 고르면 이름이 비슷한 다른 대상(예: vampi.test와 vampi.test-old)이나 같은 호스트의 다른 포트·스킴 대상을
이 회차 대상으로 받아들인다(#1318 리뷰). 기본 포트는 생략과 같게 본다(https 443, http 80). 경로·질의는 보지 않는다.
http·https가 아니거나 호스트가 없거나 사용자 정보가 든 URL은 비교하지 않는다(None)."""
import urllib.parse

DEFAULT_PORTS = {"http": 80, "https": 443}


def origin_key(url):
    """(스킴, 소문자 호스트, 포트) 또는 None."""
    try:
        parts = urllib.parse.urlsplit(str(url or ""))
        port = parts.port
    except ValueError:
        return None
    scheme = parts.scheme.lower()
    if scheme not in DEFAULT_PORTS or not parts.hostname or parts.username is not None or parts.password is not None:
        return None
    return scheme, parts.hostname, DEFAULT_PORTS[scheme] if port is None else port  # hostname은 urlsplit이 이미 소문자로 줌


def origin_text(url):
    """비교에 쓰는 꼴 그대로의 글(기록용). 못 읽으면 None."""
    key = origin_key(url)
    return None if key is None else f"{key[0]}://{key[1]}:{key[2]}"


def matching_targets(targets, expected_url):
    """등록 목록에서 origin이 expected_url과 정확히 같은 대상들. expected_url을 못 읽으면 빈 목록."""
    want = origin_key(expected_url)
    if want is None:
        return []
    return [t for t in targets or [] if isinstance(t, dict) and origin_key(t.get("origin")) == want]

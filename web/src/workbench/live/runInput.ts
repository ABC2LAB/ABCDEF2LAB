"use client";

// 서버 점검 목록 줄에는 대상 주소 · 진단 모드가 없다(product-run-list 계약 — 목록은 Job 의 최소 칸만). 같은 이름 · 같은 대상의
// 점검을 구분하려면(사용자 11/24: 끝난 점검 두 개가 둘 다 'ABC2LAB'이라 뭐가 뭔지 모름) 그 점검 상태를 한 번 읽어 입력의 주소 ·
// 진단 모드를 붙인다. 입력은 점검이 만들어진 뒤 바뀌지 않아 주체 · 점검별로 한 번만 읽는다. 못 읽으면 null — 줄은 숨기지 않고
// 목록 값만으로 보인다.

import { useEffect, useState } from "react";

import { readURLStatus, type URLDiagnosisJob } from "@/lib/diagnosis/diagnosis-url";

import { urlHost } from "./urlMap";

export type RunInput = { host: string; mode: string };

/** 진단 모드 글. 탐색 흐름이 없는 점검은 설치 범위로 바로 진단한다 */
const MODE_TEXT: Readonly<Record<NonNullable<URLDiagnosisJob["input"]["workflow_mode"]> | "none", string>> = {
  ai_auto_v1: "AI 자동 승인",
  user_approval_v1: "확인하며 점검",
  none: "설치 범위",
};

export function runModeText(mode: URLDiagnosisJob["input"]["workflow_mode"]): string {
  return MODE_TEXT[mode ?? "none"];
}

const cache = new Map<string, RunInput>();
/** 캐시 세대. 비운 뒤에 끝난 읽기가 앞 세션의 값을 다시 넣지 않게 읽기를 시작한 세대와 견준다 */
let generation = 0;

/**
 * 읽어 둔 주소 · 진단 모드를 모두 버린다. 캐시는 파일 전체에 하나라 스스로는 비워지지 않는다 — 로그아웃 · 인증 끊김(401) 때
 * (live/auth 의 인증 끊김 알림)와 시험 사이(beforeEach)에 부른다. 2026-11-30 product-runs 시험이 앞 시험이 같은 id 로 남긴
 * 값('설치 범위')을 읽어 한 번 실패했다.
 */
export function clearRunInputCache(): void {
  generation++;
  cache.clear();
}

/** 점검 하나의 주소 · 진단 모드(그 점검 상태를 한 번 읽음). 읽기 전 · 못 읽음은 null */
export function useRunInput(id: string, owner: string | null): RunInput | null {
  const key = `${owner ?? ""}:${id}`;
  const [info, setInfo] = useState<RunInput | null>(() => cache.get(key) ?? null);
  useEffect(() => {
    const known = cache.get(key);
    if (known !== undefined || !owner) {
      setInfo(known ?? null);
      return;
    }
    let live = true;
    const started = generation;
    readURLStatus(id, owner)
      .then((j) => {
        // 읽는 사이 캐시를 비웠으면(로그아웃 · 인증 끊김) 앞 세션의 응답이다 — 넣지도 보이지도 않는다
        if (started !== generation) return;
        const got = { host: urlHost(j.input.target_url), mode: runModeText(j.input.workflow_mode) };
        cache.set(key, got);
        if (live) setInfo(got);
      })
      .catch(() => {
        // 주소 · 모드 없이 목록 값으로 보인다(상태는 목록 값 그대로). 다음에 다시 그릴 때 다시 읽는다
      });
    return () => {
      live = false;
    };
  }, [id, owner, key]);
  return info;
}

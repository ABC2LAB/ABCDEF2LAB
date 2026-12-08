#!/usr/bin/env python3
"""회차·빌드 시작 전 자원 검사(메모리·디스크). WSL이면 Windows 값(PowerShell)으로, 아니면 리눅스 값으로 같은 기준을 본다.
 - 메모리: WSL = Windows 커밋 여유(Win32_OperatingSystem FreeVirtualMemory) ≥ MIN_COMMIT_GB(기본 4) 그리고 WSL 안
           MemAvailable ≥ MIN_AVAIL_GB(기본 3) / 리눅스 = MemAvailable ≥ MIN_COMMIT_GB(기본 4)
 - 디스크: WSL = Windows 드라이브(JINDO_WIN_DRIVE, 기본 D) 여유 ≥ MIN_DISK_GB(기본 50) /
           리눅스 = Docker 데이터 폴더(docker info DockerRootDir, 못 읽으면 /var/lib/docker)의 df 여유 ≥ MIN_DISK_GB
 - 값을 못 읽으면 그 항목은 실패다(시작하지 않는다). 어느 방식으로 읽었는지 method 칸에 남긴다.
사용: resources.py [memory|disk|all]   출력: JSON 한 줄   종료: 0 통과 · 75 기준 미달 · 2 못 읽음"""
import json
import os
import shutil
import subprocess
import sys

what = sys.argv[1] if len(sys.argv) > 1 else "all"
MIN_COMMIT_GB = float(os.environ.get("MIN_COMMIT_GB", "4"))
MIN_AVAIL_GB = float(os.environ.get("MIN_AVAIL_GB", "3"))
MIN_DISK_GB = float(os.environ.get("MIN_DISK_GB") or os.environ.get("E3F_D_MIN") or "50")
# WSL 디스크(vhdx)가 있는 Windows 드라이브 글자 하나. 글자 하나가 아니면 PowerShell에 넘기지 않고 못 읽음으로 끝낸다.
DRIVE = os.environ.get("JINDO_WIN_DRIVE", "D")
if not (len(DRIVE) == 1 and DRIVE.isascii() and DRIVE.isalpha()):
    DRIVE = "missing"
POWERSHELL = os.environ.get("JINDO_POWERSHELL", "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe")


def is_wsl() -> bool:
    if os.environ.get("WSL_DISTRO_NAME"):
        return True
    try:
        return "microsoft" in open("/proc/version", encoding="utf-8").read().lower()
    except OSError:
        return False


def mem_available_gb():
    try:
        for line in open("/proc/meminfo", encoding="utf-8"):
            if line.startswith("MemAvailable:"):
                return round(int(line.split()[1]) / 1048576, 1)
    except OSError:
        pass
    return None


def powershell(command: str):
    try:
        # 바이트로 받는다: 한국어 Windows 오류 글(CP949)이 섞여도 해독 오류로 죽지 않고 '못 읽음'으로 끝나게
        done = subprocess.run([POWERSHELL, "-NoProfile", "-Command", command], capture_output=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return None
    value = done.stdout.decode("utf-8", errors="replace").strip().replace("\r", "")
    return int(value) if value.isdigit() else None


def docker_root() -> str:
    try:
        done = subprocess.run(["docker", "info", "--format", "{{.DockerRootDir}}"], capture_output=True, text=True, timeout=30)
        if done.returncode == 0 and done.stdout.strip():
            return done.stdout.strip()
    except (OSError, subprocess.TimeoutExpired):
        pass
    return "/var/lib/docker"


wsl = is_wsl()
out = {"wsl": wsl, "ok": True}
unreadable = False
if what in ("memory", "all"):
    avail = mem_available_gb()
    if wsl:
        kb = powershell("(Get-CimInstance Win32_OperatingSystem).FreeVirtualMemory")
        commit = round(kb / 1048576, 1) if kb is not None else None
        mem = {"method": "wsl_powershell_commit+proc_meminfo", "windows_commit_free_gb": commit, "linux_available_gb": avail,
               "min_commit_gb": MIN_COMMIT_GB, "min_avail_gb": MIN_AVAIL_GB}
        if commit is None or avail is None:
            mem["state"] = "unreadable"
        else:
            mem["state"] = "ok" if commit >= MIN_COMMIT_GB and avail >= MIN_AVAIL_GB else "low"
    else:
        mem = {"method": "linux_proc_meminfo", "available_gb": avail, "min_gb": MIN_COMMIT_GB}
        mem["state"] = "unreadable" if avail is None else ("ok" if avail >= MIN_COMMIT_GB else "low")
    out["memory"] = mem
if what in ("disk", "all"):
    if wsl:
        # 드라이브가 없으면 Free가 비어 0 GB로 읽히므로(그러면 '모자람'으로 기다린다) 먼저 있는지 보고, 없으면 못 읽음으로 끝낸다
        size = None if DRIVE == "missing" else powershell(
            f"$d = Get-PSDrive {DRIVE} -ErrorAction SilentlyContinue; if ($d) {{ [math]::Floor($d.Free/1GB) }} else {{ 'missing' }}")
        disk = {"method": f"wsl_powershell_drive_{DRIVE}", "free_gb": size, "min_gb": MIN_DISK_GB}
    else:
        root = docker_root()
        try:
            free = round(shutil.disk_usage(root).free / 1073741824, 1)
        except OSError:
            free = None
        disk = {"method": "linux_df_docker_root", "path": root, "free_gb": free, "min_gb": MIN_DISK_GB}
    disk["state"] = "unreadable" if disk["free_gb"] is None else ("ok" if disk["free_gb"] >= MIN_DISK_GB else "low")
    out["disk"] = disk
states = [v["state"] for k, v in out.items() if isinstance(v, dict)]
unreadable = "unreadable" in states
out["ok"] = all(s == "ok" for s in states)
print(json.dumps(out, ensure_ascii=False))
sys.exit(0 if out["ok"] else (2 if unreadable else 75))

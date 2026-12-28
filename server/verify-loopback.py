#!/usr/bin/env python3
"""回环验收（verify.ps1 的跨平台等价实现）。

仅在系统临时目录新建 LitePlay-<uuid> 工作区，构建并启动真实进程，
验证仅回环监听、206 部分读取、重启后 ID 与进度恢复、样本哈希不变。
不访问用户片源，不修改系统配置。用法：python verify-loopback.py
"""
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request
import uuid

BASE = "http://127.0.0.1:8080"
SAMPLE = b"0123456789abcdef"


def get(path, headers=None):
    req = urllib.request.Request(BASE + path, headers=headers or {})
    return urllib.request.urlopen(req, timeout=5)


def wait_health(proc):
    for _ in range(100):
        if proc.poll() is not None:
            raise RuntimeError("进程提前退出，请检查端口和目录")
        try:
            with get("/health") as r:
                if json.load(r).get("media_available"):
                    return
        except Exception:
            pass
        time.sleep(0.15)
    raise RuntimeError("服务启动超时")


def check_loopback_only():
    if os.name == "nt":
        raw = subprocess.run(["netstat", "-ano", "-p", "tcp"], capture_output=True).stdout
        out = raw.decode("latin-1")  # 中文系统输出为 GBK，只需 ASCII 字段
        rows = [l.split() for l in out.splitlines() if "LISTENING" in l]
        addrs = [r[1] for r in rows if len(r) > 1 and r[1].endswith(":8080")]
    else:
        out = subprocess.run(["ss", "-ltnH", "sport = :8080"], capture_output=True, text=True).stdout
        addrs = [l.split()[3] for l in out.splitlines() if l.strip()]
    if len(addrs) != 1 or not addrs[0].startswith("127.0.0.1:"):
        raise RuntimeError(f"服务未按预期仅监听 127.0.0.1:8080: {addrs}")


def first_video():
    with get("/folders") as r:
        items = json.load(r)["items"]
    videos = [v for v in items if v["kind"] == "video"]
    if not videos:
        raise RuntimeError("没有找到模拟视频")
    return videos[0]["id"]


def main():
    work = os.path.join(tempfile.gettempdir(), "LitePlay-" + str(uuid.uuid4()))
    media, data = os.path.join(work, "media"), os.path.join(work, "data")
    os.makedirs(media)
    sample = os.path.join(media, "第 2 集.mkv")
    with open(sample, "wb") as f:
        f.write(SAMPLE)
    before = hashlib.sha256(SAMPLE).hexdigest()
    exe = os.path.join(work, "liteplay.exe" if os.name == "nt" else "liteplay")
    proc = None
    try:
        subprocess.run(["go", "build", "-trimpath", "-o", exe, "."], check=True,
                       cwd=os.path.dirname(os.path.abspath(__file__)))
        args = [exe, "-media", media, "-data", data]
        proc = subprocess.Popen(args, stdin=subprocess.DEVNULL,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        wait_health(proc)
        check_loopback_only()
        print("已确认仅在 127.0.0.1:8080 提供服务")

        vid = first_video()
        with get(f"/stream/{vid}", {"Range": "bytes=2-5"}) as r:
            body = r.read()
            if r.status != 206 or body != b"2345" or r.headers["Content-Range"] != "bytes 2-5/16":
                raise RuntimeError("部分读取失败")
        print("206 和指定范围的 4 个字节验证通过")

        payload = json.dumps({"position_ms": 1395000, "duration_ms": 3150000, "expected_revision": 0}).encode()
        req = urllib.request.Request(BASE + f"/progress/{vid}", data=payload, method="PUT",
                                     headers={"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=5) as r:
            saved = json.load(r)
        if saved["revision"] != 1 or saved["position_ms"] != 1395000:
            raise RuntimeError("保存失败")

        proc.kill()
        proc.wait()
        proc = subprocess.Popen(args, stdin=subprocess.DEVNULL,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        wait_health(proc)
        if first_video() != vid:
            raise RuntimeError("重启后 ID 变化")
        with get(f"/progress/{vid}") as r:
            record = json.load(r)
        if (record["position_ms"], record["duration_ms"], record["revision"]) != (1395000, 3150000, 1):
            raise RuntimeError("重启恢复失败")
        with open(sample, "rb") as f:
            if hashlib.sha256(f.read()).hexdigest() != before:
                raise RuntimeError("样本已改变")
        print("重启后 ID 未变，进度 1395000/3150000 ms，版本 1，源文件校验通过")
    finally:
        if proc is not None and proc.poll() is None:
            proc.kill()
            proc.wait()
        full = os.path.abspath(work)
        if (os.path.dirname(full) == os.path.abspath(tempfile.gettempdir())
                and re.fullmatch(r"LitePlay-[0-9a-f-]{36}", os.path.basename(full))):
            for attempt in range(8):
                try:
                    shutil.rmtree(full)
                    break
                except OSError:
                    if attempt == 7:
                        raise
                    time.sleep(0.3)


if __name__ == "__main__":
    sys.exit(main())
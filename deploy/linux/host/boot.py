"""Stable systemd entry point. Only authenticated releases may supply agent code."""
import base64
import gzip
import json
import os
import stat
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path("/opt/liteplay-host")
STATE = Path("/var/lib/liteplay-host")
LIMIT = 48 << 20


def save(path, obj):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False, mode="w") as f:
        json.dump(obj, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    fd = os.open(path.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def load(name):
    return json.loads((STATE / name).read_bytes())


def release(build):
    if type(build) != int or not 0 < build < 10**12:
        raise ValueError("build")
    return ROOT / "releases" / str(build)


def stage(data, minimum=0):
    if not 64 < len(data) <= LIMIT:
        raise ValueError("length")
    with tempfile.TemporaryDirectory(dir=ROOT) as tmp:
        sig, payload = Path(tmp)/"sig", Path(tmp)/"payload"
        sig.write_bytes(data[:64])
        payload.write_bytes(data[64:])
        subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-inkey", ROOT/"public.pem",
                        "-rawin", "-in", payload, "-sigfile", sig], check=True, timeout=30,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        with gzip.open(payload) as f:
            raw = f.read((96 << 20)+1)
        if len(raw) > 96 << 20:
            raise ValueError("size")
        pkg = json.loads(raw)
        build = pkg["build"]
        target = release(build)
        if pkg["schema"] != 1 or pkg["arch"] != "arm64" or build <= minimum:
            raise ValueError("version")
        binary = base64.b64decode(pkg["server"], validate=True)
        if binary[:6] != b"\x7fELF\x02\x01" or binary[18:20] != b"\xb7\x00":
            raise ValueError("architecture")
        out = Path(tmp)/"release"
        out.mkdir()
        out.chmod(0o755)
        for name in ("agent.py", "share.py"):
            compile(pkg[name], name, "exec")
            (out/name).write_bytes(pkg[name].encode())
        (out/"liteplay").write_bytes(binary)
        (out/"liteplay").chmod(0o755)
        (out/"signature").write_bytes(data[:64])
        if target.exists():
            if (target/"signature").read_bytes() != data[:64]:
                raise ValueError("conflict")
        else:
            out.rename(target)
    return build


def schedule(data=None):
    versions = load("versions.json")
    candidate = versions["previous"] if data is None else stage(data, versions["current"])
    if not candidate or not release(candidate).is_dir():
        raise ValueError("missing")
    save(STATE/"versions.json", dict(versions, trial=candidate))


def begin():
    versions = load("versions.json")
    # Remove the one-shot before loading any candidate code. A crash boots current.
    candidate = versions.pop("trial", None)
    if candidate:
        save(STATE/"versions.json", versions)
    return candidate or versions["current"]


def healthy(build):
    versions = load("versions.json")
    if versions["current"] != build:
        save(STATE/"versions.json", dict(current=build, previous=versions["current"]))


def main():
    os.umask(0o077)
    os.environ["PATH"] = "/usr/sbin:/usr/bin:/sbin:/bin"
    for directory in (ROOT, STATE, ROOT/"releases"):
        info = directory.lstat()
        if not stat.S_ISDIR(info.st_mode) or info.st_uid or info.st_mode & 0o022:
            sys.exit("Unsafe installation directory")
    build = begin()
    sys.modules["boot"] = sys.modules[__name__]
    sys.path.insert(0, str(release(build)))
    import agent
    agent.serve(build)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        sys.exit("LitePlay 启动未完成，稍后重试。错误类型 "+type(exc).__name__)

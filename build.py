"""Build the four active LitePlay packages, or just one target."""
import argparse
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
from tempfile import TemporaryDirectory

sys.dont_write_bytecode = True
from deploy.publish import PROJECT, RELEASES, checksum, pi_builds, publish

SCRIPTS = {
    "windows": "move_ui/build-portable.ps1",
    "android": "client/build-android.ps1",
    "player": "move_ui/build-portable.ps1",
}
DEFAULTS = ("windows", "android", "pi", "relay")


def linux_build(target, dest, number):
    go = shutil.which("go") or Path.home() / "tools/go1.26.12/go/bin/go.exe"
    pi = target == "pi"
    binary = dest / ("liteplay-arm64" if pi else "liteplay-relay")
    env = dict(os.environ, GOOS="linux", GOARCH="arm64" if pi else "amd64", CGO_ENABLED="0")
    subprocess.run([go, "-C", PROJECT / "server", "build", "-trimpath", "-ldflags=-s -w",
                    "-o", binary, "." if pi else "./cmd/liteplay-relay"], env=env, check=True)
    if pi:
        subprocess.run([sys.executable, "-B", PROJECT / "deploy/linux/build-appliance.py",
                        binary, str(number), "--existing-key"], check=True)
        return

    launcher = PROJECT / "deploy/relay/start-relay.py"
    sums = dest / "SHA256SUMS"
    sums.write_bytes("".join(f"{checksum(p)}  {p.name}\n" for p in (binary, launcher)).encode())
    archive = dest / "LitePlay-Relay-linux-x64.tar.gz"
    with tarfile.open(archive, "w:gz") as bundle:
        for path in (binary, launcher, sums):
            info = bundle.gettarinfo(str(path), arcname=path.name)
            info.mode = 0o755 if path == binary else 0o644
            info.uid = info.gid = 0
            info.uname = info.gname = "root"
            with path.open("rb") as stream:
                bundle.addfile(info, stream)
    publish(target, {archive.name: archive})


def main():
    parser = argparse.ArgumentParser(description="构建并更新 releases 下对应平台的产物")
    parser.add_argument("target", nargs="?", choices=["all", *DEFAULTS, "player"], default="all")
    parser.add_argument("--number", type=int, help="树莓派构建号，默认从本地最新发布号递增")
    args = parser.parse_args()
    targets = DEFAULTS if args.target == "all" else [args.target]
    number = args.number
    if "pi" in targets:
        last = max([2005, *pi_builds(RELEASES)])
        if number is None:
            number = last + 1
        if not last < number < 10**12:
            parser.error(f"树莓派构建号必须大于 {last} 且不超过 12 位")
    elif number is not None:
        parser.error("--number 仅适用于 pi 或 all")
    for target in targets:
        print(f"Building {target}...", flush=True)
        if target in SCRIPTS:
            subprocess.run(["pwsh", "-NoProfile", "-File", PROJECT / SCRIPTS[target]], check=True)
        else:
            with TemporaryDirectory() as tmp:
                linux_build(target, Path(tmp), number)


if __name__ == "__main__":
    main()

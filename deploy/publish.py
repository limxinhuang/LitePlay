"""Publish only known LitePlay artifacts. Unrelated files are never swept."""
import argparse
import hashlib
from pathlib import Path
import re
import shutil
from tempfile import TemporaryDirectory

PROJECT = Path(__file__).resolve().parents[1]
RELEASES = PROJECT / "releases"
# Each target owns only these filenames, even when multiple packages share a folder.
TARGETS = {
    "windows": ("Windows", r"LitePlay(?:Move)?\.exe|LitePlay-Player-x64\.zip"),
    "android": ("Android", r"LitePlay-\d+\.\d+\.\d+(?:-[\w.-]+)?-android\.apk"),
    "pi": ("RaspberryPi", r"install-liteplay\.sh|LitePlay-(\d+)\.lpu"),
    "launcher": ("RaspberryPi", r"liteplay\.sh"),
    "relay": ("Relay", r"LitePlay-Relay-linux-x64\.tar\.gz"),
    "macos": ("macOS", r"LitePlay-macOS\.zip"),
}


def checksum(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def owned(root, target):
    folder, pattern = TARGETS[target]
    directory = root / folder
    if directory.resolve() != root.resolve() / folder:
        raise ValueError(f"拒绝向链接目录发布 {folder}")
    if directory.exists():
        for path in directory.iterdir():
            if re.fullmatch(pattern, path.name):
                if path.is_symlink() or not path.is_file():
                    raise ValueError(f"非普通文件 {path.name}")
                yield path


def pi_builds(root):
    return [int(p.stem.split("-")[1]) for p in owned(root, "pi") if p.suffix == ".lpu"]


def publish(target, files, root=RELEASES):
    folder, pattern = TARGETS[target]
    if not files or not all(re.fullmatch(pattern, name) for name in files):
        raise ValueError("产物名称与目标不符")
    if target == "windows" and set(files) != {"LitePlay.exe"}:
        raise ValueError("Windows 只发布合并应用")
    if target == "pi" and (len(files) != 2 or "install-liteplay.sh" not in files):
        raise ValueError("必须同时发布安装器和升级包")
    if root.is_symlink() or root.resolve() != root.absolute():
        raise ValueError("发布目录不可为链接")
    root.mkdir(exist_ok=True)
    # Keep staging on the destination filesystem. Fail closed on concurrent publishers.
    lock = root / ".publishing"
    lock.mkdir()
    try:
        with TemporaryDirectory(dir=root) as tmp:
            stage = Path(tmp)
            old = set(owned(root, target))
            if target == "pi":
                number = int(next(Path(n).stem.split("-")[1] for n in files if n.endswith(".lpu")))
                if not max(pi_builds(root), default=0) < number < 10**12:
                    raise ValueError("树莓派构建号必须递增且不超过 12 位")
            directory = root / folder
            directory.mkdir(exist_ok=True)
            changes = {}
            for name, source in files.items():
                if not source.is_file() or source.stat().st_size == 0:
                    raise ValueError(f"无有效产物 {name}")
                staged = stage / name
                shutil.copy2(source, staged)
                changes[directory / name] = staged

            stale = old - changes.keys()
            paths = {p for t in TARGETS for p in owned(root, t)} - stale
            manifest = stage / "SHA256SUMS"
            lines = [f"{checksum(changes.get(p, p))}  {p.relative_to(root).as_posix()}\n"
                     for p in sorted(paths | changes.keys())]
            manifest.write_bytes("".join(lines).encode("utf8"))
            changes.update(dict.fromkeys(stale))
            changes[root / manifest.name] = manifest

            # Roll back the pair and manifest together on a failed rename (e.g. a busy EXE).
            saved = {}
            try:
                for path, replacement in changes.items():
                    backup = None
                    if path.exists():
                        backup = stage / f"old-{path.name}"
                        shutil.copy2(path, backup)
                    if replacement is None:
                        path.unlink()
                    else:
                        replacement.replace(path)
                    saved[path] = backup
            except BaseException:
                for path, backup in reversed(saved.items()):
                    if backup:
                        backup.replace(path)
                    else:
                        path.unlink()
                raise
    finally:
        lock.rmdir()
    for name in files:
        print(f"releases/{folder}/{name}")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("target", choices=["windows", "android", "macos"])
    parser.add_argument("file", type=Path)
    args = parser.parse_args()
    name = args.file.name
    if args.target == "android":
        spec = (PROJECT / "client/pubspec.yaml").read_text(encoding="utf8")
        version = re.search(r"^version:\s*([\w.-]+)(?:\+\d+)?\s*$", spec, re.M)
        if not version:
            parser.error("无法读取 Android 版本")
        name = f"LitePlay-{version[1]}-android.apk"
    publish(args.target, {name: args.file})


if __name__ == "__main__":
    main()

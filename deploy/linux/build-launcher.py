"""将 Linux 程序和启动命令合并为独立脚本。硬盘由部署时选择。"""
import argparse
import base64
import gzip
import hashlib
from pathlib import Path
import sys
from tempfile import TemporaryDirectory


def build(source, program, output):
    binary = program.read_bytes()
    arch = {183: "aarch64", 62: "x86_64"}.get(int.from_bytes(binary[18:20], "little"))
    if binary[:6] != bytes.fromhex("7f454c460201") or not arch:
        raise ValueError("需要 Linux ARM64 或 amd64 可执行文件")
    text = source.read_text(encoding="utf-8")
    # 保持两个源码入口可单独测试，发行版只需复制一个文件。
    helper = source.with_name("setup-samba.sh").read_text(encoding="utf-8")
    text = text.replace('samba_source = ""', 'samba_source = ' + repr(helper))
    digest = hashlib.sha256(binary).hexdigest()
    text = text.replace('arch = "aarch64"', f'arch = "{arch}"')
    text = text.replace('digest = "unpacked"', f'digest = "{digest}"')
    encoded = base64.b64encode(gzip.compress(binary, compresslevel=6, mtime=0))
    with output.open("xb") as f:
        f.write(text.encode("utf-8").rstrip() + b"\n# LITEPLAY_PAYLOAD\n")
        for offset in range(0, len(encoded), 1024):
            f.write(b"#" + encoded[offset:offset + 1024] + b"\n")
    output.chmod(0o755)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("program",type=Path)
    parser.add_argument("output",type=Path,nargs="?")
    parser.add_argument("--samba-output", type=Path)
    args = parser.parse_args()
    source = Path(__file__).with_name("liteplay.sh")
    if args.output:
        build(source, args.program, args.output)
    else:
        sys.path.insert(0, str(source.resolve().parents[1]))
        from publish import publish
        with TemporaryDirectory() as temp:
            output = Path(temp) / "liteplay.sh"
            build(source, args.program, output)
            publish("launcher", {output.name: output})
    if args.samba_output:
        text = Path(__file__).with_name("setup-samba.sh").read_text(encoding="utf-8")
        with args.samba_output.open("xb") as f:
            f.write(text.encode("utf-8"))
        args.samba_output.chmod(0o755)

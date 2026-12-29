"""Build the offline ARM64 installer and a signed upgrade for existing installations."""
import argparse
import base64
import gzip
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from cryptography.hazmat.primitives import serialization as ser
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

linux = Path(__file__).resolve().parent
host = linux/"host"


def keypair(folder):
    if folder.resolve().is_relative_to(linux.parents[1]):
        raise ValueError("签名密钥必须保存在项目外")
    folder.mkdir(mode=0o700, parents=True, exist_ok=True)
    if os.name == "nt":
        sid = subprocess.check_output(["whoami","/user","/fo","csv","/nh"]).decode("ascii", "ignore").split('"')[-2]
        subprocess.run(["icacls",str(folder),"/inheritance:r","/grant:r","*"+sid+":(OI)(CI)F"],check=True,
                       stdout=subprocess.DEVNULL)
    elif folder.stat().st_mode & 0o077:
        raise ValueError("签名目录必须为私有目录")
    path = folder/"release.key"
    if not path.exists():
        with path.open("xb") as f:
            f.write(Ed25519PrivateKey.generate().private_bytes_raw())
    return Ed25519PrivateKey.from_private_bytes(path.read_bytes())


def build(binary, dest, number, key):
    def source(name):
        return (host/name).read_text(encoding="utf8")
    server = binary.read_bytes()
    if server[:6] != b"\x7fELF\x02\x01" or server[18:20] != b"\xb7\x00":
        raise ValueError("需要 Linux ARM64 服务端")
    share = (linux/"setup-samba.sh").read_text(encoding="utf8").split("<<'PY'\n",1)[1].rsplit("\nPY",1)[0]
    pkg = dict(schema=1,arch="arm64",build=number,server=base64.b64encode(server).decode())
    for name, content in (("agent.py",source("agent.py")),("share.py",share)):
        compile(content,name,"exec")
        pkg[name] = content
    data = gzip.compress(json.dumps(pkg,separators=(",",":")).encode(),mtime=0)
    dest.mkdir(parents=True,exist_ok=True)
    if key is None:
        out=dest/f"LitePlay-{number}.unsigned.gz"
        out.write_bytes(data)
        manifest(dest,[out])
        return
    signed = key.sign(data)+data
    if len(signed) > 48 << 20:
        raise ValueError("升级包超过 48 MiB")
    pem = key.public_key().public_bytes(ser.Encoding.PEM,ser.PublicFormat.SubjectPublicKeyInfo).decode()
    boot = source("boot.py")
    init = boot.split('if __name__ == "__main__":')[0]
    for k,v in dict(PUBLIC=pem,BOOT=boot,UNIT=source("liteplay-host.service"),MIGRATE=source("migrate.py")).items():
        init += k+" = "+repr(v)+"\n"
    init += "PACKAGE = b'''\n"+base64.encodebytes(signed).decode()+"'''\n"+source("install.py")
    compile(init,"install","exec")
    script = """#!/usr/bin/env bash
set -eu
if (( EUID == 0 )); then echo '请用原普通用户执行，不要加 sudo。'; exit 1; fi
exec /usr/bin/sudo -- /usr/bin/python3 -I -B - <<'LITEPLAY_INSTALL'
""" + init + "\nLITEPLAY_INSTALL\n"
    dest.mkdir(parents=True,exist_ok=True)
    (dest/"install-liteplay.sh").write_bytes(script.encode())
    (dest/f"LitePlay-{number}.lpu").write_bytes(signed)
    manifest(dest,[dest/"install-liteplay.sh",dest/f"LitePlay-{number}.lpu"])


def manifest(dest, files):
    content = "".join(hashlib.sha256(path.read_bytes()).hexdigest()+"  "+path.name+"\n" for path in files)
    (dest/"SHA256SUMS").write_bytes(content.encode("ascii"))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("binary",type=Path)
    parser.add_argument("dest",type=Path,nargs="?",help="省略时发布到 releases/RaspberryPi")
    parser.add_argument("number",type=int)
    parser.add_argument("--keys",type=Path,default=Path(os.environ.get("LOCALAPPDATA",Path.home()/".local/share"))/"LitePlay/signing")
    parser.add_argument("--unsigned",action="store_true",help="仅生成待签负载，不创建或读取密钥")
    parser.add_argument("--existing-key",action="store_true",help="仅用已有项目密钥，缺失时拒绝")
    args = parser.parse_args()
    os.umask(0o077)
    if args.dest is None:
        if args.unsigned:
            parser.error("待签负载请显式指定独立输出目录")
        args.existing_key = True
    if args.existing_key and not (args.keys/"release.key").is_file():
        parser.error("缺少既有签名密钥，不能生成可升级包")
    if args.unsigned:
        key=None
    elif args.existing_key:
        if args.keys.resolve().is_relative_to(linux.parents[1]):
            parser.error("签名密钥必须保存在项目外")
        key=Ed25519PrivateKey.from_private_bytes((args.keys/"release.key").read_bytes())
    else:
        key=keypair(args.keys)
    if args.dest is not None:
        build(args.binary,args.dest,args.number,key)
    else:
        sys.path.insert(0, str(linux.parent))
        from publish import publish
        with TemporaryDirectory() as temp:
            dest = Path(temp)
            build(args.binary, dest, args.number, key)
            names = ["install-liteplay.sh", f"LitePlay-{args.number}.lpu"]
            publish("pi", {name: dest/name for name in names})

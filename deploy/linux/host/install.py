"""The packager prepends boot.py and the release constants to this source."""
import hashlib
import platform
import pwd
import re
import secrets
import shutil
import socket
import ssl
import time


def install():
    os.umask(0o077)
    os.environ["PATH"] = "/usr/sbin:/usr/bin:/sbin:/bin"
    sys.stdin = open("/dev/tty", encoding="utf-8")
    owner = pwd.getpwuid(int(os.environ["SUDO_UID"]))
    if not owner.pw_uid or os.getuid() or platform.machine() != "aarch64" or not Path("/run/systemd/system").is_dir():
        sys.exit("请用 64 位树莓派系统上的原普通用户执行安装脚本。")
    if sys.version_info < (3, 10):
        sys.exit("需要 Python 3.10 或更新版本。")
    unit = Path("/etc/systemd/system/liteplay-host.service")
    if os.path.lexists(unit) and (unit.is_symlink() or unit.read_text() != UNIT):
        sys.exit("服务名称冲突，已保留原服务。")
    if os.path.lexists(STATE/"versions.json"):
        sys.exit("已安装。请从 https://"+socket.gethostname().split(".")[0]+".local:8443/ 登录，上传 .lpu 更新。")
    if any(not shutil.which(x) for x in ("openssl", "lsblk", "ip", "systemctl", "mount", "umount", "setpriv")):
        sys.exit("缺少 openssl、iproute2、systemd 或 util-linux。")
    missing = any(not shutil.which(x) for x in ("smbd","testparm","smbpasswd","pdbedit","smbcontrol"))
    print("即将接替当前用户的旧版播放器，安装并启用 liteplay-host.service，开机恢复已登记的媒体盘和共享。")
    print("管理页使用 HTTPS 8443，播放使用 HTTP 8080。请先暂停播放和传输，确认已连接可信家庭网络。")
    if missing:
        print("将通过 apt 安装 Samba，软件包可能同时启用 SMB 服务。")
    if input("输入 INSTALL 确认安装，其他输入取消　").strip() != "INSTALL":
        sys.exit("已取消。")
    if missing:
        subprocess.run(["apt-get","update"],check=True,stdin=sys.stdin)
        subprocess.run(["apt-get","install","-y","samba","samba-common-bin"],check=True,stdin=sys.stdin)
    for directory, mode in ((ROOT,0o755),(ROOT/"releases",0o755),(STATE,0o711)):
        if not os.path.lexists(directory):
            directory.mkdir()
            directory.chmod(mode)
        info = directory.lstat()
        if not stat.S_ISDIR(info.st_mode) or info.st_uid or stat.S_IMODE(info.st_mode) != mode:
            sys.exit("安装目录权限异常，已停止。")
    for name, content in (("boot.py",BOOT), ("public.pem",PUBLIC)):
        target = ROOT/name
        if os.path.lexists(target) and (target.is_symlink() or target.read_text() != content):
            sys.exit("已有其他版本的安装文件，未覆盖。")
        target.write_text(content)
    build = stage(base64.b64decode(PACKAGE))
    sys.path.insert(0, str(release(build)))
    import share as s
    addr = s.lan()
    ip = str(addr.ip)
    name = socket.gethostname().split(".")[0].lower()
    if not re.fullmatch("[a-z0-9-]{1,63}", name):
        sys.exit("需要有效的主机名。")
    with socket.socket() as sock:
        sock.bind((ip,8443))
    key, cert = STATE/"key.pem", STATE/"cert.pem"
    subprocess.run(["openssl","req","-x509","-newkey","ec","-pkeyopt","ec_paramgen_curve:P-256",
                    "-nodes","-days","1825","-subj","/CN="+name+".local",
                    "-addext",f"subjectAltName=IP:{ip},DNS:{name}.local",
                    "-keyout",key,"-out",cert],check=True,stderr=subprocess.DEVNULL)
    cert.chmod(0o644)
    key.chmod(0o600)
    os.chown(key, owner.pw_uid, owner.pw_gid)
    # Never follow paths inside a home directory as root.
    old = json.loads(subprocess.check_output(
        ["/usr/bin/python3","-I","-c",MIGRATE], user=owner.pw_uid, group=owner.pw_gid,
        extra_groups=[], cwd="/", env={"HOME":owner.pw_dir,"PATH":os.environ["PATH"]},timeout=20))
    uuid = old.get("uuid","")
    if not isinstance(uuid,str) or not s.driver(uuid) or old.get("path") != str(s.public):
        uuid = ""
    mode = "selected" if old.get("scan_mode") == "selected" else "full"
    scope = "off"
    if uuid and s.record.exists():
        try:
            saved = json.loads(s.record.read_text())
            if (saved["uid"] == owner.pw_uid and saved["uuid"] == uuid and
                    (old.get("resume_samba") is True or s.disk in s.mounts())):
                s.registered_account()
                scope = "whole" if s.existing_scope(addr) else "media"
        except (SystemExit, OSError, ValueError, KeyError):
            print("未能核对原共享，请在网页检查。")
    legacy = old.get("legacy_uuid","") if old.get("legacy_path") == str(s.public) else ""
    save(STATE/"config.json",dict(uid=owner.pw_uid,network=str(addr.network),ip=ip,uuid=uuid,
                                 legacy=legacy,mode=mode,share=scope,enabled=bool(uuid)))
    password = secrets.token_urlsafe(18)
    salt = os.urandom(16)
    ui = STATE/"ui"
    if os.path.lexists(ui):
        ui.rename(STATE/("ui-old-"+secrets.token_hex(6)))
    ui.mkdir()
    save(ui/"admin.json",dict(Salt=salt.hex(),Hash=hashlib.pbkdf2_hmac("sha256",password.encode(),salt,600000).hex(),Initial=True))
    os.chown(ui/"admin.json",owner.pw_uid,owner.pw_gid)
    os.chown(ui,owner.pw_uid,owner.pw_gid)
    if not unit.exists():
        unit.write_text(UNIT)
        unit.chmod(0o644)
    save(STATE/"versions.json",dict(current=build,previous=0))
    print(f"\n管理页　https://{name}.local:8443/　或　https://{ip}:8443/")
    fingerprint = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
    print("自签名证书 SHA-256　"+fingerprint)
    print("首次密码（仅在这里显示，请立即保存）　"+password,flush=True)
    subprocess.run(["systemctl","daemon-reload"],check=True)
    subprocess.run(["systemctl","enable","--now",unit.name],check=True)
    ctx = ssl.create_default_context(cafile=str(cert))
    for _ in range(60):
        try:
            with socket.create_connection((ip,8443),timeout=1) as conn:
                with ctx.wrap_socket(conn,server_hostname=ip):
                    print("管理页已启动。首次打开请核对证书指纹，登录后设置管理密码。")
                    return
        except OSError:
            time.sleep(1)
    sys.exit("未能确认管理页就绪，请检查 sudo systemctl status liteplay-host。")


try:
    install()
except (OSError, ValueError, KeyError, subprocess.SubprocessError) as exc:
    sys.exit("安装未完成，请检查原服务、网络、系统工具和端口。错误类型 "+type(exc).__name__)

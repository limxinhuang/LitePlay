#!/usr/bin/env bash
# LitePlay Linux 一键启动。普通用户运行，只有选择共享时才调用 Samba 助手。
# bash liteplay.sh          启动或重新显示管理网址和新管理码
# bash liteplay.sh setup    一次性选择是否恢复 Samba 共享
# bash liteplay.sh stop     停止
# bash liteplay.sh restart  重启
# bash liteplay.sh status   查看状态
# bash liteplay.sh disk     重新选择硬盘
set -eu
if ! command -v python3 >/dev/null; then echo '需要 Python 3。' >&2; exit 1; fi
exec python3 -I /dev/fd/3 "$0" "$@" 3<<'LITEPLAY_PY'
import base64, fcntl, gzip, hashlib, http.client, ipaddress, json, os, platform
import re, select, signal, socket, subprocess, sys, tempfile, time
from pathlib import Path

script = Path(sys.argv[1]).resolve()
home = Path.home().resolve()
config = home / ".local/share/liteplay-launcher"
data = home / ".local/share/liteplay"
state = config / "process.json"
legacy = config / "disk.json"
choice = home / ".config/liteplay/config.json"
arch = "aarch64"
digest = "unpacked"
samba_source = ""
public = Path("/mnt/liteplay-media")
binary = config / ("liteplay-" + digest[:16])
networks = [ipaddress.ip_network(n) for n in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")]

def fail(message):
    raise SystemExit(message)

def save(path, value):
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as f:
        json.dump(value, f)
    os.replace(f.name, path)

def install():
    if binary.exists() and hashlib.sha256(binary.read_bytes()).hexdigest() == digest:
        return
    if digest == "unpacked":
        payload = script.with_name("liteplay").read_bytes()
    else:
        with script.open("rb") as f:
            for line in f:
                if line.strip() == b"# LITEPLAY_PAYLOAD":
                    break
            payload = gzip.decompress(base64.b64decode(b"".join(line[1:] for line in f)))
        if hashlib.sha256(payload).hexdigest() != digest:
            fail("文件校验失败，请重新复制完整的 liteplay.sh。")
    with tempfile.NamedTemporaryFile(dir=config, delete=False) as f:
        f.write(payload)
    os.chmod(f.name, 0o700)
    os.replace(f.name, binary)

def command(*args):
    try:
        return json.loads(subprocess.check_output(args, stderr=subprocess.DEVNULL, timeout=10))
    except (OSError, subprocess.SubprocessError, ValueError):
        fail("无法读取系统信息，请检查命令 " + args[0] + "。")

def network():
    addresses = []
    for iface in command("ip", "-j", "-4", "addr", "show", "up"):
        name = iface["ifname"]
        if not name.startswith(("wl", "eth", "en")):
            continue
        for info in iface.get("addr_info", []):
            ip = ipaddress.ip_address(info["local"])
            if any(ip in net for net in networks):
                addresses.append((name, str(ip)))
    if not addresses:
        fail("未找到家庭局域网地址，请连上家里的 Wi-Fi 或网线再运行。")
    if len(addresses) > 1:
        print("找到多个可用网络，请选择可信的家庭网络。")
        for i, (name, addr) in enumerate(addresses, 1):
            print(f"  {i}. {name}  {addr}")
        return addresses[number(len(addresses))][1]
    return addresses[0][1]

def number(count):
    try:
        n = int(input("输入编号并回车（0 取消）　"))
        if 1 <= n <= count:
            return n - 1
    except (ValueError, EOFError):
        pass
    fail("已取消。")

def volume_device(uuid):
    return (Path("/dev/disk/by-uuid") / uuid).stat().st_rdev

def disks():
    # 只接收已挂载的 USB 数据卷。跳过系统盘、空挂载点和设备号不符的挂载。
    tree = command("lsblk", "-J", "-b", "-o", "NAME,TYPE,TRAN,SIZE,UUID,MOUNTPOINTS,MAJ:MIN")
    result = []
    for device in tree["blockdevices"]:
        if device["type"] != "disk" or device["tran"] != "usb":
            continue
        volumes = [device] + device.get("children", [])
        if any(p in ("/", "/boot", "/boot/firmware", "/home", "/usr", "/var", "[SWAP]")
               for v in volumes for p in v["mountpoints"]):
            continue
        for vol in volumes:
            uuid = vol["uuid"]
            if not uuid or vol["type"] not in ("part", "disk"):
                continue
            for mount in vol["mountpoints"]:
                if not mount or not mount.startswith("/") or not mount.isprintable():
                    continue
                try:
                    path = Path(mount).resolve(strict=True)
                    dev = path.stat().st_dev
                    if f"{os.major(dev)}:{os.minor(dev)}" != vol["maj:min"]:
                        continue
                    if path == home or path in home.parents or not os.access(path, os.R_OK | os.X_OK):
                        continue
                    if not re.fullmatch(r"(?i)(?:[0-9a-f]{16}|[0-9a-f]{4}-[0-9a-f]{4}|[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})", uuid):
                        continue
                    if volume_device(uuid) != dev:
                        continue
                except OSError:
                    continue
                result.append({"uuid": uuid, "path": str(path), "size": int(vol["size"])})
    return result

def settings():
    if choice.exists():
        saved = json.loads(choice.read_text())
    elif legacy.exists():
        old = json.loads(legacy.read_text())
        saved = {"uuid": old["uuid"], "path": old["path"],
                 "legacy_uuid": old["uuid"], "legacy_path": old["path"]}
    else:
        return {"scan_mode": "full"}
    if (not isinstance(saved, dict) or not isinstance(saved.get("uuid"), str) or not saved["uuid"]
            or saved.get("scan_mode", "full") not in ("full", "selected")
            or not isinstance(saved.get("resume_samba", False), bool)):
        fail("媒体盘配置无效，请检查 ~/.config/liteplay/config.json。")
    saved.setdefault("scan_mode", "full")
    return saved

def samba(*args):
    source = samba_source or script.with_name("setup-samba.sh").read_text(encoding="utf-8")
    result = subprocess.run(["/bin/bash", "-s", "--", *args], input=source, text=True)
    if result.returncode:
        fail("共享未就绪，未更换媒体盘。可运行 bash ~/liteplay.sh setup 选择只启动播放器。")

def setup(saved, ip, running_now):
    print("选择启动方式，以后运行 bash ~/liteplay.sh 即可。")
    print("  1. 沿用已配置的 Samba 共享和密码，重启后恢复原挂载")
    print("  2. 只启动播放器，手动挂载硬盘（不更改现有共享）")
    print("  3. 配置整盘读写共享")
    print("  4. 只共享 Media 文件夹供读写")
    option = number(4)
    if option == 1:
        saved["resume_samba"] = False
        return
    if option == 0:
        resume(saved, ip)
    else:
        if running_now:
            fail("修改共享前请先暂停播放并执行 bash ~/liteplay.sh stop。")
        targets = [d for d in disks() if d["path"] == str(public)]
        if len(targets) != 1:
            fail("首次配置共享需将 USB 分区只读挂到 /mnt/liteplay-media。")
        if saved.get("uuid", targets[0]["uuid"]) != targets[0]["uuid"]:
            fail("挂载的分区与原媒体库不符。请先核对硬盘。")
        saved.update(uuid=targets[0]["uuid"], path=str(public))
        samba("start" if option == 2 else "media")
    saved["resume_samba"] = True

def resume(saved, ip):
    if saved.get("path") != str(public) or not saved.get("uuid"):
        fail("未找到共用挂载点的旧库记录。请先挂载原盘，再通过 setup 配置共享。")
    print("正在核对共享硬盘与家庭网络，恢复挂载可能需要 sudo 密码。", flush=True)
    samba("resume", saved["uuid"], ip)

def pick_disk(change, saved=None):
    if saved is None:
        saved = settings()
    available = disks()
    if not available:
        fail("未找到已挂载的 USB 数据分区。请先挂载媒体盘，确认能读取文件夹。")
    if not change and saved.get("uuid"):
        matches = [d for d in available if d["uuid"] == saved["uuid"]]
        if len(matches) > 1:
            matches = [d for d in matches if d["path"] == saved.get("path")]
        if len(matches) != 1:
            fail("原硬盘不可用或有多个挂载位置，未自动切换。需要换盘请运行 bash liteplay.sh disk。")
        disk = matches[0]
    elif len(available) == 1 and not change:
        disk = available[0]
    else:
        print("请选择已挂载的媒体分区。不同硬盘需要单独配对。")
        for i, entry in enumerate(available, 1):
            print("  %d. %.1f GB   %s" % (i, entry["size"]/1e9, entry["path"]))
        disk = available[number(len(available))]
    saved.update(uuid=disk["uuid"], path=disk["path"])
    if change:
        saved.pop("resume_samba", None)
    if saved.get("resume_samba") and disk["path"] != str(public):
        fail("未找到 Samba 只读入口，未切换媒体目录。")
    return saved

def identity(pid):
    # 进程名可以包含空格。读取 /proc 中的进程启动时刻，防止 PID 复用。
    return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]

def running():
    if not state.exists():
        return None
    info = json.loads(state.read_text())
    pid = info["pid"]
    try:
        if (pid > 1 and identity(pid) == info["start"] and
                os.readlink(f"/proc/{pid}/exe") == info["exe"] and
                Path(info["exe"]).parent == config and Path(info["exe"]).name.startswith("liteplay-")):
            return info
    except (FileNotFoundError, ProcessLookupError, PermissionError):
        pass
    return None

def stop(info):
    if not info:
        print("脚本启动的服务未运行。")
        return
    fd = os.pidfd_open(info["pid"])
    try:
        if running() != info:
            fail("进程已变化，未发送停止信号。")
        signal.pidfd_send_signal(fd, signal.SIGTERM)
        if not select.select([fd], [], [], 12)[0]:
            fail("服务仍在退出，请稍后查看状态。")
    finally:
        os.close(fd)
    state.unlink(missing_ok=True)
    print("LitePlay 已停止。")

def ready():
    connection = http.client.HTTPConnection("127.0.0.1", 8080, timeout=2)
    try:
        connection.request("GET", "/health")
        response = connection.getresponse()
        status = json.loads(response.read(4096))
        if response.status == 200 and status.get("status") == "ok":
            return status.get("media_available", False)
    except (OSError, ValueError, http.client.HTTPException):
        pass
    finally:
        connection.close()
    return None

def start(ip, disk):
    try:
        for addr in ("127.0.0.1", ip):
            with socket.socket() as probe:
                probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                probe.bind((addr, 8080))
    except OSError:
        fail("8080 端口已被占用或网络不可用。请先检查以前启动的服务。")
    install()
    print("启动 LitePlay，仅供可信家庭网络使用。")
    mode = "-whole-volume" if disk["scan_mode"] == "full" else "-shared-only"
    args = [str(binary), "-media", disk["path"], mode, "-volume-uuid", disk["uuid"],
            "-data", str(data), "-lan", ip, "-control"]
    # 仅原卷、原挂载位置兼容旧数据库的路径标识。其他卷一律按 UUID 隔离。
    if disk["uuid"] != disk.get("legacy_uuid") or disk["path"] != disk.get("legacy_path"):
        args.append("-volume-library")
    child = subprocess.Popen(args, cwd=home, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                             stderr=subprocess.DEVNULL, start_new_session=True)
    try:
        info = {"pid": child.pid, "start": identity(child.pid), "exe": str(binary), "ip": ip, "scan_mode": disk["scan_mode"]}
        for _ in range(60):
            time.sleep(.12)
            if child.poll() is not None:
                break
            status = ready()
            if status is False and disk["scan_mode"] == "full":
                fail("媒体盘暂不可读，原配置未修改。请检查挂载位置和权限。")
            if status is not None and child.poll() is None:
                save(state, info)
                save(choice, disk)
                return info
        fail("启动失败。请检查 8080 端口是否已有服务、硬盘格式和用户目录写权限。")
    except BaseException:
        if child.poll() is None:
            child.terminate()
        raise

def display(info, issue):
    status = ready()
    if status is None:
        fail("服务暂时没有响应，可稍后运行 bash liteplay.sh status。")
    url = "http://" + info["ip"] + ":8080"
    print("LitePlay 正在后台运行，可关闭终端。")
    print("管理页面  " + url + "/admin/")
    if issue:
        result = subprocess.run([info["exe"], "ctl", "admin"], stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, text=True, timeout=10)
        if result.returncode:
            fail("管理码生成失败，请稍后运行 bash liteplay.sh admin。")
        print(result.stdout.strip())
        if info.get("scan_mode") == "full":
            print("整盘媒体库已启用，启动时自动扫描。新增视频后刷新播放器即可。")
        else:
            print("登录后打开「媒体库 → 管理目录」，勾选文件夹，保存并扫描。")
    print("网页播放  " + url + "/")
    if choice.exists() and settings().get("resume_samba"):
        print(rf"共享地址  \\{info['ip']}\Media    smb://{info['ip']}/Media")
    if not status:
        print("媒体暂不可用，请检查硬盘和已选目录。")
    print("停止服务  bash liteplay.sh stop")

def main():
    op = sys.argv[2] if len(sys.argv) > 2 else "start"
    if op not in ("start", "setup", "stop", "status", "restart", "admin", "disk", "samba") or len(sys.argv) > (4 if op == "samba" else 3):
        print("bash liteplay.sh [setup | start | stop | status | restart | admin | disk]")
        print("bash liteplay.sh samba [status | password | stop]")
        print("setup 选择只播放或随播放器恢复 Samba。stop 仅停止播放器。")
        print("默认启动并显示管理码。disk 重新选择硬盘，须先停止服务。")
        return
    if platform.system() != "Linux" or platform.machine() != arch:
        fail(f"请在 {arch} 架构的 64 位 Linux 上运行此文件。")
    if sys.version_info < (3, 9) or not hasattr(os, "pidfd_open"):
        fail("请使用带 Python 3.9 或更新版本的 64 位 Linux。")
    if os.geteuid() == 0:
        fail("请用普通用户运行 bash liteplay.sh，无需 sudo。")
    os.umask(0o077)
    config.mkdir(parents=True, exist_ok=True, mode=0o700)
    with (config/"lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        info = running()
        if op == "samba":
            action = sys.argv[3] if len(sys.argv) == 4 else "status"
            if action not in ("status", "password", "stop"):
                fail("用法：bash liteplay.sh samba [status | password | stop]")
            if action == "stop" and info:
                fail("请先执行 bash ~/liteplay.sh stop，关闭传输后再停止共享。")
            samba(action)
            if action == "stop" and choice.exists():
                saved = settings()
                saved["resume_samba"] = False
                save(choice, saved)
            return
        if op == "stop":
            stop(info)
            return
        if op == "disk" and info:
            fail("请先运行 bash liteplay.sh stop，再运行 bash liteplay.sh disk。")
        if info and op == "start" and info["exe"] != str(binary):
            fail("旧版本仍在运行。请暂停播放，执行 ./liteplay.sh restart 切换到新版。")
        if op in ("status", "admin") and not info:
            fail("脚本启动的服务未运行，请运行 bash liteplay.sh。")
        if not info or op in ("restart","setup"):
            ip = info["ip"] if info and op == "setup" else network()
            saved = settings()
            if op == "setup":
                setup(saved, ip, bool(info))
            elif op != "disk" and saved.get("resume_samba") is True:
                resume(saved, ip)
            disk = pick_disk(op == "disk", saved)
            choice.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
            if info and op == "setup":
                save(choice, disk)
                display(info, True)
                return
            if info:
                install()
                stop(info)
            info = start(ip, disk)
        display(info, op != "status")

try:
    main()
except KeyboardInterrupt:
    fail("已取消。")
except (OSError, EOFError, ValueError, KeyError, subprocess.SubprocessError):
    fail("启动器无法完成操作，请检查文件是否完整、磁盘权限和系统工具。")
LITEPLAY_PY

#!/usr/bin/env bash
# 在已部署 LitePlay 的树莓派上运行。不会改动 liteplay.sh、fstab 或 systemd 单元。
set -eu
if (( $# == 0 )); then set -- start; fi
case "$#:$1" in
  1:start|1:stop|1:status|1:password|1:media|1:disk|3:resume) ;;
  *) echo "用法：bash setup-samba.sh [status|stop|password|media|disk]"; exit 2;;
esac
if (( EUID == 0 )); then echo "请用运行 LitePlay 的普通用户执行 bash setup-samba.sh"; exit 1; fi
exec /usr/bin/sudo -- /usr/bin/python3 -I - "$@" <<'PY'

import fcntl
import ipaddress
import json
import os
from pathlib import Path
import pwd
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time

os.environ["PATH"] = "/usr/sbin:/usr/bin:/sbin:/bin"
os.umask(0o077)
user = "liteplay-smb"
public = Path("/mnt/liteplay-media")
private = Path("/run/liteplay-samba")
disk = private / "disk"
whole = len(sys.argv) < 2 or sys.argv[1] != "media"
folder = disk if whole else disk / "Media"
storage = Path("/var/lib/liteplay-samba")
record = storage / "volume.json"
conf = Path("/etc/samba/smb.conf")
begin = b"# BEGIN LitePlay Media"
end = b"# END LitePlay Media"

def abort(msg):
    raise SystemExit(msg)

def run(*args, check=True, interactive=False):
    return subprocess.run(args, check=check, stdin=sys.stdin if interactive else subprocess.DEVNULL,
                          stdout=None if interactive else subprocess.PIPE, text=True, umask=0o022,
                          stderr=subprocess.PIPE if args[0] in ("testparm","pdbedit") else None)

def ask(prompt, word):
    print(prompt, flush=True)
    if input("输入 " + word + " 继续，其他输入取消　").strip() != word:
        abort("已取消。")

def directory(path, mode=0o700, gid=0):
    if not os.path.lexists(path):
        path.mkdir(mode=mode)
        os.chown(path, 0, gid, follow_symlinks=False)
        path.chmod(mode)
    s = path.lstat()
    if not stat.S_ISDIR(s.st_mode) or s.st_uid or s.st_gid != gid or stat.S_IMODE(s.st_mode) != mode:
        abort("管理目录的类型、所有者或权限与预期不符，未修改。")

def mounts():
    # 只判断两个固定路径。按设备号核对真正挂载的分区，不从盘符猜测。
    result = {}
    for line in Path("/proc/self/mountinfo").read_text().splitlines():
        fields = line.split()
        path = Path(fields[4])
        if path not in (public, disk):
            continue
        if path in result or fields[3] != "/" or fields[fields.index("-")+1] not in ("ntfs3","ext4"):
            abort("发现嵌套挂载或不支持的文件系统，已停止。仅支持 NTFS3 和 EXT4。")
        result[path] = (fields[2], "ro" in fields[5].split(","))
    return result

def driver(uuid):
    if re.fullmatch(r"[0-9a-fA-F]{16}", uuid):
        return "ntfs3"
    if re.fullmatch(r"[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}", uuid):
        return "ext4"
    return None

def volume(owner, change=False):
    views = mounts()
    saved = json.loads(record.read_text()) if record.exists() else None
    if saved and saved["uid"] != owner.pw_uid:
        abort("请使用首次配置的树莓派用户。")
    if change:
        if disk in views or public not in views or not views[public][1]:
            abort("换盘前请停止共享，将新分区只读挂载到 /mnt/liteplay-media。")
        saved = None
    if not saved and public not in views:
        abort("首次配置请先将 USB NTFS3 或 EXT4 分区只读挂载到 /mnt/liteplay-media。")
    expected = views.get(public, (None,))[0]
    tree = json.loads(run("lsblk","-J","-b","-o","NAME,TYPE,TRAN,SIZE,FSTYPE,UUID,MAJ:MIN,MOUNTPOINTS").stdout)
    matches = []
    for drive in tree["blockdevices"]:
        if drive.get("tran") != "usb" or drive["type"] != "disk":
            continue
        parts = [drive] + drive.get("children", [])
        if any(p in ("/","/boot","/boot/firmware","/home","/var","/usr","[SWAP]")
               for v in parts for p in v.get("mountpoints") or []):
            continue
        for part in parts:
            uuid = part.get("uuid") or ""
            fs = part.get("fstype")
            if not driver(uuid) or driver(uuid) != ("ntfs3" if fs == "ntfs" else fs):
                continue
            if part.get("children") or part["type"] not in ("disk","part"):
                continue
            if saved and saved["uuid"] != uuid:
                continue
            if expected and part["maj:min"] != expected:
                continue
            if any(p and Path(p) not in (public,disk) for p in part["mountpoints"]):
                abort("该分区还挂在其他位置，请先确认挂载情况。")
            matches.append((uuid,part["maj:min"],int(part["size"])))
    if len(matches) != 1:
        abort("未找到原 USB NTFS 或 EXT4 分区，或身份不唯一。未切换到其他盘。")
    uuid, dev, size = matches[0]
    check_volume(uuid,dev)
    return uuid,dev,size

def check_volume(uuid, dev):
    node = (Path("/dev/disk/by-uuid") / uuid).stat()
    if not stat.S_ISBLK(node.st_mode) or f"{os.major(node.st_rdev)}:{os.minor(node.st_rdev)}" != dev:
        abort("硬盘已变化，操作已停止。")
    current = mounts()
    if any(entry[0] != dev for entry in current.values()):
        abort("挂载位置被其他盘占用。")
    if public in current and not current[public][1]:
        abort("原媒体路径不是只读挂载，未更改。")
    return current

def lan(selected=None):
    results = []
    local = [ipaddress.ip_network(n) for n in ("192.168.0.0/16","172.16.0.0/12","10.0.0.0/8")]
    for iface in json.loads(run("ip","-j","-4","addr","show","up").stdout):
        if not iface["ifname"].startswith(("wl","eth","en")):
            continue
        for item in iface["addr_info"]:
            addr = ipaddress.ip_interface(f"{item['local']}/{item['prefixlen']}")
            if selected and str(addr.ip) != selected:
                continue
            if any(addr.network.subnet_of(net) for net in local):
                results.append(addr)
    if not results:
        abort("请先连接可信的家庭 Wi-Fi 或网线。")
    if len(results) == 1:
        return results[0]
    for i, addr in enumerate(results,1):
        print(i, addr)
    index = input("请选择家庭网络编号　").strip()
    if not index.isdigit() or not 1 <= int(index) <= len(results):
        abort("已取消。")
    return results[int(index)-1]

def share_config(original, addr, scope=None):
    if scope is None:
        scope = whole
    if original.count(begin) != original.count(end) or original.count(begin) > 1:
        abort("已有 LitePlay 配置标记不完整，未覆盖。")
    block = f"""# BEGIN LitePlay Media
[Media]
    path = /run/liteplay-samba/disk{"" if scope else "/Media"}
    valid users = liteplay-smb
    guest ok = no
    read only = no
    browseable = yes
    hosts allow = 127.0.0.1 {addr.network.with_netmask}
    hosts deny = ALL
    follow symlinks = no
    wide links = no
    veto files = /.lpmove-keep/
    delete veto files = no
    create mask = 0640
    force create mode = 0640
    directory mask = 02750
    force directory mode = 02750
    smb encrypt = required
# END LitePlay Media""".encode()
    if begin in original:
        first, rest = original.split(begin)
        if end not in rest or not rest.startswith(b"\n[Media]\n"):
            abort("已有托管段发生变化，请手动检查。")
        _, last = rest.split(end)
    else:
        first, last = original.rstrip(b"\n")+b"\n\n", b"\n"
    if re.search(rb"(?im)^\s*\[\s*media\s*\]", first+last):
        abort("已有名为 Media 的共享，未覆盖。")
    return first + block + last

def prepare_config(addr, *, disable=False):
    if not conf.is_file() or conf.is_symlink() or conf.stat().st_uid != 0:
        abort("Samba 配置不是由管理员维护的常规文件。")
    run("testparm","-s",str(conf))
    original = conf.read_bytes()
    if disable:
        if begin not in original:
            return None
        existing_scope(addr)
        first, rest = original.split(begin)
        proposed = first.rstrip(b"\n")+b"\n"+rest.split(end)[1]
    else:
        proposed = share_config(original,addr)
    if proposed == original:
        return None
    if begin not in original:
        active = run("testparm","-s","--section-name=Media",str(conf),check=False)
        if active.returncode == 0 and active.stdout.strip():
            abort("Samba 已定义 Media 共享，未覆盖。")
    with tempfile.NamedTemporaryFile(dir=conf.parent, delete=False) as f:
        f.write(proposed)
    tmp = Path(f.name)
    try:
        run("testparm","-s",str(tmp))
        checks = () if disable else (("path", str(folder)),("valid users",user),("guest ok","no"),("read only","no"))
        for key, want in checks:
            value = run("testparm","-s","--section-name=Media","--parameter-name="+key,str(tmp)).stdout.strip()
            if value.lower() != want.lower():
                abort("Samba 共享校验失败，未替换配置。")
        if conf.read_bytes() != original:
            abort("Samba 配置已被其他人修改，请重试。")
        backup = storage / ("smb.conf." + str(time.time_ns()))
        shutil.copy2(conf,backup)
        os.chown(tmp,0,conf.stat().st_gid)
        tmp.chmod(stat.S_IMODE(conf.stat().st_mode))
        tmp.replace(conf)
        print("已备份原 Samba 配置并更新 Media 共享。")
        return backup
    finally:
        tmp.unlink(missing_ok=True)

def registered_account():
    account = pwd.getpwnam(user)
    if account.pw_uid != json.loads(record.read_text())["account"] or account.pw_shell != "/usr/sbin/nologin" or account.pw_uid==0:
        abort("共享账户身份异常，已停止。")
    return account

def ensure_account(owner,uuid):
    if not record.exists():
        try:
            pwd.getpwnam(user)
        except KeyError:
            pass
        else:
            abort("同名系统账户已存在，未接管。")
        run("useradd","--system","--user-group","--no-create-home","--home-dir","/nonexistent",
            "--shell","/usr/sbin/nologin",user)
        account = pwd.getpwnam(user)
        record.write_text(json.dumps(dict(uid=owner.pw_uid, uuid=uuid, account=account.pw_uid)))
    return registered_account()

def create_account(owner,uuid):
    account = ensure_account(owner,uuid)
    existing = run("pdbedit","-L","-u",user,check=False)
    if existing.returncode or not any(line.startswith(user+":") for line in existing.stdout.splitlines()):
        print("为 liteplay-smb 设置独立的网络共享密码，连续输入两次。",flush=True)
        run("smbpasswd","-a",user,interactive=True)
    return account

def mount_volume(uuid, uid, gid, target, writable):
    fs = driver(uuid)
    if not fs:
        abort("未知媒体卷类型。")
    options = "rw" if writable else "ro"
    options += ",nosuid,nodev,noexec"
    if fs == "ntfs3":
        options += f",uid={uid},gid={gid},dmask=0027,fmask=0137"
    run("mount","-i","-t",fs,"-o",options,"/dev/disk/by-uuid/"+uuid,str(target))

def ext4_permissions(path, account, owner, dev, *, verify_only=False):
    # 只调整专用账户拥有的根目录。组继承使播放用户能读取 Samba 新建的文件。
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        info = os.fstat(fd)
        if (f"{os.major(info.st_dev)}:{os.minor(info.st_dev)}" != dev
                or (info.st_uid, info.st_gid) != (account.pw_uid, owner.pw_gid)):
            abort("EXT4 媒体根的设备、属主或用户组不匹配，未接管已有目录。")
        if stat.S_IMODE(info.st_mode) != 0o2750:
            if verify_only:
                abort("EXT4 权限与上次配置不同，未修改。请重新配置共享。")
            os.fchmod(fd, 0o2750)
    finally:
        os.close(fd)

def empty_target(path):
    st = path.lstat()
    if not stat.S_ISDIR(st.st_mode) or st.st_uid != 0 or st.st_mode & 0o022 or any(path.iterdir()):
        abort("挂载目标不是空的管理员目录，操作已停止。")

def restore(owner,uuid,dev):
    current = check_volume(uuid,dev)
    if disk in current:
        if public in current:
            run("umount",str(public))
        try:
            run("umount",str(disk))
        except subprocess.CalledProcessError:
            run("mount","-o","bind,ro,nodev,nosuid,noexec",str(disk),str(public))
            abort("共享仍在使用，请关闭电脑上的共享窗口和传输任务后重试。")
    if public not in mounts():
        empty_target(public)
        mount_volume(uuid,owner.pw_uid,owner.pw_gid,public,False)
    if check_volume(uuid,dev).get(public) != (dev,True):
        abort("请手动核查原只读挂载。")

def activate(owner,account,uuid,dev, *, resume=False):
    directory(private,0o710,account.pw_gid)
    current = check_volume(uuid,dev)
    if disk not in current:
        directory(disk)
        empty_target(disk)
        if public in current:
            run("umount",str(public))
        empty_target(public)
        check_volume(uuid,dev)
        mount_volume(uuid,account.pw_uid,owner.pw_gid,disk,True)
    if check_volume(uuid,dev).get(disk) != (dev,False):
        abort("硬盘未能安全切换为可写。不会强制挂载或修复。")
    if driver(uuid) == "ext4":
        ext4_permissions(disk,account,owner,dev,verify_only=resume)
    if public not in mounts():
        empty_target(public)
        run("mount","-o","bind,ro,nodev,nosuid,noexec",str(disk),str(public))
    if check_volume(uuid,dev).get(public) != (dev,True):
        abort("LitePlay 的只读挂载校验失败。")
    if not whole and not os.path.lexists(folder):
        if resume:
            abort("原 Media 目录不存在，未创建新目录。")
        run("runuser","-u",user,"--","mkdir","-m","2750" if driver(uuid)=="ext4" else "0750","--",str(folder))
    if not stat.S_ISDIR(folder.lstat().st_mode) or folder.resolve() != folder or folder.stat().st_dev != disk.stat().st_dev:
        abort("Media 目录无效，拒绝共享链接或其他卷。")
    run("runuser","-u",user,"--","test","-w",str(folder))
    visible = public if whole else public/"Media"
    run("runuser","-u",owner.pw_name,"--","test","-r",str(visible))
    run("runuser","-u",owner.pw_name,"--","test","-x",str(visible))

def existing_scope(addr):
    # 只接受本脚本生成且仍与当前网段一致的共享，绝不猜测共享范围。
    if not conf.is_file() or conf.is_symlink() or conf.stat().st_uid != 0 or conf.stat().st_mode & 0o022:
        abort("无法核对原 Samba 配置。")
    original = conf.read_bytes()
    for scope in (False, True):
        expected = share_config(original,addr,scope)
        # 兼容上一版托管共享。旧配置只准播放；管理员显式重新应用后才允许搬移。
        legacy = expected.replace(b"    veto files = /.lpmove-keep/\n    delete veto files = no\n", b"", 1)
        if original in (expected, legacy):
            return scope
    abort("原共享配置或家庭网段已变化。请用 bash ~/liteplay.sh setup 重新选择共享范围。")

def resume_share(owner,uuid,dev,expected,ip):
    global whole,folder
    if uuid != expected:
        abort("播放器与 Samba 记录的硬盘不同，未挂载。")
    addr = lan(ip)
    whole = existing_scope(addr)
    folder = disk if whole else disk / "Media"
    account = registered_account()
    run("testparm","-s",str(conf))
    if run("systemctl","is-active","--quiet","smbd",check=False).returncode:
        abort("smbd 未运行，未更改系统服务。请检查 systemctl status smbd。")
    previous = check_volume(uuid,dev)
    if public in previous and disk not in previous:
        abort("媒体盘当前仅只读挂载。请用 bash ~/liteplay.sh setup 确认共享范围后重新启用。")
    try:
        activate(owner,account,uuid,dev,resume=True)
    except BaseException:
        if disk not in previous and disk in mounts():
            restore(owner,uuid,dev)
        raise
    print("Samba 已就绪，" + ("共享整个媒体分区。" if whole else "仅共享 Media 目录。"))

def check_public():
    if public.parent.is_symlink() or public.parent.stat().st_uid != 0 or public.parent.stat().st_mode & 0o022:
        abort("请先核对 /mnt 的管理员权限。")
    if public.is_symlink() or not public.is_dir():
        abort("未找到原挂载目录 /mnt/liteplay-media。")

def main(op):
    owner = pwd.getpwuid(int(os.environ["SUDO_UID"]))
    if os.geteuid() != 0 or not owner.pw_uid:
        abort("请用原普通用户启动。")
    if op == "resume" and not record.is_file():
        abort("没有可恢复的 Samba 记录，请先配置共享。")
    directory(storage)
    lock = (storage / "lock").open("a")
    fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
    if op in ("password","stop","status") and not record.exists():
        abort("还未进行首次配置。")
    if op == "password":
        run("smbpasswd",user,interactive=True)
        return
    uuid,dev,size = volume(owner, change=op == "disk")
    if op == "resume":
        check_public()
        resume_share(owner,uuid,dev,sys.argv[2],sys.argv[3])
        return
    if op == "status":
        active = mounts().get(disk)==(dev,False) and mounts().get(public)==(dev,True)
        print("共享挂载已就绪，LitePlay 入口只读。" if active else "共享挂载未就绪。")
        return
    if op=="stop":
        restore(owner,uuid,dev)
        print("已撤下可写挂载，恢复 LitePlay 只读挂载。")
        return
    addr = lan()
    print(f"目标 USB {driver(uuid).upper()} 分区　{size/1e9:.1f} GB　UUID 末四位 {uuid[-4:]}")
    if driver(uuid) == "ext4":
        print("EXT4 专用盘根目录将设为 2750，供共享账户写入、播放用户组读取。不会递归修改现有文件。")
    if whole:
        print(f"Media 将共享整块盘的根目录。{addr.network} 内的专用账户可读写、删除盘上的文件，包括非视频文件。")
    else:
        print(f"仅共享该盘上的 Media 文件夹，允许 {addr.network} 内的认证用户读、写和删除其中的文件。")
    print("请暂停播放和复制任务。将切换挂载，并为 LitePlay 保留原只读路径。")
    print("首次配置将创建专用账户 liteplay-smb（禁止终端登录），备份并更新 Samba 配置。")
    if op == "disk":
        ask("确认换绑到上面显示的分区。原共享账户将能访问新盘。", "SWITCH")
    ask("确认这是你的媒体盘和可信家庭网络。","WHOLE" if whole else "YES")
    if not all(shutil.which(c) for c in ("smbd","testparm","smbpasswd","pdbedit")):
        ask("需要安装 Samba。系统软件包可能同时启动并启用 SMB 服务。","INSTALL")
        run("apt-get","update",interactive=True)
        run("apt-get","install","samba","samba-common-bin",interactive=True)
    check_public()
    account = create_account(owner,uuid)
    previous = mounts()
    try:
        activate(owner,account,uuid,dev)
        prepare_config(addr)
        if op == "disk":
            with tempfile.NamedTemporaryFile(mode="w",dir=storage,delete=False) as f:
                json.dump(dict(uid=owner.pw_uid,uuid=uuid,account=account.pw_uid),f)
            os.replace(f.name,record)
    except BaseException:
        if disk not in previous and (disk in mounts() or public not in mounts()):
            print("未完成配置，尝试恢复原只读挂载。")
            restore(owner,uuid,dev)
        raise
    print("Windows 资源管理器地址栏　" + "\\\\"+str(addr.ip)+"\\Media")
    print(f"Mac 访达　smb://{addr.ip}/Media　用户名　{user}")
    if whole:
        print("Media 现在指向整个媒体盘。请断开旧共享后重新连接。原有文件未移动。")
    else:
        print("仅共享 Media 文件夹。重启后仍需使用 bash setup-samba.sh media。")
    if run("systemctl","is-active","--quiet","smbd",check=False).returncode:
        print("smbd 尚未运行，请手动执行 sudo systemctl start smbd")
    else:
        print("Samba 已运行。新配置可能需几分钟生效，可手动执行 sudo smbcontrol smbd reload-config。")

if __name__ == "__main__":
    try:
        sys.stdin = open("/dev/tty",encoding="utf-8")
        main(sys.argv[1])
    except (EOFError, KeyboardInterrupt):
        abort("已取消。")
    except subprocess.CalledProcessError as e:
        abort(e.cmd[0]+" 执行失败。请检查上面的提示。若硬盘忙，请退出播放、关闭传输并离开硬盘目录。")
    except (KeyError, ValueError, OSError) as e:
        abort("配置未完成，请检查系统工具、用户和挂载状态。错误类型 "+type(e).__name__)
PY

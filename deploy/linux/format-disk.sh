#!/usr/bin/env bash
# 一次性 NTFS → EXT4 初始化工具。仅处理已由本机 LitePlay Samba 记录的 USB 数据分区。
set -eu
if (( EUID == 0 )); then echo "请使用原普通用户运行，不要加 sudo。"; exit 1; fi
if (( $# > 1 )) || [[ $# == 1 && $1 != --check ]]; then echo "用法：bash format-disk.sh [--check]"; exit 2; fi
cd -- "$(dirname -- "$0")"
if [[ ! -f liteplay.sh || ! -f setup-samba.sh ]] || ! grep -q '^def ext4_permissions(' setup-samba.sh; then
    echo "请把新版 setup-samba.sh、format-disk.sh 和原有的 liteplay.sh 放在同一个目录。"
    exit 1
fi
/usr/bin/sudo -- /usr/bin/python3 -I - "$@" <<'PY'
import fcntl
import json
import os
from pathlib import Path
import pwd
import re
import shutil
import stat
import subprocess
import sys
import uuid

os.environ["PATH"] = "/usr/sbin:/usr/bin:/sbin:/bin"
os.umask(0o077)
storage = Path("/var/lib/liteplay-samba")
public = Path("/mnt/liteplay-media")
private = Path("/run/liteplay-samba/disk")
by_uuid = Path("/dev/disk/by-uuid")

def stop(msg):
    raise SystemExit(msg)

def run(*args, interactive=False):
    return subprocess.run(args, check=True, text=True,
                          stdin=sys.stdin if interactive else subprocess.DEVNULL,
                          stdout=None if interactive else subprocess.PIPE).stdout

def device_number(dev):
    return f"{os.major(dev)}:{os.minor(dev)}"

def inspect_tree(tree, old):
    # 排除整盘格式化、其他分区、系统设备、复合设备和有重复标识的卷。
    def walk(nodes):
        for node in nodes:
            yield node
            yield from walk(node.get("children", []))
    drives = tree["blockdevices"]
    if sum(n.get("uuid") == old for n in walk(drives)) != 1:
        stop("原 NTFS 卷缺失或身份不唯一。若已经转为 EXT4，请勿重复初始化。")
    for drive in drives:
        parts = drive.get("children", [])
        if (drive.get("type") != "disk" or drive.get("tran") != "usb" or len(parts) != 1
                or any(drive["mountpoints"]) or drive["ro"]):
            continue
        part = parts[0]
        if (part.get("uuid") != old or part.get("type") != "part" or part.get("children")
                or part["ro"] or part.get("fstype") not in ("ntfs", "ntfs3")):
            continue
        if any(m and m != str(public) for m in part["mountpoints"]):
            stop("原卷有其他挂载或正在使用。请先关闭共享和传输、正常卸载其他挂载。")
        return part
    stop("仅允许本机已登记的单分区 USB NTFS 数据盘。不会处理系统盘或多分区盘。")

def probe(path, key):
    return run("blkid", "-p", "-s", key, "-o", "value", str(path)).strip()

def inspect(old):
    run("udevadm", "settle", "--timeout=10")
    tree = json.loads(run("lsblk", "-J", "-b", "-o",
                          "NAME,TYPE,TRAN,RO,SIZE,FSTYPE,LABEL,UUID,MAJ:MIN,MOUNTPOINTS"))
    part = inspect_tree(tree, old)
    source = by_uuid / old
    path = source.resolve(strict=True)
    node = path.stat()
    dev = part["maj:min"]
    if (not stat.S_ISBLK(node.st_mode) or device_number(node.st_rdev) != dev
            or path != Path("/dev") / part["name"] or probe(path, "UUID") != old
            or probe(path, "TYPE") not in ("ntfs", "ntfs3")):
        stop("设备身份核对失败。")
    if any((Path("/sys/dev/block") / dev / "holders").iterdir()):
        stop("分区被其他块设备占用。")
    mounted = False
    for row in Path("/proc/self/mountinfo").read_text().splitlines():
        f = row.split()
        if f[4] == str(private) or f[4].startswith(str(public)+"/"):
            stop("共享或子挂载仍在使用，请先正常停止。")
        if f[2] == dev or f[4] == str(public):
            if (mounted or f[2] != dev or f[3] != "/" or f[4] != str(public)
                    or "ro" not in f[5].split(",") or f[f.index("-")+1] != "ntfs3"):
                stop("存在其他挂载、写入或设备不一致。")
            mounted = True
    if mounted != any(part["mountpoints"]):
        stop("挂载状态发生变化，请重新检查。")
    return (path, dev, int(part["size"]), part.get("label") or ""), mounted

def ensure_empty():
    info = public.lstat()
    if (not stat.S_ISDIR(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o022
            or any(public.iterdir())):
        stop("原挂载点不是空的管理员目录，已停止。")

def convert(old, uid, gid, check):
    identity, mounted = inspect(old)
    path, dev, size, label = identity
    print(f"已登记的 USB 分区 {path}   {size/1e9:.1f} GB   NTFS   卷标 {label!r}   UUID 末四位 {old[-4:]}")
    if check:
        print("预检通过，未卸载或格式化。")
        return
    print("警告！将清空上面这个分区的所有文件，重建为 EXT4。请先停止播放及文件传输。")
    answer = "FORMAT " + old[-4:]
    if input(f"核对无误后输入 {answer} 继续，其他输入取消　").strip() != answer:
        stop("已取消，未卸载或格式化。")
    if inspect(old) != (identity, mounted):
        stop("设备或挂载状态已改变，取消初始化。")
    if mounted:
        run("umount", str(public))
    ensure_empty()
    if inspect(old) != (identity, False):
        stop("目标卷已变化或仍在使用，取消初始化。")
    new = str(uuid.uuid4())
    print("即将创建 EXT4。若 mkfs 再次询问，请核对分区后输入 y。", flush=True)
    # 只操作旧 UUID 链接指向的分区。禁止强制格式化或按 /dev/sdX 猜测。
    run("mkfs.ext4", "-L", "LitePlay", "-U", new, "-m", "0",
        "-E", f"root_owner={uid}:{gid}", str(by_uuid / old), interactive=True)
    if probe(path, "UUID") != new or probe(path, "TYPE") != "ext4":
        stop("未能验证新文件系统。请执行 lsblk -f 检查，不要再次格式化。")
    print(f"EXT4 已创建，新 UUID 末四位 {new[-4:]}。后续如有报错，请勿重复格式化。", flush=True)
    run("udevadm", "trigger", "--action=change", "--sysname-match="+path.name)
    run("udevadm", "settle", "--timeout=15")
    source = by_uuid / new
    if source.resolve(strict=True) != path or device_number(source.stat().st_rdev) != dev:
        stop("新卷设备号已变化，已停止。请执行 lsblk -f 检查。")
    ensure_empty()
    run("mount", "-i", "-t", "ext4", "-o", "ro,nodev,nosuid,noexec", str(source), str(public))
    info = public.stat()
    if (device_number(info.st_dev) != dev or not os.statvfs(public).f_flag & os.ST_RDONLY
            or (info.st_uid, info.st_gid) != (uid, gid)):
        stop("新卷挂载校验失败，请勿重复格式化。")
    print("新卷只读挂载已验证。接下来重新绑定 Samba，并选择新媒体库。")

def main():
    owner = pwd.getpwuid(int(os.environ["SUDO_UID"]))
    if os.geteuid() or not owner.pw_uid:
        stop("请使用原普通用户执行。")
    for program in ("lsblk","blkid","udevadm","mkfs.ext4","mount","umount"):
        if not shutil.which(program):
            stop("缺少工具 " + program)
    if not storage.is_dir() or not (storage/"volume.json").is_file():
        stop("未发现之前的 Samba 选盘记录，无法安全确定原盘。")
    for directory in (storage, public.parent):
        st = directory.lstat()
        if not stat.S_ISDIR(st.st_mode) or st.st_uid or st.st_mode & 0o022:
            stop("管理目录权限异常。")
    if public.is_symlink() or not public.is_dir():
        stop("缺少原媒体挂载点 /mnt/liteplay-media。")
    with (storage/"lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        saved = json.loads((storage/"volume.json").read_text())
        old = saved["uuid"]
        account = pwd.getpwnam("liteplay-smb")
        if (saved["uid"] != owner.pw_uid or saved["account"] != account.pw_uid
                or not account.pw_uid or account.pw_shell != "/usr/sbin/nologin"
                or not re.fullmatch("[0-9a-fA-F]{16}", old)):
            stop("账户或原 NTFS 记录不匹配。已经转为 EXT4 的硬盘不需要重复初始化。")
        convert(old,account.pw_uid,owner.pw_gid,sys.argv[1:] == ["--check"])

if __name__ == "__main__":
    try:
        sys.stdin = open("/dev/tty",encoding="utf-8")
        main()
    except (EOFError,KeyboardInterrupt):
        stop("已中止。若已开始创建文件系统，请先运行 lsblk -f 检查分区状态。")
    except subprocess.CalledProcessError as e:
        stop(e.cmd[0]+" 未完成。请运行 lsblk -f 核对现状，勿重复格式化。")
    except (KeyError,ValueError,OSError,TypeError) as e:
        stop("初始化中止，请检查账户和挂载状态。错误类型 "+type(e).__name__)
PY
if (( $# == 0 )); then
    echo '接下来按提示输入 SWITCH 和 WHOLE。中途退出后用 bash setup-samba.sh disk 继续。'
    bash ./setup-samba.sh disk
    echo '请在列表中选择 /mnt/liteplay-media。以后使用 bash setup-samba.sh && bash liteplay.sh 启动。'
    bash ./liteplay.sh disk
fi

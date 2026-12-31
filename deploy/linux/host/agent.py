"""Small root supervisor. Only the unprivileged Go children accept network connections."""
import fcntl
import grp
import ipaddress
import json
import os
from pathlib import Path
import pwd
import select
import signal
import stat
import socket
import ssl
import subprocess
import time

import boot
import share as s


class Refused(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Refused(message)


def command(*args, check=True, interactive=False, data=None):
    if interactive:
        raise ValueError("tty")
    return subprocess.run(args, input=data, stdin=subprocess.DEVNULL if data is None else None,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True,
                          check=check, timeout=25, umask=0o022)


def network(cfg):
    saved = ipaddress.ip_network(cfg["network"])
    for iface in json.loads(command("ip","-j","-4","addr","show","up").stdout):
        if iface["ifname"].startswith(("wl","eth","en")):
            for row in iface["addr_info"]:
                addr = ipaddress.ip_interface(f"{row['local']}/{row['prefixlen']}")
                if addr.network == saved:
                    return s.lan(str(addr.ip))
    raise Refused("暂未连接安装时的家庭网络。")


def inventory():
    tree = json.loads(command("lsblk","-J","-b","-o",
        "NAME,TYPE,TRAN,SIZE,FSTYPE,UUID,LABEL,MAJ:MIN,MOUNTPOINTS").stdout)["blockdevices"]
    def walk(rows):
        for row in rows:
            yield row
            yield from walk(row.get("children",[]))
    ids = [row.get("uuid") for row in walk(tree)]
    disks = {}
    for drive in tree:
        if drive.get("tran") != "usb" or drive["type"] != "disk":
            continue
        parts = list(walk([drive]))
        if any(p and p not in (str(s.public),str(s.disk)) for part in parts for p in part.get("mountpoints") or []):
            continue
        for part in parts:
            uuid = part.get("uuid") or ""
            fs = part.get("fstype")
            if (part.get("children") or part["type"] not in ("part","disk") or ids.count(uuid)!=1
                    or fs not in ("ntfs","ntfs3","ext4") or s.driver(uuid) != ("ntfs3" if fs=="ntfs" else fs)):
                continue
            disks[uuid] = dict(uuid=uuid, fs=fs, label=(part.get("label") or "")[:64],
                               size=int(part["size"]), dev=part["maj:min"])
    return disks


def stop(proc):
    if proc and proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def reachable(ip, port, proc, tls=False):
    for _ in range(60):
        if proc.poll() is not None:
            return False
        try:
            with socket.create_connection((ip,port),timeout=1) as conn:
                if tls:
                    ctx = ssl.create_default_context(cafile=str(boot.STATE/"cert.pem"))
                    with ctx.wrap_socket(conn,server_hostname=socket.gethostname().split(".")[0]+".local") as secure:
                        secure.sendall(f"GET / HTTP/1.0\r\nHost: {ip}:8443\r\n\r\n".encode())
                        return b" 200 " in secure.recv(64)
                return True
        except OSError:
            time.sleep(.2)
    return False


class Host:
    def __init__(self, build):
        self.build = build
        self.cfg = boot.load("config.json")
        self.owner = pwd.getpwuid(self.cfg["uid"])
        require(self.owner.pw_uid > 0, "服务用户无效。")
        self.addr = network(self.cfg)
        self.ip = str(self.addr.ip)
        self.worker = None
        self.receiver = None
        self.ffmpeg_install = None
        self.notice = ""
        self.restart = False

    def spawn(self, args, channel=None, move=None):
        owner = self.owner
        env = dict(HOME=owner.pw_dir, PATH=os.environ["PATH"], LANG="C.UTF-8", USER=owner.pw_name)
        if channel:
            env["LITEPLAY_FD"] = str(channel.fileno())
            env["LITEPLAY_NETWORK"] = str(self.addr.network)
        else:
            env["LITEPLAY_RELAY_DIR"] = str(boot.STATE/"ui")
        if move:
            env["LITEPLAY_MOVE_FD"] = str(move.fileno())
        groups = []
        if not channel and Path("/dev/video11").exists():
            try:
                video = grp.getgrnam("video").gr_gid
                if video in os.getgrouplist(owner.pw_name, owner.pw_gid):
                    groups.append(video)
            except KeyError:
                pass
        return subprocess.Popen(["/usr/bin/setpriv","--no-new-privs",boot.release(self.build)/"liteplay",*args],
            user=owner.pw_uid,group=owner.pw_gid,extra_groups=groups,env=env,
            cwd=boot.STATE/"ui" if channel else owner.pw_dir,
            pass_fds=tuple(fd.fileno() for fd in (channel,move) if fd), stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)

    def stop_receiver(self):
        proc = self.receiver
        if proc and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(12)
            except subprocess.TimeoutExpired:
                raise Refused("接收助手仍在停止，未切换硬盘或共享。请稍后重试。")
        self.receiver = None

    def move_channel(self, uuid, dev):
        mode = self.cfg["share"]
        if mode not in ("media","whole"):
            return None
        views = s.check_volume(uuid,dev)
        require(views.get(s.disk)==(dev,False) and views.get(s.public)==(dev,True),
                "搬移需要已核实的可写共享和只读播放挂载。")
        account = self.account()
        require(json.loads(s.record.read_bytes())["uuid"] == uuid and account.pw_uid!=self.owner.pw_uid,
                "共享身份或硬盘已变化，搬移停用。")
        require(s.existing_scope(self.addr)==(mode=="whole"),"共享范围已变化。")
        original = s.conf.read_bytes()
        require(s.share_config(original,self.addr,mode=="whole")==original,
                "请在文件共享页重新应用原共享范围，以隔离搬移暂存区。")
        require(not command("systemctl","is-active","--quiet","smbd",check=False).returncode,
                "共享未运行，搬移已停用。")
        require(s.driver(uuid) in ("ntfs3","ext4"),"不支持此硬盘。")
        data = boot.STATE/("move-"+uuid+"-"+mode)
        if not os.path.lexists(data):
            data.mkdir(mode=0o700)
            os.chown(data,account.pw_uid,account.pw_gid,follow_symlinks=False)
        st=data.lstat()
        require(stat.S_ISDIR(st.st_mode) and st.st_uid==account.pw_uid and st.st_gid==account.pw_gid
                and stat.S_IMODE(st.st_mode)==0o700,"搬移状态目录异常，未接管。")
        player, helper = socket.socketpair()
        try:
            env=dict(HOME=str(data),PATH=os.environ["PATH"],LANG="C.UTF-8",USER=account.pw_name,
                     LITEPLAY_MOVE_FD=str(helper.fileno()),LITEPLAY_MOVE_DEV=dev,
                     LITEPLAY_MOVE_UUID=uuid,LITEPLAY_MOVE_SHARE=mode)
            self.receiver=subprocess.Popen(["/usr/bin/setpriv","--no-new-privs",
                boot.release(self.build)/"liteplay","move-receiver"],env=env,
                user=account.pw_uid,group=account.pw_gid,extra_groups=[],umask=0o027,
                cwd=data,pass_fds=(helper.fileno(),),stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            return player
        except Exception:
            player.close()
            raise
        finally:
            helper.close()

    def save(self, **values):
        updated = dict(self.cfg,**values)
        boot.save(boot.STATE/"config.json",updated)
        self.cfg = updated

    def running(self):
        return bool(self.worker and self.worker.poll() is None)

    def start(self):
        uuid = self.cfg["uuid"]
        if self.running() or not uuid or not self.cfg["enabled"]:
            return
        dev = self.device(uuid)
        require(s.check_volume(uuid,dev).get(s.public)==(dev,True),"请先挂载媒体盘。")
        args = ["-media",str(s.public),"-volume-uuid",uuid,"-data",
                str(Path(self.owner.pw_dir)/".local/share/liteplay"),"-lan",self.ip,"-control","-hosted",
                "-whole-volume" if self.cfg["mode"]=="full" else "-shared-only"]
        if uuid != self.cfg["legacy"]:
            args.append("-volume-library")
        self.stop_receiver()
        move = None
        try:
            move = self.move_channel(uuid,dev)
        except (Exception,SystemExit) as exc:
            self.notice = str(exc) if isinstance(exc,Refused) else "搬移助手未能启动，播放仍可使用。"
        try:
            self.worker = self.spawn(args,move=move)
        except Exception:
            self.stop_receiver()
            raise
        finally:
            if move:
                move.close()
        require(reachable(self.ip,8080,self.worker),"播放服务未启动，请检查 8080 端口和媒体盘读取权限。")

    def device(self, uuid):
        part = inventory().get(uuid)
        require(part is not None,"未找到唯一的原 USB 媒体盘。请检查硬盘、供电和其他挂载位置。")
        dev = part["dev"]
        if not os.path.lexists(s.public):
            s.public.mkdir()
            s.public.chmod(0o755)
        s.check_public()
        s.check_volume(uuid,dev)
        return dev

    def account(self):
        require(s.record.exists() and json.loads(s.record.read_bytes())["uid"]==self.owner.pw_uid,
                "共享账户不属于当前用户。")
        return s.registered_account()

    def has_password(self):
        if not s.record.exists():
            return False
        self.account()
        result = command("pdbedit","-L","-u",s.user,check=False)
        return not result.returncode and any(line.startswith(s.user+":") for line in result.stdout.splitlines())

    def password(self, secret):
        require(isinstance(secret,str) and 12 <= len(secret) <= 100 and secret.strip()
                and not any(ch in secret for ch in "\r\n\0"),"请使用 12 至 100 位共享密码。")
        if s.record.exists():
            self.account()
        else:
            require(self.cfg["uuid"],"请先选择媒体盘。")
            s.ensure_account(self.owner,self.cfg["uuid"])
        command("smbpasswd","-s","-a",s.user,data=secret+"\n"+secret+"\n")

    def reload_share(self):
        if command("systemctl","is-active","--quiet","smbd",check=False).returncode == 0:
            command("smbcontrol","smbd","reload-config")

    def sharing(self, mode, uuid, dev, resume=False):
        owner = self.owner
        if mode=="off":
            if s.disk in s.mounts():
                self.account()
                require(json.loads(s.record.read_bytes())["uuid"]==uuid,"共享盘记录不匹配。")
                s.restore(owner,uuid,dev)
            s.prepare_config(self.addr,disable=True)
            self.reload_share()
            self.save(share="off")
            return
        require(mode in ("media","whole"),"请选择共享范围。")
        require(self.has_password(),"请先设置共享密码。")
        account = self.account()
        binding = json.loads(s.record.read_bytes())
        s.whole = mode=="whole"
        s.folder = s.disk if s.whole else s.disk/"Media"
        if resume:
            require(binding["uuid"]==uuid and s.existing_scope(self.addr)==s.whole,"共享设置已变化，请重新确认。")
            views = s.mounts()
            require(s.public not in views or s.disk in views,"已有单独的只读挂载，请在网页确认共享范围。")
        else:
            self.sharing("off",uuid,dev)
        try:
            s.activate(owner,account,uuid,dev,resume=resume)
            if not resume:
                s.prepare_config(self.addr)
            else:
                command("testparm","-s",str(s.conf))
            command("systemctl","start","smbd")
            self.reload_share()
            if not resume:
                boot.save(s.record,dict(binding,uuid=uuid))
                self.save(share=mode)
        except (SystemExit,Exception):
            s.restore(owner,uuid,dev)
            raise

    def mount(self, uuid, resume=False):
        dev = self.device(uuid)
        views = s.check_volume(uuid,dev)
        if not resume:
            require(not self.running() and s.disk not in views,"请先卸载当前媒体盘。")
        if resume and self.cfg["share"]!="off":
            self.sharing(self.cfg["share"],uuid,dev,resume=True)
        else:
            require(s.disk not in views,"请先核对原共享。")
            s.restore(self.owner,uuid,dev)
            if not resume:
                self.save(uuid=uuid,enabled=True,share="off")
        self.start()

    def status(self):
        try:
            disks = inventory()
        except (ValueError,OSError,subprocess.SubprocessError):
            disks = {}
            self.notice = "读取磁盘列表失败，请确认系统支持 lsblk 的 MOUNTPOINTS 列。"
        uuid = self.cfg["uuid"]
        dev = disks.get(uuid,{}).get("dev")
        try:
            views = s.mounts()
        except SystemExit:
            views = {}
            self.notice = "挂载点异常，请检查文件系统。"
        mounted = bool(dev and views.get(s.public)==(dev,True))
        try:
            password = self.has_password()
        except (Exception,SystemExit):
            password = False
        shared = mounted and views.get(s.disk)==(dev,False)
        if shared and command("systemctl","is-active","--quiet","smbd",check=False).returncode:
            self.notice = "Samba 服务未运行，请重新应用共享设置。"
            shared = False
        return dict(version=self.build,previous=boot.load("versions.json")["previous"],
                    ip=self.ip,network=str(self.addr.network),uuid=uuid,disks=list(disks.values()),
                    mounted=mounted,running=mounted and self.running(),mode=self.cfg["mode"],password=password,
                    share=self.cfg["share"] if shared else "off",
                    notice=self.notice)

    def action(self, q, body):
        op, mode = q["op"],q.get("mode","")
        uuid = self.cfg["uuid"]
        if op=="status":
            return self.status()
        if op in ("ffmpeg-install","ffmpeg-status"):
            task = self.ffmpeg_install
            if task and task.poll() is None:
                return {"state":"installing"}
            if all(os.access("/usr/bin/"+name,os.X_OK) for name in ("ffmpeg","ffprobe")):
                return {"state":"ready"}
            if op=="ffmpeg-status":
                return {"state":"failed" if task else "missing"}
            require(mode=="confirm","请先确认安装 FFmpeg。")
            # Fixed package and arguments, only on an explicit local admin request.
            self.ffmpeg_install=subprocess.Popen(
                ["/usr/bin/apt-get","-y","--no-install-recommends","--no-remove","install","ffmpeg"],
                env={"PATH":"/usr/sbin:/usr/bin:/sbin:/bin","DEBIAN_FRONTEND":"noninteractive"},
                cwd="/",umask=0o022,stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            return {"state":"installing"}
        if self.ffmpeg_install and self.ffmpeg_install.poll() is None and op in ("update","rollback"):
            raise Refused("正在安装 FFmpeg，请完成后再升级。")
        if op in ("update","rollback"):
            if op=="rollback":
                require(self.cfg["share"]=="off","回退前请先关闭文件共享，并确认旧版无法访问暂存内容。")
            self.stop_receiver()
            try:
                boot.schedule(body if op=="update" else None)
            except (ValueError,KeyError,OSError,subprocess.SubprocessError):
                raise Refused("升级包签名、平台或版本不符，或没有可回退的版本。")
            self.restart = True
            return {"restarting":True}
        self.notice = ""
        if op=="mount":
            self.mount(q["uuid"])
        elif op=="smbpassword":
            self.password(q["secret"])
        elif op in ("unmount","restart","scanmode","share"):
            require(uuid and q.get("uuid")==uuid,"媒体盘已变化，请刷新。")
            dev = self.device(uuid)
            require(s.public in s.mounts(),"请先挂载媒体盘。")
            self.stop_receiver()
            stop(self.worker)
            if op=="unmount":
                if s.disk in s.mounts() or self.cfg["share"]!="off":
                    self.sharing("off",uuid,dev)
                command("umount",str(s.public))
                self.save(enabled=False)
            elif op=="scanmode":
                require(mode in ("full","selected"),"未知扫描模式。")
                self.save(mode=mode)
            elif op=="share":
                self.sharing(mode,uuid,dev)
            self.start()
        else:
            raise Refused("不支持此操作。")
        return self.status()

    def handle(self,q,body=b""):
        try:
            return self.action(q,body)
        except (Exception,SystemExit) as exc:
            self.notice = error_text(exc)
            try:
                self.start()
            except (Exception,SystemExit):
                pass
            return {"error":self.notice}


def error_text(exc):
    if isinstance(exc,Refused):
        return str(exc)
    if isinstance(exc,SystemExit) and isinstance(exc.code,str) and "/" not in exc.code:
        return exc.code
    return "操作未完成。请检查硬盘是否被占用、文件系统和 Samba 配置，暂停播放与复制后重试。"


def read_request(stream):
    line = stream.readline(8193)
    if not line or len(line)>8192 or not line.endswith(b"\n"):
        raise EOFError
    q = json.loads(line)
    size = q["size"]
    if type(size)!=int or not 0<=size<=boot.LIMIT or (q["op"]=="update") != (size>0):
        raise ValueError("size")
    body = stream.read(size)
    if len(body)!=size:
        raise EOFError
    return q,body


def serve(build):
    s.run = command
    host = Host(build)
    s.directory(s.storage)
    lock = (s.storage/"lock").open("a")
    fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
    parent, child = socket.socketpair()
    parent.settimeout(60)
    panel = host.spawn(["console",host.ip],child)
    child.close()
    def finish(*_):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM,finish)
    try:
        if not reachable(host.ip,8443,panel,tls=True):
            return
        if host.cfg["enabled"]:
            try:
                host.mount(host.cfg["uuid"],resume=True)
            except (Exception,SystemExit) as exc:
                host.notice = error_text(exc)
                try:
                    host.start()
                except (Exception,SystemExit):
                    pass
                if boot.load("versions.json")["current"]!=build and not host.running():
                    return
        boot.healthy(build)
        check = time.monotonic()+15
        with parent.makefile("rb") as stream:
            while panel.poll() is None and not host.restart:
                if select.select([parent],[],[],2)[0]:
                    reply = host.handle(*read_request(stream))
                    parent.sendall(json.dumps(reply).encode()+b"\n")
                    if host.restart:
                        time.sleep(1)
                if time.monotonic() >= check:
                    check = time.monotonic()+15
                    if host.receiver and host.receiver.poll() is not None:
                        host.receiver=None
                        host.notice="搬移助手已退出，播放未中断。请核对硬盘后重启播放服务。"
                    if network(host.cfg)!=host.addr:
                        return
                    if host.cfg["enabled"] and not host.running():
                        try:
                            if s.public in s.mounts():
                                host.start()
                            elif not s.mounts() and host.cfg["uuid"] in inventory():
                                host.mount(host.cfg["uuid"],resume=True)
                                host.notice = ""
                        except (Exception,SystemExit) as exc:
                            host.notice = error_text(exc)
    except (EOFError,KeyboardInterrupt,Refused):
        pass
    finally:
        stop(panel)
        stop(host.receiver)
        stop(host.worker)
        parent.close()
        lock.close()

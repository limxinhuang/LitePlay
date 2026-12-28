"""仅在临时目录模拟挂载和系统命令，不调用 sudo、修改挂载或访问真实媒体。"""
import ipaddress
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch


class SambaTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        script = Path(__file__).with_name("setup-samba.sh").read_text(encoding="utf-8")
        source = script.split("<<'PY'\n",1)[1].rsplit("\nPY",1)[0]
        app = {"__name__":"test"}
        # 禁止执行脚本入口或任何外部命令
        exec(compile(source,"setup-samba.sh","exec"), app)
        self.directory = app["directory"]
        self.app = app
        self.public = root / "media"
        self.disk = root / "private"
        self.public.mkdir()
        self.disk.mkdir()
        self.folder = self.disk / "Media"
        self.addr = ipaddress.ip_interface("192.168.1.20/24")
        self.owner = SimpleNamespace(pw_name="player",pw_uid=1000,pw_gid=1000)
        self.account = SimpleNamespace(pw_uid=990,pw_gid=990)
        self.uuid = "0123456789ABCDEF"
        self.dev = "8:1"
        self.views = {self.public:(self.dev,True)}
        self.commands = []
        self.busy = self.readonly = False
        app.update(whole=False,public=self.public,disk=self.disk,folder=self.folder,storage=root,
                   conf=root/"smb.conf",record=root/"volume.json",directory=Mock(),
                   empty_target=Mock(),mounts=lambda:dict(self.views),run=self.fake,
                   check_volume=lambda uuid,dev:dict(self.views))

    def fake(self,*args,**kwargs):
        self.commands.append(args)
        if args[0]=="umount":
            if self.busy:
                raise subprocess.CalledProcessError(32,args)
            del self.views[Path(args[1])]
        if args[0]=="mount":
            flags=args[args.index("-o")+1].split(",")
            if self.readonly and "rw" in flags:
                raise subprocess.CalledProcessError(32,args)
            self.views[Path(args[-1])] = (self.dev,"ro" in flags)
        if args[0]=="runuser" and "mkdir" in args:
            self.folder.mkdir()
        return SimpleNamespace(stdout="",returncode=0)

    def activate(self):
        self.app["activate"](self.owner,self.account,self.uuid,self.dev)

    def test_directory_chown_failure_stops_setup(self):
        path = self.app["storage"] / "new"
        with patch("os.chown", side_effect=PermissionError) as chown:
            with self.assertRaises(PermissionError):
                self.directory(path, 0o710, self.account.pw_gid)
            chown.assert_called_once_with(path, 0, self.account.pw_gid, follow_symlinks=False)
        self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o700)
        self.assertEqual(self.commands, [])

    @unittest.skipUnless(os.geteuid() == 0, "需在隔离的 Linux 临时目录中以 root 验证属主")
    def test_directory_create_and_retry(self):
        root = self.app["storage"]
        state = root / "state"
        state.mkdir(mode=0o700)  # 旧脚本在 mkdir 后中断
        for path, mode, gid in ((state, 0o700, 0), (root / "run", 0o710, self.account.pw_gid),
                                (root / "run/disk", 0o700, 0)):
            self.directory(path, mode, gid)
            self.directory(path, mode, gid)
            info = path.lstat()
            self.assertEqual((info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode)), (0, gid, mode))
        link = root / "link"
        link.symlink_to(state)
        with self.assertRaises(SystemExit):
            self.directory(link)
        with self.assertRaises(SystemExit):
            self.directory(state, 0o710, self.account.pw_gid)
        self.assertEqual(stat.S_IMODE(state.stat().st_mode), 0o700)

    def test_config(self):
        original=b"[global]\n    workgroup = WORKGROUP\n[Other]\n    path = /tmp\n"
        create=self.app["share_config"]
        text=create(original,self.addr)
        self.assertEqual(text,create(text,self.addr))
        self.assertIn(original,text)
        for line in [b"valid users = liteplay-smb",b"guest ok = no",b"smb encrypt = required",
                     b"hosts deny = ALL",b"192.168.1.0/255.255.255.0",b"follow symlinks = no",
                     b"path = /run/liteplay-samba/disk/Media"]:
            self.assertIn(line,text)
        with self.assertRaises(SystemExit):
            create(original+b"[mEdIa]\n",self.addr)

    def test_shell_actions_without_sudo(self):
        script = Path(__file__).with_name("setup-samba.sh").read_text(encoding="utf-8")
        prefix = script.split("if (( EUID", 1)[0]
        for arg in ("start","status","stop","password","media","disk","unknown"):
            result = subprocess.run(["bash","-c",prefix,"test",arg],capture_output=True)
            self.assertEqual(result.returncode,2 if arg=="unknown" else 0)
        for args, status in [(("resume",),2), (("resume","id","ip"),0), (("start","other"),2)]:
            result = subprocess.run(["bash","-s","--",*args],input=prefix,text=True,capture_output=True)
            self.assertEqual(result.returncode,status)

    @unittest.skipUnless(os.geteuid()==0, "需在隔离的 Linux 临时目录中验证 root 维护的配置")
    def test_resume_preserves_network_scope_and_config(self):
        a = self.app
        a.update(registered_account=lambda:self.account,lan=lambda ip:self.addr)
        for whole in (False, True):
            self.views.clear()
            self.commands.clear()
            config = a["share_config"](b"[global]\n",self.addr,whole)
            a["conf"].write_bytes(config)
            if not self.folder.exists():
                self.folder.mkdir()
            for _ in range(2):
                a["resume_share"](self.owner,self.uuid,self.dev,self.uuid,str(self.addr.ip))
                self.assertEqual(a["whole"],whole)
                self.assertEqual(a["folder"],self.disk if whole else self.folder)
                self.assertEqual(a["conf"].read_bytes(),config)
            self.assertEqual(sum(c[0]=="mount" for c in self.commands),2)
            self.assertTrue(all(c[0] in ("mount","runuser","testparm","systemctl") for c in self.commands))
            with self.assertRaises(SystemExit):
                a["existing_scope"](ipaddress.ip_interface("192.168.3.2/24"))
            a["conf"].write_bytes(config.replace(b"read only = no",b"read only = yes"))
            with self.assertRaises(SystemExit):
                a["existing_scope"](self.addr)

    def test_resume_refuses_wrong_disk_or_stopped_share(self):
        a = self.app
        with self.assertRaises(SystemExit):
            a["resume_share"](self.owner,self.uuid,self.dev,"other",str(self.addr.ip))
        self.assertEqual(self.commands,[])
        a.update(registered_account=lambda:self.account,lan=lambda ip:self.addr,existing_scope=lambda addr:True)
        with self.assertRaises(SystemExit):
            a["resume_share"](self.owner,self.uuid,self.dev,self.uuid,str(self.addr.ip))
        self.assertFalse(any(cmd[0] in ("mount","umount") for cmd in self.commands))

    def test_resume_never_recreates_missing_folder(self):
        self.views.clear()
        with self.assertRaises(SystemExit):
            self.app["activate"](self.owner,self.account,self.uuid,self.dev,resume=True)
        self.assertFalse(self.folder.exists())

    def test_whole_volume_upgrade(self):
        create=self.app["share_config"]
        old=create(b"[global]\n",self.addr)
        self.app.update(whole=True,folder=self.disk)
        new=create(old,self.addr)
        self.assertEqual(new.count(b"[Media]"),1)
        self.assertIn(b"path = /run/liteplay-samba/disk\n",new)
        self.assertNotIn(b"/disk/Media",new)
        self.assertIn(b"valid users = liteplay-smb",new)
        self.assertEqual(new,create(new,self.addr))
        self.activate()
        self.assertFalse(self.folder.exists())
        self.assertEqual(self.views[self.public],(self.dev,True))
        self.assertEqual(self.commands[-1][-1],str(self.public))

    def test_invalid_config_never_published(self):
        conf=self.app["conf"]
        original=b"[global]\n"
        conf.write_bytes(original)
        with self.assertRaises(SystemExit):
            self.app["prepare_config"](self.addr)
        self.assertEqual(conf.read_bytes(),original)

    def test_busy(self):
        self.busy=True
        with self.assertRaises(subprocess.CalledProcessError):
            self.activate()
        self.assertEqual(self.commands,[("umount",str(self.public))])
        self.assertEqual(self.views,{self.public:(self.dev,True)})

    def test_readonly_and_restore(self):
        self.activate()
        self.assertEqual(self.views,{self.disk:(self.dev,False),self.public:(self.dev,True)})
        self.assertIn("rw,nosuid,nodev,noexec,uid=990,gid=1000,dmask=0027,fmask=0137",self.commands[1])
        self.assertEqual(self.commands[2][2],"bind,ro,nodev,nosuid,noexec")
        self.commands.clear()
        self.activate()
        self.assertTrue(all(c[0]=="runuser" for c in self.commands))
        self.app["restore"](self.owner,self.uuid,self.dev)
        self.assertEqual(self.views,{self.public:(self.dev,True)})

    def test_dirty_ntfs(self):
        self.readonly=True
        with self.assertRaises(subprocess.CalledProcessError):
            self.activate()
        self.app["restore"](self.owner,self.uuid,self.dev)
        self.assertEqual(self.views,{self.public:(self.dev,True)})
        self.assertNotIn("force",str(self.commands))

    def test_ext4_activate_restore(self):
        self.uuid = "12345678-9abc-4def-8765-123456789abc"
        permissions = Mock()
        self.app.update(whole=True,folder=self.disk,ext4_permissions=permissions)
        self.activate()
        permissions.assert_called_once_with(self.disk,self.account,self.owner,self.dev,verify_only=False)
        self.assertIn("ext4",self.commands[1])
        self.assertIn("rw,nosuid,nodev,noexec",self.commands[1])
        self.assertEqual(self.views[self.public],(self.dev,True))
        self.app["restore"](self.owner,self.uuid,self.dev)
        self.assertIn("ro,nosuid,nodev,noexec",self.commands[-1])
        self.assertNotIn("uid=",str(self.commands))
        self.assertEqual(self.views,{self.public:(self.dev,True)})

    def test_ext4_permissions(self):
        account = SimpleNamespace(pw_uid=os.geteuid())
        owner = SimpleNamespace(pw_gid=os.getegid())
        dev = self.disk.stat().st_dev
        number = f"{os.major(dev)}:{os.minor(dev)}"
        configure = self.app["ext4_permissions"]
        with self.assertRaises(SystemExit):
            configure(self.disk,self.account,owner,"wrong")
        with self.assertRaises(SystemExit):
            configure(self.disk,SimpleNamespace(pw_uid=-1),owner,number)
        self.assertEqual(stat.S_IMODE(self.disk.stat().st_mode),0o700)
        configure(self.disk,account,owner,number)
        self.assertEqual(stat.S_IMODE(self.disk.stat().st_mode),0o2750)
        self.folder.mkdir()
        self.assertTrue(self.folder.stat().st_mode & stat.S_ISGID)

    def test_ext4_rebind(self):
        new = "12345678-9abc-4def-8765-123456789abc"
        part = dict(type="part",uuid=new,fstype="ext4",size=1000,mountpoints=[str(self.public)])
        part["maj:min"] = self.dev
        tree = dict(blockdevices=[dict(type="disk",tran="usb",children=[part])])
        self.app["run"] = lambda *args:SimpleNamespace(stdout=json.dumps(tree))
        self.app["record"].write_text(json.dumps(dict(uid=1000,uuid=self.uuid)))
        with self.assertRaises(SystemExit):
            self.app["volume"](self.owner)
        self.assertEqual(self.app["volume"](self.owner,True)[0],new)
        for filesystem in ("exfat","ntfs","vfat"):
            part["fstype"] = filesystem
            with self.assertRaises(SystemExit):
                self.app["volume"](self.owner,True)

    def test_link_rejected(self):
        self.folder.symlink_to(self.public)
        with self.assertRaises(SystemExit):
            self.activate()

    def test_first_and_repeat(self):
        part={"type":"part","uuid":self.uuid,"fstype":"ntfs","size":2000000000000,
              "maj:min":self.dev,"mountpoints":[str(self.public)]}
        tree={"blockdevices":[{"type":"disk","tran":"usb","children":[part]}]}
        self.app["run"]=lambda *args:SimpleNamespace(stdout=json.dumps(tree))
        volume=self.app["volume"]
        self.assertEqual(volume(self.owner)[:2],(self.uuid,self.dev))
        self.views.clear()
        part["mountpoints"]=[None]
        with self.assertRaises(SystemExit):
            volume(self.owner)
        self.app["record"].write_text(json.dumps(dict(uid=1000,uuid=self.uuid)))
        self.assertEqual(volume(self.owner)[:2],(self.uuid,self.dev))
        part["uuid"]="123456789ABCDEF0"
        with self.assertRaises(SystemExit):
            volume(self.owner)
        with self.assertRaises(SystemExit):
            volume(self.owner,change=True)
        self.views[self.public]=(self.dev,True)
        part["mountpoints"]=[str(self.public)]
        self.assertEqual(volume(self.owner,change=True)[0],part["uuid"])
        self.views[self.disk]=(self.dev,False)
        with self.assertRaises(SystemExit):
            volume(self.owner,change=True)


if __name__=="__main__":
    unittest.main()

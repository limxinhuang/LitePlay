"""Offline tests. All state is temporary and all mount/Samba actions are simulated."""
import ast
import contextlib
import base64
import io
import ipaddress
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
from unittest.mock import MagicMock

src = Path(__file__).parent
sys.path.insert(0,str(src/"host"))
import boot

share = (src/"setup-samba.sh").read_text().split("<<'PY'\n",1)[1].rsplit("\nPY",1)[0]
s = type(sys)("share")
sys.modules["share"] = s
exec(compile(share,"share.py","exec"),s.__dict__)
import agent
uuid = "0123456789ABCDEF"
addr = ipaddress.ip_interface("192.168.38.19/24")


class Testing(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        boot.STATE = self.root/"state"
        boot.STATE.mkdir()
        boot.ROOT = self.root/"app"
        boot.ROOT.mkdir()
        (boot.ROOT/"releases").mkdir()
        (boot.release(1)).mkdir()
        boot.save(boot.STATE/"versions.json",dict(current=1,previous=0))

    def constants(self):
        dist = os.environ.get("LITEPLAY_DIST")
        if not dist:
            self.skipTest("set LITEPLAY_DIST")
        dist = Path(dist)
        script = (dist/"install-liteplay.sh").read_text()
        code = script.split("<<'LITEPLAY_INSTALL'\n")[1].rsplit("\nLITEPLAY_INSTALL",1)[0]
        values = {item.targets[0].id:ast.literal_eval(item.value) for item in ast.parse(code).body
                  if isinstance(item,ast.Assign) and isinstance(item.value,ast.Constant)}
        return values,dist

    def test_install(self):
        values,_ = self.constants()
        # Redirect every installer destination and forbid all real commands except OpenSSL.
        fake=self.root/"system"
        fake.mkdir()
        (fake/"service").mkdir()
        def destination(name):
            return {"/run/systemd/system":fake/"service",
                    "/etc/systemd/system/liteplay-host.service":fake/"unit"}[name]
        actual=subprocess.run
        planned=[]
        def command(args,**kw):
            if args[0]=="openssl":
                return actual(args,**kw)
            self.assertEqual(args[0],"systemctl")
            planned.append(args[1:])
        source=(src/"host/install.py").read_text().split("\ntry:\n    install()")[0]
        scope=dict(vars(boot),**values)
        exec(compile(source,"installer","exec"),scope)
        scope["Path"]=destination
        scope["socket"]=MagicMock()
        scope["socket"].gethostname.return_value="pi-server"
        scope["ssl"]=MagicMock()
        scope["ssl"].PEM_cert_to_DER_cert.return_value=b"cert"
        scope["open"]=lambda *_args,**kw:io.StringIO("INSTALL\n")
        scope["platform"]=Mock(machine=lambda:"aarch64")
        scope["shutil"]=Mock(which=lambda _:True)
        scope["pwd"]=Mock(getpwuid=lambda _:SimpleNamespace(pw_uid=1000,pw_gid=1000,pw_dir=str(fake)))
        scope["os"]=Mock(wraps=os)
        scope["os"].environ=os.environ
        scope["os"].getuid.return_value=0
        scope["os"].chown=Mock()
        old=json.dumps(dict(uuid=uuid,path=str(s.public),scan_mode="selected",resume_samba=True))
        s.record=fake/"binding"
        s.record.write_text(json.dumps(dict(uuid=uuid,uid=1000)))
        boot.ROOT.chmod(0o755)
        (boot.ROOT/"releases").chmod(0o755)
        boot.STATE.chmod(0o711)
        (boot.STATE/"versions.json").unlink()
        with patch.dict(os.environ,SUDO_UID="1000"),patch.object(sys,"stdin",io.StringIO()), \
             patch.object(sys,"path",list(sys.path)),contextlib.redirect_stdout(io.StringIO()), \
             patch.object(s,"lan",return_value=addr),patch.object(s,"registered_account"), \
             patch.object(s,"existing_scope",return_value=True),patch.object(subprocess,"run",side_effect=command), \
             patch.object(subprocess,"check_output",return_value=old):
            scope["install"]()
        self.assertTrue(boot.load("ui/admin.json")["Initial"])
        self.assertEqual(boot.load("config.json")["share"],"whole")
        self.assertEqual(boot.load("config.json")["mode"],"selected")
        self.assertEqual((fake/"unit").read_text(),values["UNIT"])
        self.assertEqual(planned,[["daemon-reload"],["enable","--now","unit"]])

    def test_signed_release(self):
        values,dist=self.constants()
        self.assertEqual(values["UNIT"],(src/"host/liteplay-host.service").read_text())
        self.assertEqual(values["BOOT"],(src/"host/boot.py").read_text())
        data = base64.b64decode(values["PACKAGE"])
        self.assertEqual(data,next(dist.glob("*.lpu")).read_bytes())
        (boot.ROOT/"public.pem").write_text(values["PUBLIC"])
        with self.assertRaises(subprocess.CalledProcessError):
            boot.schedule(data[:-1]+bytes([data[-1]^1]))
        self.assertEqual(boot.begin(),1)
        boot.schedule(data)
        candidate = boot.begin()
        self.assertGreater(candidate,1)
        self.assertEqual((boot.release(candidate)/"agent.py").read_text(),(src/"host/agent.py").read_text())
        self.assertEqual((boot.release(candidate)/"share.py").read_text(),share)
        self.assertEqual(boot.begin(),1)  # crash before healthy()
        boot.schedule(data)
        boot.healthy(boot.begin())
        self.assertEqual(boot.begin(),candidate)
        with self.assertRaises(ValueError):
            boot.schedule(data)
        boot.schedule()
        boot.healthy(boot.begin())
        self.assertEqual(boot.begin(),1)
        self.assertEqual(boot.load("versions.json")["previous"],candidate)

    def test_frames(self):
        head=b'{"op":"update","size":4}\n'
        self.assertEqual(agent.read_request(io.BytesIO(head+b"abcd"))[1],b"abcd")
        with self.assertRaises(EOFError):
            agent.read_request(io.BytesIO(head+b"abc"))
        for bad in (b'{"op":"status","size":4}\n',b'{"op":"update","size":60000000}\n'):
            with self.assertRaises(ValueError):
                agent.read_request(io.BytesIO(bad))

    def test_inventory(self):
        part=dict(type="part",uuid=uuid,fstype="ntfs",size=2000000,mountpoints=[None])
        part["maj:min"]="8:1"
        drive=dict(type="disk",tran="usb",children=[part])
        def devices(*rows):
            data=json.dumps(dict(blockdevices=rows))
            with patch.object(agent,"command",return_value=SimpleNamespace(stdout=data)):
                return agent.inventory()
        self.assertIn(uuid,devices(drive))
        self.assertFalse(devices(drive,drive))
        self.assertFalse(devices(dict(drive,tran="mmc")))
        for point in ["/","/boot/firmware","/run/media/something","[SWAP]"]:
            self.assertFalse(devices(dict(drive,children=[part,dict(part,uuid="other",mountpoints=[point])])))
        part["fstype"]="exfat"
        self.assertFalse(devices(drive))

    def test_migration(self):
        for location in [".local/share/liteplay-launcher/disk.json",".config/liteplay/config.json"]:
            path=self.root/location
            path.parent.mkdir(parents=True)
            path.write_text(json.dumps(dict(uuid=uuid,path=str(s.public))))
            result=json.loads(subprocess.check_output([sys.executable,"-I",src/"host/migrate.py"],
                                env={"HOME":str(self.root)}))
            self.assertEqual(result["uuid"],uuid)
            self.assertEqual("legacy_uuid" in result, location.startswith(".local"))

    def test_ffmpeg_consent(self):
        host=object.__new__(agent.Host)
        host.cfg=dict(uuid=uuid)
        host.ffmpeg_install=None
        with patch.object(agent.os,"access",return_value=False),patch.object(agent.subprocess,"Popen") as spawn:
            self.assertEqual(host.action({"op":"ffmpeg-status"},b"")["state"],"missing")
            with self.assertRaises(agent.Refused):
                host.action({"op":"ffmpeg-install"},b"")
            spawn.assert_not_called()
            spawn.return_value.poll.return_value=None
            for _ in range(2):
                self.assertEqual(host.action({"op":"ffmpeg-install","mode":"confirm"},b"")["state"],"installing")
            spawn.assert_called_once()
            self.assertEqual(spawn.call_args.args[0],["/usr/bin/apt-get","-y","--no-install-recommends","--no-remove","install","ffmpeg"])
            spawn.return_value.poll.return_value=1
            self.assertEqual(host.action({"op":"ffmpeg-status"},b"")["state"],"failed")

    def test_receiver_boundary(self):
        host=object.__new__(agent.Host)
        host.cfg=dict(share="off",uuid=uuid)
        host.owner=SimpleNamespace(pw_uid=123)
        host.addr=addr
        host.build=1
        host.receiver=None
        self.assertIsNone(host.move_channel(uuid,"8:1"))
        host.cfg["share"]="media"
        account=SimpleNamespace(pw_name="test",pw_uid=os.getuid(),pw_gid=os.getgid())
        host.account=Mock(return_value=account)
        record=self.root/"binding"
        boot.save(record,dict(uuid=uuid))
        conf=self.root/"smb.conf"
        views={s.public:("8:1",True),s.disk:("8:1",False)}
        managed=Mock(wraps=conf)
        managed.stat.return_value=SimpleNamespace(st_uid=0,st_mode=0o600)
        with patch.multiple(s,record=record,conf=managed,check_volume=Mock(return_value=views)), \
             patch.object(agent,"command",return_value=SimpleNamespace(returncode=0)), \
             patch.object(agent.os,"chown"), patch.object(agent.subprocess,"Popen") as popen:
            config=s.share_config(b"",addr,False)
            conf.write_bytes(config.replace(b"    veto files = /.lpmove-keep/\n    delete veto files = no\n",b""))
            self.assertFalse(s.existing_scope(addr))
            with self.assertRaises(agent.Refused):
                host.move_channel(uuid,"8:1")
            popen.assert_not_called()
            conf.write_bytes(config)
            with host.move_channel(uuid,"8:1") as channel:
                args=popen.call_args
                self.assertEqual(args.args[0][-1],"move-receiver")
                self.assertEqual(args.kwargs["user"],account.pw_uid)
                self.assertEqual(args.kwargs["extra_groups"],[])
                self.assertEqual(args.kwargs["env"]["LITEPLAY_MOVE_SHARE"],"media")
                self.assertNotIn("LITEPLAY_FD",args.kwargs["env"])
                self.assertNotIn(channel.fileno(),args.kwargs["pass_fds"])
                self.assertEqual(len(args.kwargs["pass_fds"]),1)
            host.receiver.poll.return_value=None
            host.receiver.wait.side_effect=subprocess.TimeoutExpired("helper",12)
            with self.assertRaises(agent.Refused):
                host.stop_receiver()
            host.receiver.kill.assert_not_called()
            host.receiver.wait.side_effect=None
            host.stop_receiver()
            self.assertIsNone(host.receiver)
            views[s.disk]=("8:1",True)
            with self.assertRaises(agent.Refused):
                host.move_channel(uuid,"8:1")

    def test_mount_cycle(self):
        cfg=dict(uid=1000,legacy="",uuid="",enabled=False,mode="full",share="off")
        boot.save(boot.STATE/"config.json",cfg)
        s.public=self.root/"read"
        s.disk=self.root/"write"
        s.record=self.root/"record"
        s.public.mkdir()
        owner=SimpleNamespace(pw_uid=1000,pw_gid=1000,pw_dir=str(self.root))
        account=SimpleNamespace(pw_uid=998)
        views={}
        def cmd(*args,**kwargs):
            if args[0]=="umount":
                views.clear()
            return SimpleNamespace(returncode=0,stdout="liteplay-smb:998:test")
        def activate(*args,**kwargs):
            views[s.disk]=("8:1",False)
            views[s.public]=("8:1",True)
        def restore(*args):
            views.pop(s.disk,None)
            views[s.public]=("8:1",True)
        def ensure(*args):
            boot.save(s.record,dict(uid=1000,account=998,uuid=uuid))
        with patch.object(agent,"network",return_value=addr),patch.object(agent.pwd,"getpwuid",return_value=owner), \
             patch.object(agent,"command",side_effect=cmd) as commands, \
             patch.object(agent,"inventory",return_value={uuid:{"dev":"8:1"}}), \
             patch.multiple(s,check_public=Mock(),check_volume=Mock(return_value=views),mounts=lambda:views,
                  activate=activate,restore=restore,registered_account=lambda:account,ensure_account=ensure,
                  prepare_config=Mock(),existing_scope=Mock(return_value=True)):
            host=agent.Host(1)
            host.start=Mock()
            self.assertIn("error",host.handle(dict(op="mount",uuid="../../bad")))
            self.assertIn("error",host.handle(dict(op="exec")))
            self.assertTrue(host.action(dict(op="mount",uuid=uuid),b"")["mounted"])
            self.assertIn("error",host.handle(dict(op="share",mode="whole",uuid=uuid)))
            self.assertIn("error",host.handle(dict(op="smbpassword",secret="invalid-value\nextra")))
            host.action(dict(op="smbpassword",secret="temporary-testing"),b"")
            call=next(c for c in commands.call_args_list if c.args[0]=="smbpasswd")
            self.assertNotIn("temporary-testing",call.args)
            self.assertNotIn("temporary-testing",(boot.STATE/"config.json").read_text())
            self.assertEqual(host.action(dict(op="share",mode="whole",uuid=uuid),b"")["share"],"whole")
            self.assertTrue(s.whole)
            self.assertEqual(s.folder,s.disk)
            host.action(dict(op="share",mode="media",uuid=uuid),b"")
            self.assertFalse(s.whole)
            self.assertEqual(s.folder,s.disk/"Media")
            host.action(dict(op="share",mode="whole",uuid=uuid),b"")
            self.assertEqual(s.folder,s.disk)
            host.action(dict(op="scanmode",mode="selected",uuid=uuid),b"")
            views.clear()
            host=agent.Host(1)
            host.start=Mock()
            self.assertTrue(host.cfg["enabled"])
            self.assertEqual(host.cfg["mode"],"selected")
            host.mount(uuid,resume=True)
            self.assertIn(s.disk,views)
            self.assertEqual(s.folder,s.disk)
            self.assertIn("error",host.handle(dict(op="unmount",uuid="other")))
            self.assertFalse(host.action(dict(op="unmount",uuid=uuid),b"")["mounted"])
            self.assertFalse(boot.load("config.json")["enabled"])
            self.assertNotIn(s.disk,views)


if __name__=="__main__":
    unittest.main()

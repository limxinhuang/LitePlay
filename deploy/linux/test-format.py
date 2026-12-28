"""仅对测试创建的临时普通文件使用 mkfs.ext4，不接触块设备或真实挂载。"""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

class FormatTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        script = Path(__file__).with_name("format-disk.sh").read_text(encoding="utf-8")
        code = script.split("<<'PY'\n",1)[1].split("\nPY\n",1)[0]
        app = {"__name__":"test"}
        exec(compile(code,"format-disk.sh","exec"),app)
        self.app = app
        self.old = "1234567890ABCDEF"
        self.path = self.root / self.old
        self.identity = (self.path, "8:1", 64000000, "USB test")
        self.pub = self.root / "public"
        self.pub.mkdir()
        self.run = Mock()
        self.inspect = Mock(return_value=(self.identity,True))
        app.update(inspect=self.inspect,run=self.run,public=self.pub,by_uuid=self.root)
        self.part = dict(type="part",name="sda1",ro=False,uuid=self.old,fstype="ntfs",
                         mountpoints=[str(self.pub)])
        self.drive = dict(type="disk",tran="usb",ro=False,mountpoints=[None],children=[self.part])

    def check(self,*drives):
        return self.app["inspect_tree"](dict(blockdevices=list(drives)),self.old)

    def test_select_only_original(self):
        self.assertEqual(self.check(self.drive),self.part)
        self.part["mountpoints"] = [None]
        self.assertEqual(self.check(self.drive),self.part)
        for drive in (dict(self.drive,tran="mmc"),dict(self.drive,ro=True),
                      dict(self.drive,children=[self.part,dict(uuid="OTHER")]),
                      dict(self.drive,mountpoints=["/"])):
            with self.assertRaises(SystemExit):
                self.check(drive)
        with self.assertRaises(SystemExit):
            self.check(self.drive,self.drive)

    def test_reject_active_or_already_formatted(self):
        for changes in (dict(mountpoints=["/"]),dict(mountpoints=["/boot/firmware"]),
                        dict(mountpoints=["[SWAP]"]),dict(mountpoints=[str(self.pub),"/media"]),
                        dict(children=[dict(type="crypt")]),dict(fstype="ext4"),
                        dict(uuid="FEDCBA0987654321"),dict(ro=True)):
            with self.assertRaises(SystemExit):
                self.check(dict(self.drive,children=[dict(self.part,**changes)]))

    def test_check_or_cancel(self):
        self.app["convert"](self.old,987,1000,True)
        for response in ("", "FORMAT", "FORMAT 0000"):
            with patch("builtins.input",return_value=response), self.assertRaises(SystemExit):
                self.app["convert"](self.old,987,1000,False)
        self.run.assert_not_called()

    def test_change_after_confirmation(self):
        self.inspect.side_effect = [(self.identity, True), (self.identity, False)]
        with patch("builtins.input",return_value="FORMAT CDEF"),self.assertRaises(SystemExit):
            self.app["convert"](self.old,987,1000,False)
        self.run.assert_not_called()

    def test_change_after_unmount(self):
        self.inspect.side_effect = [(self.identity,True)]*2 + [((self.path,"8:2",0,""),False)]
        with patch("builtins.input",return_value="FORMAT CDEF"),self.assertRaises(SystemExit):
            self.app["convert"](self.old,987,1000,False)
        self.run.assert_called_once_with("umount",str(self.pub))

    def test_image(self):
        # 只准在临时普通文件上执行白名单中的格式化命令。
        with self.path.open("xb") as f:
            f.truncate(64*1024*1024)
        self.inspect.side_effect = [(self.identity,True)]*2 + [(self.identity,False)]
        new = []
        def fake(*args,interactive=False):
            if args[0] == "mkfs.ext4":
                self.assertEqual(args[-1],str(self.path))
                self.assertTrue(self.path.is_file() and not self.path.is_symlink())
                self.assertNotIn("-F",args)
                new.append(args[args.index("-U")+1])
                subprocess.run(args,check=True,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE)
                (self.root/new[0]).symlink_to(self.path)
            elif args[0] == "blkid":
                self.assertEqual(args[-1],str(self.path))
                return subprocess.check_output(args,text=True)
            else:
                self.assertIn(args[0],("umount","udevadm","mount"))
        self.app.update(run=fake,device_number=lambda _: "8:1")
        self.pub.rmdir()
        self.pub.mkdir()
        self.app.update(ensure_empty=Mock())
        with patch("builtins.input",return_value="FORMAT CDEF"),self.assertRaisesRegex(SystemExit,"挂载校验失败"):
            self.app["convert"](self.old,987,1000,False)
        self.assertEqual(self.app["probe"](self.path,"LABEL"),"LitePlay")
        self.assertEqual(self.app["probe"](self.path,"UUID"),new[0])
        info = subprocess.check_output(["debugfs","-R","stat /",str(self.path)],text=True)
        self.assertRegex(info,r"User:\s+987\s+Group:\s+1000")

if __name__ == "__main__":
    unittest.main()

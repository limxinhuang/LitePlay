"""Exercise replacement and failure paths without touching the local release tree."""
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from publish import checksum, publish


class PublishTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name).resolve()
        self.root = self.base / "releases"
        self.source = self.base / "sample"
        self.source.write_bytes(b"initial")

    def send(self, target, *names):
        publish(target, dict.fromkeys(names, self.source), self.root)

    def verify(self):
        files = {p.relative_to(self.root).as_posix(): checksum(p)
                 for p in self.root.rglob("*") if p.is_file() and p.name != "SHA256SUMS"}
        lines = (self.root / "SHA256SUMS").read_text().splitlines()
        self.assertEqual(sorted(lines), sorted(f"{h}  {p}" for p, h in files.items()))

    def test_upgrade_and_shared_folder(self):
        self.send("windows", "LitePlay.exe")
        old = self.root / "Windows/LitePlayMove.exe"
        legacy = self.root / "Windows/LitePlay-Player-x64.zip"
        old.write_bytes(b"old")
        legacy.write_bytes(b"old")
        self.send("android", "LitePlay-0.8.4-android.apk")
        self.source.write_bytes(b"new")
        self.send("windows", "LitePlay.exe")
        self.send("android", "LitePlay-0.9.0-android.apk")
        self.assertFalse((self.root / "Android/LitePlay-0.8.4-android.apk").exists())
        self.assertEqual((self.root / "Windows/LitePlay.exe").read_bytes(), b"new")
        self.assertFalse(legacy.exists())
        self.assertFalse(old.exists())
        self.verify()

    def test_pi_pair_and_unrelated_files(self):
        self.send("pi", "install-liteplay.sh", "LitePlay-2004.lpu")
        private = self.root / "RaspberryPi" / "backup.lpu"
        private.write_bytes(b"keep")
        for n in (2003, 2004):
            with self.assertRaises(ValueError):
                self.send("pi", "install-liteplay.sh", f"LitePlay-{n}.lpu")
        self.send("pi", "install-liteplay.sh", "LitePlay-2005.lpu")
        self.assertFalse((self.root / "RaspberryPi/LitePlay-2004.lpu").exists())
        self.assertEqual(private.read_bytes(), b"keep")
        self.assertNotIn("backup", (self.root / "SHA256SUMS").read_text())

    def test_rollback_on_manifest_failure(self):
        self.send("pi", "install-liteplay.sh", "LitePlay-2004.lpu")
        self.source.write_bytes(b"new")
        replace = Path.replace

        def fail_manifest(src, dst):
            if src.name == "SHA256SUMS":
                raise PermissionError()
            return replace(src, dst)

        with patch.object(Path, "replace", fail_manifest), self.assertRaises(PermissionError):
            self.send("pi", "install-liteplay.sh", "LitePlay-2005.lpu")
        self.assertFalse((self.root / "RaspberryPi/LitePlay-2005.lpu").exists())
        self.assertEqual((self.root / "RaspberryPi/install-liteplay.sh").read_bytes(), b"initial")
        self.assertTrue((self.root / "RaspberryPi/LitePlay-2004.lpu").exists())
        self.verify()

    def test_invalid_package(self):
        self.send("windows", "LitePlay.exe")
        self.source.write_bytes(b"")
        with self.assertRaises(ValueError):
            self.send("windows", "LitePlay.exe")
        with self.assertRaises(ValueError):
            self.send("windows", "../LitePlay.exe")
        self.verify()


if __name__ == "__main__":
    unittest.main()

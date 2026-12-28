"""Executed as the original user, never as root."""
import json
import os
from pathlib import Path
import select
import signal

home = Path.home()
launcher = home/".local/share/liteplay-launcher"
cfg = home/".config/liteplay/config.json"
old = launcher/"disk.json"
if cfg.is_file():
    data = json.loads(cfg.read_bytes())
elif old.is_file():
    data = json.loads(old.read_bytes())
    data.update(legacy_uuid=data["uuid"], legacy_path=data["path"])
else:
    data = {}
state = launcher/"process.json"
if state.is_file():
    info = json.loads(state.read_bytes())
    pid = info["pid"]
    if type(pid) == int and pid > 1:
        try:
            fd = os.pidfd_open(pid)
            proc = Path("/proc")/str(pid)
            exe = Path(os.readlink(proc/"exe"))
            start = (proc/"stat").read_text().rsplit(")", 1)[1].split()[19]
            if (exe.parent == launcher and exe.name.startswith("liteplay-")
                    and str(exe) == info["exe"] and start == info["start"]):
                signal.pidfd_send_signal(fd, signal.SIGTERM)
                if not select.select([fd], [], [], 12)[0]:
                    raise SystemExit("旧进程仍在运行，请暂停播放后重试。")
        except (FileNotFoundError, ProcessLookupError, PermissionError):
            pass
print(json.dumps(data))

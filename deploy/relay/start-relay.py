"""Manually start the single test relay. Does not create users or system services."""
import os
from pathlib import Path
import pwd
import grp
import socket
import stat
import subprocess
import sys
import time

root = Path("/opt/liteplay-relay")
uid = 53471


def running():
    try:
        pid = int((root/"relay.pid").read_text())
        proc = Path("/proc")/str(pid)
        return proc.stat().st_uid == uid and (proc/"comm").read_text().strip()=="liteplay-relay"
    except (ValueError, OSError):
        return False


def start():
    if os.getuid() or sys.argv[1:] not in ([],["status"]):
        sys.exit("Run as administrator with no arguments or status")
    if running():
        print("LitePlay Relay process is running")
        return
    if sys.argv[1:]:
        sys.exit("LitePlay Relay process is not running")
    for path in (root,root/"liteplay-relay",root/"broker.json"):
        info=path.lstat()
        check=stat.S_ISDIR if path==root else stat.S_ISREG
        if info.st_uid or not check(info.st_mode) or info.st_mode & (0o077 if path.name=="broker.json" else 0o022):
            sys.exit("Unexpected permissions")
    for find in (pwd.getpwuid,grp.getgrgid):
        try:
            find(uid)
        except KeyError:
            continue
        sys.exit("Relay identity unavailable")
    if any(p.name.isdigit() and p.stat().st_uid==uid for p in Path("/proc").iterdir() if p.exists()):
        sys.exit("Relay identity busy")
    with socket.socket() as probe:
        # Match Go's listener on Linux so a restart can reuse TIME_WAIT sockets.
        # An existing listener still prevents this bind (no SO_REUSEPORT).
        probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        probe.bind(("0.0.0.0",7099))
    cpu=str(max(os.sched_getaffinity(0)))
    os.umask(0o077)
    args=["/usr/bin/setpriv","--reuid="+str(uid),"--regid="+str(uid),"--clear-groups",
          "--no-new-privs","--bounding-set=-all","/usr/bin/prlimit","--core=0:0","--nofile=128:128",
          "/usr/bin/taskset","-c",cpu,str(root/"liteplay-relay")]
    with (root/"broker.json").open("rb") as credentials:
        proc=subprocess.Popen(args,cwd=root,start_new_session=True,stdin=credentials,
                              stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,
                              env={"GOMAXPROCS":"1","GOMEMLIMIT":"96MiB"})
    time.sleep(1)
    if proc.poll() is not None:
        sys.exit("Relay could not start")
    (root/"relay.pid").write_text(str(proc.pid))
    print("LitePlay Relay started on TCP 7099")


if __name__=="__main__":
    start()

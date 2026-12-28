"""Manually start the single test relay. Does not create users or system services."""
import os
from pathlib import Path
import pwd
import grp
import signal
import socket
import stat
import subprocess
import sys
import time

root = Path(__file__).resolve().parent
allowed = {Path("/opt/liteplay-relay"), Path("/opt/liteplay-relay-2002")}
uid = 53471
port = 18083 if root.name == 'liteplay-relay-2002' else 7099


def running():
    try:
        pid = int((root/"relay.pid").read_text())
        proc = Path("/proc")/str(pid)
        return (pid > 1 and proc.stat().st_uid == uid and
                (proc/"comm").read_text().strip()=="liteplay-relay" and
                (proc/"exe").samefile(root/"liteplay-relay"))
    except (ValueError, OSError):
        return False


def stop_candidate():
    if root != Path("/opt/liteplay-relay-2002") or not running():
        sys.exit("No verified candidate running")
    pid = int((root/"relay.pid").read_text())
    fd = os.pidfd_open(pid)
    try:
        if not running() or pid != int((root/"relay.pid").read_text()):
            sys.exit("Candidate changed")
        signal.pidfd_send_signal(fd, signal.SIGTERM)
        for _ in range(50):
            if not running():
                print("Candidate stopped")
                return
            time.sleep(0.1)
        sys.exit("Still running; no forced stop")
    finally:
        os.close(fd)


def start():
    if root not in allowed or os.getuid() or sys.argv[1:] not in ([],["status"],["stop-candidate"]):
        sys.exit("Run from a managed directory with no arguments, status or stop-candidate")
    if sys.argv[1:] == ["stop-candidate"]:
        stop_candidate()
        return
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
    if os.path.lexists(root/"relay.pid"):
        info = (root/"relay.pid").lstat()
        if info.st_uid or not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_mode & 0o077:
            sys.exit("Unexpected PID file")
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
        probe.bind(("0.0.0.0",port))
    cpu=str(max(os.sched_getaffinity(0)))
    os.umask(0o077)
    args=["/usr/bin/setpriv","--reuid="+str(uid),"--regid="+str(uid),"--clear-groups",
          "--no-new-privs","--bounding-set=-all","/usr/bin/prlimit","--core=0:0","--nofile=128:128",
          "/usr/bin/taskset","-c",cpu,str(root/"liteplay-relay")]
    if port != 7099:
        args.extend(["-port",str(port)])
    with (root/"broker.json").open("rb") as credentials:
        proc=subprocess.Popen(args,cwd=root,start_new_session=True,stdin=credentials,
                              stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,
                              env={"GOMAXPROCS":"1","GOMEMLIMIT":"96MiB"})
    time.sleep(1)
    if proc.poll() is not None:
        sys.exit("Relay could not start")
    (root/"relay.pid").write_text(str(proc.pid))
    print(f"LitePlay Relay started on TCP {port}")


if __name__=="__main__":
    start()

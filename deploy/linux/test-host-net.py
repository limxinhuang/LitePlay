"""Run only as root under unshare --net, with 192.168.38.19/24 on lo."""
import hashlib
import http.client
import json
import os
from pathlib import Path
import shutil
import socket
import ssl
import subprocess
import sys
from types import SimpleNamespace
import tempfile
import threading

sys.path.insert(0,str(Path(__file__).parent))
from importlib import import_module
tests=import_module("test-host")
agent,boot=tests.agent,tests.boot
ip=str(tests.addr.ip)
assert os.getuid()==0 and socket.if_nameindex()==[(1,"lo")]
assert os.readlink("/proc/self/ns/net")!=os.readlink("/proc/1/ns/net")


def run(root,binary):
    root.chmod(0o755)
    boot.STATE=root
    boot.ROOT=root
    app=boot.release(1)
    app.mkdir(parents=True)
    app.chmod(0o755)
    app.parent.chmod(0o755)
    shutil.copyfile(binary,app/"liteplay")
    (app/"liteplay").chmod(0o755)
    for d in ("ui","media","data"):
        (root/d).mkdir()
        os.chown(root/d,65534,65534)
    subprocess.run(["openssl","req","-x509","-newkey","ec","-pkeyopt","ec_paramgen_curve:P-256",
        "-nodes","-days","1","-subj","/CN=test","-addext","subjectAltName=IP:"+ip+",DNS:"+socket.gethostname().split(".")[0]+".local",
        "-keyout",root/"key.pem","-out",root/"cert.pem"],check=True)
    os.chown(root/"key.pem",65534,65534)
    (root/"cert.pem").chmod(0o644)
    salt=os.urandom(16)
    boot.save(root/"ui/admin.json",dict(Salt=salt.hex(),Hash=hashlib.pbkdf2_hmac("sha256",b"test-only-password",salt,600000).hex(),Initial=False))
    os.chown(root/"ui/admin.json",65534,65534)
    h=agent.Host.__new__(agent.Host)
    h.build=1
    h.owner=SimpleNamespace(pw_dir=str(root),pw_uid=65534,pw_gid=65534,pw_name="nobody")
    h.ip=ip
    h.addr=tests.addr
    parent,child=socket.socketpair()
    proc=h.spawn(["console",ip],child)
    child.close()
    player=None
    try:
        assert agent.reachable(ip,8443,proc,tls=True)
        player=h.spawn(["-media",str(root/"media"),"-data",str(root/"data"),"-lan",ip,"-control","-hosted"])
        assert agent.reachable(ip,8080,player)
        lan=http.client.HTTPConnection(ip,8080,timeout=10)
        lan.request("GET","/admin/")
        redirect=lan.getresponse()
        assert redirect.status==303 and redirect.getheader("Location")=="https://"+ip+":8443/"
        redirect.read()
        lan.request("GET","/admin/api/overview")
        assert lan.getresponse().status==403
        lan.close()
        client=http.client.HTTPSConnection(ip,8443,timeout=10,context=ssl.create_default_context(cafile=str(root/"cert.pem")))
        cookies=[]
        def call(path,data,status):
            headers={"X-LitePlay":"1","Origin":"https://"+ip+":8443","Cookie":"; ".join(cookies)}
            client.request("GET" if data is None else "POST",path,None if data is None else json.dumps(data),headers)
            res=client.getresponse()
            result=res.read()
            assert res.status==status,(path,res.status)
            if res.getheader("Set-Cookie"):
                cookies.append(res.getheader("Set-Cookie").split(";")[0])
            return result
        def reply():
            with parent.makefile("rb") as stream:
                q,data=agent.read_request(stream)
                assert q["op"]=="status" and not data
                parent.sendall(b'{"ok":true}\n')
        t=threading.Thread(target=reply,daemon=True)
        t.start()
        call("/host/login",{"password":"test-only-password"},200)
        assert json.loads(call("/host/status",{},200))["ok"]
        call("/host/media",{},204)
        assert json.loads(call("/admin/api/overview",None,200))["lan"]==ip+":8080"
        call("/admin/api/pair",{},200)
        call("/host/logout",{},204)
        call("/admin/api/overview",None,401)
        client.close()
        print("PASS isolated Linux console + worker, TLS, IPC, admin, pairing, logout")
    finally:
        agent.stop(proc)
        agent.stop(player)
        parent.close()


with tempfile.TemporaryDirectory() as tmp:
    run(Path(tmp),sys.argv[1])

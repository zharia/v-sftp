#!/usr/bin/env python3
import csv,hashlib,json,os,pathlib,shlex,statistics,subprocess,tempfile,time
key=os.environ["BENCH_SSH_KEY"]; out=pathlib.Path(os.environ.get("BENCH_RESULTS","sftp-storage-comparison")); out.mkdir(parents=True,exist_ok=True)
repeats=int(os.environ.get("BENCH_REPEATS","3")); buf=int(os.environ.get("SFTP_BUFFER",str(256*1024))); req=int(os.environ.get("SFTP_REQUESTS","64"))
sizes=[4096,1048576,8388608,33554432]
targets=[("v-sftp-sqlite","127.0.0.1",2022,"bench"),("openssh-filesystem","127.0.0.1",2222,"sftpbench")]
opts=["-i",key,"-oBatchMode=yes","-oIdentitiesOnly=yes","-oStrictHostKeyChecking=no","-oUserKnownHostsFile=/dev/null","-oLogLevel=ERROR","-oCompression=no"]
def sha(p):
 h=hashlib.sha256()
 with open(p,"rb") as f:
  for b in iter(lambda:f.read(1048576),b""): h.update(b)
 return h.hexdigest()
def sftp(host,port,user,commands):
 with tempfile.NamedTemporaryFile("w",delete=False) as f: f.write("\n".join(commands)+"\n"); batch=f.name
 cmd=["sftp","-q","-b",batch,"-P",str(port),"-B",str(buf),"-R",str(req),*opts,f"{user}@{host}"]
 start=time.perf_counter()
 try: p=subprocess.run(cmd,text=True,capture_output=True,timeout=600)
 finally: os.unlink(batch)
 elapsed=time.perf_counter()-start
 if p.returncode: raise RuntimeError(f"SFTP failed for {user}@{host}:{port} using {commands!r} (exit {p.returncode}):\\nstdout: {p.stdout}\\nstderr: {p.stderr}")
 return elapsed
samples=[]; summary=[]
with tempfile.TemporaryDirectory() as td:
 root=pathlib.Path(td)
 for size in sizes:
  src=root/f"payload-{size}"; block=hashlib.sha256(f"payload-{size}".encode()).digest()
  with src.open("wb") as f:
   left=size
   while left: part=block[:min(left,len(block))]; f.write(part); left-=len(part)
  expected=sha(src)
  for name,host,port,user in targets:
   ups=[]; dns=[]; uts=[]; dts=[]
   for i in range(1,repeats+1):
    remote=f"bench-{size}-{i}.bin"; u=sftp(host,port,user,[f"put {shlex.quote(str(src))} {remote}"])
    dst=root/f"download-{name}-{size}-{i}"; d=sftp(host,port,user,[f"get {remote} {shlex.quote(str(dst))}"])
    if sha(dst)!=expected: raise RuntimeError(f"checksum mismatch: {name}, {size} bytes")
    dst.unlink(); ur=size/u/1048576; dr=size/d/1048576
    ups.append(ur); dns.append(dr); uts.append(u); dts.append(d)
    samples.append({"backend":name,"size_bytes":size,"iteration":i,"upload_seconds":round(u,6),"upload_mib_s":round(ur,3),"download_seconds":round(d,6),"download_mib_s":round(dr,3),"sha256_verified":True,"buffer_bytes":buf,"outstanding_requests":req})
   summary.append({"backend":name,"size_bytes":size,"repeats":repeats,"upload_median_seconds":statistics.median(uts),"upload_median_mib_s":statistics.median(ups),"download_median_seconds":statistics.median(dts),"download_median_mib_s":statistics.median(dns)})
   print(f"{name:20s} {size:>10,d} B upload {statistics.median(ups):8.2f} MiB/s download {statistics.median(dns):8.2f} MiB/s",flush=True)
with (out/"raw.csv").open("w",newline="") as f:
 w=csv.DictWriter(f,fieldnames=list(samples[0])); w.writeheader(); w.writerows(samples)
with (out/"summary.json").open("w") as f:
 json.dump({"method":"OpenSSH sftp client; v-sftp SQLite vs OpenSSH internal-sftp filesystem","client":{"buffer_bytes":buf,"outstanding_requests":req,"compression":False},"repeats":repeats,"summaries":summary,"notes":["Fresh SSH/SFTP session per transfer; timings include handshake and subsystem startup.","Both servers share runner, kernel, backing volume and page cache.","v-sftp stores metadata and 32 KiB chunks in SQLite; OpenSSH writes ordinary files.","All downloaded payloads are SHA-256 verified.","CI measurements are comparative, not production SLAs."]},f,indent=2)
print(f"Reports: {out}/raw.csv and {out}/summary.json")

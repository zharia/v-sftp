//go:build sftpbench && linux && cgo

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

)

// These benchmarks exercise a real loopback TCP connection, SSH transport,
// SFTP framing and the selected V-SFTP storage adapter. The V-SFTP server runs
// in a separate process so allocation measurements include only the client process.
var benchmarkWorkspaceSequence atomic.Uint64

type sftpBenchmarkServer struct {
	address string
	config  *ssh.ClientConfig
	close   func()
}

func startSFTPBenchmarkServer(b *testing.B) *sftpBenchmarkServer {
	b.Helper()
	// Setting SFTP_BENCH_TARGET switches the identical client workload to an
	// externally managed SFTP server (the benchmark workflow uses OpenSSH).
	// The benchmark client, payloads and operation sequence remain unchanged.
	if target := os.Getenv("SFTP_BENCH_TARGET"); target != "" {
		keyPath := os.Getenv("SFTP_BENCH_KEY")
		user := os.Getenv("SFTP_BENCH_USER")
		if keyPath == "" || user == "" { b.Fatal("SFTP_BENCH_KEY and SFTP_BENCH_USER are required with SFTP_BENCH_TARGET") }
		keyBytes, err := os.ReadFile(keyPath)
		if err != nil { b.Fatal(err) }
		privateKey, err := ssh.ParsePrivateKey(keyBytes)
		if err != nil { b.Fatal(err) }
		return &sftpBenchmarkServer{
			address: target,
			config: &ssh.ClientConfig{User:user, Auth:[]ssh.AuthMethod{ssh.PublicKeys(privateKey)}, HostKeyCallback:ssh.InsecureIgnoreHostKey(), Timeout:5*time.Second},
			close: func(){},
		}
	}
	return startIsolatedSFTPBenchmarkServer(b)
}

func (s *sftpBenchmarkServer) client(b *testing.B) (*ssh.Client, *sftp.Client) {
	b.Helper()
	sshClient, err := ssh.Dial("tcp", s.address, s.config)
	if err != nil { b.Fatal(err) }
	client, err := sftp.NewClient(sshClient)
	if err != nil { _ = sshClient.Close(); b.Fatal(err) }
	return sshClient, client
}

func benchmarkWorkspace(b *testing.B, client *sftp.Client) string {
	b.Helper()
	name := fmt.Sprintf("benchmark-%d-%d", time.Now().UnixNano(), benchmarkWorkspaceSequence.Add(1))
	if err := client.Mkdir(name); err != nil {
		b.Fatalf("create isolated benchmark workspace %q: %v", name, err)
	}
	return name
}

// V-SFTP's successful CLOSE is the durable publication boundary. OpenSSH
// internal-sftp does not fsync on CLOSE, so explicitly request its fsync
// extension for the external baseline only.
func benchmarkSync(b *testing.B, file *sftp.File) {
	b.Helper()
	if os.Getenv("SFTP_BENCH_TARGET") == "" {
		return
	}
	if err := file.Sync(); err != nil {
		b.Fatalf("fsync external SFTP file: %v", err)
	}
}

func benchmarkPayload(size int) []byte {
	payload := make([]byte, size)
	for i := range payload { payload[i] = byte((i*31 + 17) % 251) }
	return payload
}

func BenchmarkSFTPTransfer(b *testing.B) {
	for _, size := range []struct{name string; bytes int}{
		{"4KiB",4<<10}, {"64KiB",64<<10}, {"1MiB",1<<20}, {"16MiB",16<<20},
	} {
		payload := benchmarkPayload(size.bytes)
		b.Run("upload/"+size.name, func(b *testing.B) {
			server := startSFTPBenchmarkServer(b)
			sshClient, client := server.client(b)
			defer sshClient.Close(); defer client.Close()
			workspace := benchmarkWorkspace(b, client)
			b.SetBytes(int64(len(payload))); b.ReportAllocs(); b.ResetTimer()
			for i:=0;i<b.N;i++ {
				file,err:=client.Create(path.Join(workspace,"upload.bin")); if err!=nil { b.Fatal(err) }
				if n,err:=io.Copy(file,bytes.NewReader(payload));err!=nil||n!=int64(len(payload)){b.Fatalf("upload bytes=%d err=%v",n,err)}
				benchmarkSync(b,file)
				if err:=file.Close();err!=nil{b.Fatal(err)}
			}
		})
		b.Run("download/"+size.name, func(b *testing.B) {
			server := startSFTPBenchmarkServer(b)
			sshClient, client := server.client(b)
			defer sshClient.Close(); defer client.Close()
			workspace := benchmarkWorkspace(b, client)
			file,err:=client.Create(path.Join(workspace,"download.bin"));if err!=nil{b.Fatal(err)}
			if _,err:=io.Copy(file,bytes.NewReader(payload));err!=nil{b.Fatal(err)}
			benchmarkSync(b,file)
			if err:=file.Close();err!=nil{b.Fatal(err)}
			b.SetBytes(int64(len(payload)));b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{
				remote,err:=client.Open(path.Join(workspace,"download.bin"));if err!=nil{b.Fatal(err)}
				n,err:=io.Copy(io.Discard,remote);if err!=nil||n!=int64(len(payload)){b.Fatalf("download bytes=%d err=%v",n,err)}
				if err:=remote.Close();err!=nil{b.Fatal(err)}
			}
		})
	}
}

func BenchmarkSFTPMetadata(b *testing.B) {
	server:=startSFTPBenchmarkServer(b)
	sshClient,client:=server.client(b)
	defer sshClient.Close();defer client.Close()
	workspace := benchmarkWorkspace(b, client)
	if err:=client.Mkdir(path.Join(workspace,"directory"));err!=nil{b.Fatalf("create metadata directory: %v",err)}
	b.ReportAllocs();b.ResetTimer()
	for i:=0;i<b.N;i++{
		name:=path.Join(workspace,"directory",fmt.Sprintf("item-%d",i))
		file,err:=client.Create(name);if err!=nil{b.Fatal(err)}
		if _,err:=file.Write([]byte("metadata fixture"));err!=nil{b.Fatal(err)}
		benchmarkSync(b,file)
		if err:=file.Close();err!=nil{b.Fatal(err)}
		if _,err:=client.Stat(name);err!=nil{b.Fatal(err)}
		if err:=client.Rename(name,name+".renamed");err!=nil{b.Fatal(err)}
		if err:=client.Remove(name+".renamed");err!=nil{b.Fatal(err)}
	}
}

func BenchmarkSFTPRandomOffsetWrite(b *testing.B) {
	server:=startSFTPBenchmarkServer(b)
	sshClient,client:=server.client(b)
	defer sshClient.Close();defer client.Close()
	workspace := benchmarkWorkspace(b, client)
	payload:=benchmarkPayload(1<<20)
	file,err:=client.Create(path.Join(workspace,"random.bin"));if err!=nil{b.Fatal(err)}
	if _,err:=io.Copy(file,bytes.NewReader(payload));err!=nil{b.Fatal(err)}
	if err:=file.Close();err!=nil{b.Fatal(err)}
	patch:=[]byte("random-offset-patch")
	b.SetBytes(int64(len(patch)));b.ReportAllocs();b.ResetTimer()
	for i:=0;i<b.N;i++{
		remote,err:=client.OpenFile(path.Join(workspace,"random.bin"),os.O_RDWR);if err!=nil{b.Fatal(err)}
		offset:=int64((i*7919)%(len(payload)-len(patch)))
		if n,err:=remote.WriteAt(patch,offset);err!=nil||n!=len(patch){b.Fatalf("random write n=%d err=%v",n,err)}
		benchmarkSync(b,remote)
		if err:=remote.Close();err!=nil{b.Fatal(err)}
	}
}

func BenchmarkSFTPAppend(b *testing.B) {
	server:=startSFTPBenchmarkServer(b)
	sshClient,client:=server.client(b)
	defer sshClient.Close();defer client.Close()
	workspace := benchmarkWorkspace(b, client)
	file,err:=client.Create(path.Join(workspace,"append.log"));if err!=nil{b.Fatal(err)}
	if err:=file.Close();err!=nil{b.Fatal(err)}
	record:=[]byte("append-record-0123456789\n")
	b.SetBytes(int64(len(record)));b.ReportAllocs();b.ResetTimer()
	for i:=0;i<b.N;i++{
		remote,err:=client.OpenFile(path.Join(workspace,"append.log"),os.O_WRONLY|os.O_APPEND);if err!=nil{b.Fatal(err)}
		if n,err:=remote.Write(record);err!=nil||n!=len(record){b.Fatalf("append n=%d err=%v",n,err)}
		benchmarkSync(b,remote)
		if err:=remote.Close();err!=nil{b.Fatal(err)}
	}
}

func BenchmarkSFTPConcurrentUpload(b *testing.B) {
	server:=startSFTPBenchmarkServer(b)
	payload:=benchmarkPayload(64<<10)
	workspace := ""
	if err:=func()error{sshClient,client:=server.client(b);defer sshClient.Close();defer client.Close();workspace=benchmarkWorkspace(b, client);return client.Mkdir(path.Join(workspace,"parallel"))}();err!=nil{b.Fatal(err)}
	var sequence atomic.Uint64
	// RunParallel otherwise creates only GOMAXPROCS workers. With the benchmark
	// matrix's -cpu=1,2 that caps this workload at one or two clients and makes
	// the commit coordinator's maximum batch size look artificially bounded.
	// Exercise 8 and 16 simultaneous SFTP clients instead.
	b.SetParallelism(8)
	b.SetBytes(int64(len(payload)));b.ReportAllocs();b.ResetTimer()
	b.RunParallel(func(pb *testing.PB){
		sshClient,client,err:=dialSFTPBenchmarkClient(server)
		if err!=nil{b.Errorf("dial benchmark client: %v",err);return}
		defer sshClient.Close();defer client.Close()
		for pb.Next(){
			name:=path.Join(workspace,"parallel",fmt.Sprintf("item-%d",sequence.Add(1)))
			file,err:=client.Create(name);if err!=nil{b.Errorf("create: %v",err);return}
			if n,err:=io.Copy(file,bytes.NewReader(payload));err!=nil||n!=int64(len(payload)){b.Errorf("upload n=%d err=%v",n,err);return}
			benchmarkSync(b,file)
			if err:=file.Close();err!=nil{b.Errorf("close: %v",err);return}
		}
	})
}

func dialSFTPBenchmarkClient(server *sftpBenchmarkServer) (*ssh.Client,*sftp.Client,error) {
	sshClient,err:=ssh.Dial("tcp",server.address,server.config)
	if err!=nil{return nil,nil,err}
	client,err:=sftp.NewClient(sshClient)
	if err!=nil{_ = sshClient.Close();return nil,nil,err}
	return sshClient,client,nil
}


// BenchmarkSFTPDirectoryList isolates the directory-listing path with enough
// entries to expose per-child document fetches. Fixture creation is outside
// the timed region and the same workload runs against v-sftp and OpenSSH.
func BenchmarkSFTPDirectoryList(b *testing.B) {
	server := startSFTPBenchmarkServer(b)
	sshClient, client := server.client(b)
	defer sshClient.Close()
	defer client.Close()

	workspace := benchmarkWorkspace(b, client)
	directory := path.Join(workspace, "listing")
	if err := client.Mkdir(directory); err != nil {
		b.Fatalf("create listing directory: %v", err)
	}
	const entryCount = 256
	for i := 0; i < entryCount; i++ {
		name := path.Join(directory, fmt.Sprintf("entry-%04d.dat", i))
		file, err := client.Create(name)
		if err != nil {
			b.Fatalf("create listing fixture %q: %v", name, err)
		}
		if _, err := file.Write([]byte("x")); err != nil {
			_ = file.Close()
			b.Fatalf("write listing fixture %q: %v", name, err)
		}
		benchmarkSync(b,file)
		if err := file.Close(); err != nil {
			b.Fatalf("close listing fixture %q: %v", name, err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, err := client.ReadDir(directory)
		if err != nil {
			b.Fatalf("list %d-entry directory: %v", entryCount, err)
		}
		if len(entries) != entryCount {
			b.Fatalf("listed %d entries, want %d", len(entries), entryCount)
		}
	}
}

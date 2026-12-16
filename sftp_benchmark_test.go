//go:build sftpbench

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// These benchmarks exercise a real loopback TCP connection, SSH transport,
// SFTP request framing and the Couchbase Lite storage adapter. They are not
// storage-only microbenchmarks and do not include WAN latency.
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
	root := b.TempDir()
	engine, err := cblstorage.Open(root+"/storage", "sftp-benchmark")
	if err != nil { b.Fatal(err) }
	user := &User{ID: 1, Username: "benchmark", Perms: PermRead|PermList|PermWrite|PermDelete}
	filesystem := engine.ForUser(user.ID)
	if err := filesystem.EnsureRoot(context.Background()); err != nil { _ = engine.Close(); b.Fatal(err) }

	_, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { _ = engine.Close(); b.Fatal(err) }
	clientSigner, err := ssh.NewSignerFromKey(clientPrivate)
	if err != nil { _ = engine.Close(); b.Fatal(err) }
	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { _ = engine.Close(); b.Fatal(err) }
	hostSigner, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil { _ = engine.Close(); b.Fatal(err) }

	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != user.Username || !bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
			return nil, os.ErrPermission
		}
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}}
	serverConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { _ = engine.Close(); b.Fatal(err) }

	var sessions sync.WaitGroup
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			conn, err := listener.Accept()
			if err != nil { return }
			sessions.Add(1)
			go func(conn net.Conn) {
				defer sessions.Done()
				defer conn.Close()
				sshConn, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
				if err != nil { return }
				defer sshConn.Close()
				go ssh.DiscardRequests(requests)
				var channelsWG sync.WaitGroup
				for newChannel := range channels {
					if newChannel.ChannelType() != "session" {
						_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel")
						continue
					}
					channel, channelRequests, err := newChannel.Accept()
					if err != nil { continue }
					channelsWG.Add(1)
					go func() {
						defer channelsWG.Done()
						defer channel.Close()
						for request := range channelRequests {
							if request.Type != "subsystem" {
								_ = request.Reply(false, nil)
								continue
							}
							var payload struct{ Name string }
							if err := ssh.Unmarshal(request.Payload, &payload); err != nil || payload.Name != "sftp" {
								_ = request.Reply(false, nil)
								continue
							}
							if err := request.Reply(true, nil); err != nil { return }
							handler := &SftpHandler{user:user, logger:zap.NewNop().Sugar(), fs:filesystem}
							server := sftp.NewRequestServer(channel, sftp.Handlers{FileGet:handler, FilePut:handler, FileCmd:handler, FileList:handler})
							_ = server.Serve()
							_ = server.Close()
							return
						}
					}()
				}
				channelsWG.Wait()
			}(conn)
		}
	}()

	config := &ssh.ClientConfig{
		User:user.Username,
		Auth:[]ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
		HostKeyCallback:ssh.InsecureIgnoreHostKey(), // ephemeral, in-process benchmark host key
		Timeout:5*time.Second,
	}
	result := &sftpBenchmarkServer{address:listener.Addr().String(), config:config}
	result.close = func() {
		_ = listener.Close()
		select { case <-stopped: case <-time.After(5*time.Second): b.Errorf("benchmark SSH accept loop did not stop") }
		sessions.Wait()
		if err := engine.Close(); err != nil { b.Errorf("close benchmark Couchbase Lite engine: %v", err) }
	}
	b.Cleanup(result.close)
	return result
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
		if err:=remote.Close();err!=nil{b.Fatal(err)}
	}
}

func BenchmarkSFTPConcurrentUpload(b *testing.B) {
	server:=startSFTPBenchmarkServer(b)
	payload:=benchmarkPayload(64<<10)
	workspace := ""
	if err:=func()error{sshClient,client:=server.client(b);defer sshClient.Close();defer client.Close();workspace=benchmarkWorkspace(b, client);return client.Mkdir(path.Join(workspace,"parallel"))}();err!=nil{b.Fatal(err)}
	var sequence atomic.Uint64
	b.SetBytes(int64(len(payload)));b.ReportAllocs();b.ResetTimer()
	b.RunParallel(func(pb *testing.PB){
		sshClient,client,err:=dialSFTPBenchmarkClient(server)
		if err!=nil{b.Errorf("dial benchmark client: %v",err);return}
		defer sshClient.Close();defer client.Close()
		for pb.Next(){
			name:=path.Join(workspace,"parallel",fmt.Sprintf("item-%d",sequence.Add(1)))
			file,err:=client.Create(name);if err!=nil{b.Errorf("create: %v",err);return}
			if n,err:=io.Copy(file,bytes.NewReader(payload));err!=nil||n!=int64(len(payload)){b.Errorf("upload n=%d err=%v",n,err);return}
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

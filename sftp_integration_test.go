//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

func testSFTPFilesystem(t *testing.T) storage.Filesystem {
	t.Helper()
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir: privateTestStorageDir(t)})
	if err != nil { t.Fatal(err) }
	filesystem, err := manager.ForUser(context.Background(), 1)
	if err != nil { _ = manager.Close(); t.Fatal(err) }
	t.Cleanup(func() {
		if err := manager.Close(); err != nil { t.Errorf("close CompactFS test manager: %v", err) }
	})
	return filesystem
}

func startSFTPProtocolPair(t *testing.T, handler *SftpHandler) *sftp.Client {
	t.Helper()
	clientConn,serverConn:=net.Pipe()
	server:=sftp.NewRequestServer(&abortOnDisconnectConn{ReadWriteCloser:serverConn,handler:handler},sftp.Handlers{FileGet:handler,FilePut:handler,FileCmd:handler,FileList:handler},sftp.WithRSAllocator())
	done:=make(chan error,1)
	go func(){err:=server.Serve();_ = server.Close();done<-err}()
	client,err:=sftp.NewClientPipe(clientConn,clientConn)
	if err!=nil{_ = clientConn.Close();_ = serverConn.Close();t.Fatalf("start SFTP client: %v",err)}
	t.Cleanup(func(){_ = client.Close();_ = clientConn.Close();select{case<-done:case<-time.After(5*time.Second):t.Error("SFTP server did not stop")}})
	return client
}

func TestSFTPProtocolCompactFSUploadDownloadAndNamespaceOperations(t *testing.T) {
	filesystem:=testSFTPFilesystem(t)
	metrics:=newRuntimeMetrics()
	handler:=&SftpHandler{user:&User{Username:"protocol-user",Perms:PermRead|PermList|PermWrite|PermDelete},logger:zap.NewNop().Sugar(),fs:filesystem,metrics:metrics}
	client:=startSFTPProtocolPair(t,handler)
	if err:=client.Mkdir("protocol");err!=nil{t.Fatal(err)}
	directoryInfo, err := client.Stat("protocol")
	if err != nil || directoryInfo.Mode().Perm() != 0755 {
		t.Fatalf("default SFTP directory mode=%v err=%v, want 0755", directoryInfo, err)
	}
	if err := client.Chmod("protocol", 0700); err != nil {
		t.Fatalf("chmod directory through SFTP: %v", err)
	}
	directoryInfo, err = client.Stat("protocol")
	if err != nil || directoryInfo.Mode().Perm() != 0700 {
		t.Fatalf("SFTP directory chmod mode=%v err=%v, want 0700", directoryInfo, err)
	}
	if _,err:=client.OpenFile("protocol/missing.bin",os.O_WRONLY);err==nil{t.Fatal("open without O_CREATE created a missing file")}
	payload:=bytes.Repeat([]byte("sftp-protocol-acceptance-"),8192)
	remote,err:=client.Create("protocol/upload.bin");if err!=nil{t.Fatal(err)}
	if n,err:=remote.Write(payload);err!=nil||n!=len(payload){t.Fatalf("upload write=%d err=%v",n,err)}
	if err:=remote.Close();err!=nil{t.Fatal(err)}
	if got:=metrics.sftpWriteBytes.Load();got!=uint64(len(payload)){t.Fatalf("SFTP write-byte metric=%d, want %d",got,len(payload))}
	if got:=metrics.activeWriters.Load();got!=0{t.Fatalf("active-writer metric after close=%d, want 0",got)}
	if got:=metrics.writerPublishCount.Load();got!=1{t.Fatalf("writer publication count=%d, want 1",got)}
	info,err:=client.Stat("protocol/upload.bin");if err!=nil||info.Size()!=int64(len(payload)){t.Fatalf("stat uploaded file: info=%v err=%v",info,err)}
	if info.Mode().Perm() != 0644 {
		t.Fatalf("default SFTP file mode=%04o, want 0644 after default umask 022", info.Mode().Perm())
	}
	remote,err=client.Open("protocol/upload.bin");if err!=nil{t.Fatal(err)}
	got,err:=io.ReadAll(remote);if err!=nil{t.Fatal(err)};if err:=remote.Close();err!=nil{t.Fatal(err)}
	if !bytes.Equal(got,payload){t.Fatal("downloaded payload differs")}
	if got:=metrics.sftpReadBytes.Load();got<uint64(len(payload)){t.Fatalf("SFTP read-byte metric=%d, want at least %d",got,len(payload))}

	rw,err:=client.OpenFile("protocol/upload.bin",os.O_RDWR);if err!=nil{t.Fatal(err)}
	patch:=[]byte("PATCH");if n,err:=rw.WriteAt(patch,7);err!=nil||n!=len(patch){t.Fatalf("random write=%d err=%v",n,err)}
	readback:=make([]byte,len(patch));if n,err:=rw.ReadAt(readback,7);err!=nil||n!=len(readback){t.Fatalf("read staged=%d err=%v",n,err)}
	if !bytes.Equal(readback,patch){t.Fatalf("staged read=%q",readback)}
	if err:=rw.Close();err!=nil{t.Fatal(err)}

	appender,err:=client.OpenFile("protocol/upload.bin",os.O_WRONLY|os.O_APPEND);if err!=nil{t.Fatal(err)}
	if _,err:=appender.WriteAt([]byte("APPEND"),0);err!=nil{t.Fatal(err)}
	if err:=appender.Close();err!=nil{t.Fatal(err)}
	if _,err:=client.OpenFile("protocol/upload.bin",os.O_WRONLY|os.O_CREATE|os.O_EXCL);err==nil{t.Fatal("exclusive create opened existing file")}
	if err:=client.Truncate("protocol/upload.bin",0);err!=nil{t.Fatal(err)}
	info,err=client.Stat("protocol/upload.bin");if err!=nil||info.Size()!=0{t.Fatalf("zero truncate stat: %v %v",info,err)}
	if err:=client.Rename("protocol/upload.bin","protocol/renamed.bin");err!=nil{t.Fatal(err)}
	if _,err:=client.Stat("protocol/renamed.bin");err!=nil{t.Fatal(err)}
	if err:=client.Remove("protocol/renamed.bin");err!=nil{t.Fatal(err)}
	if err:=client.RemoveDirectory("protocol");err!=nil{t.Fatal(err)}
}

func TestSFTPSetstatAppliesMetadataToOpenStagedWriter(t *testing.T) {
	filesystem := testSFTPFilesystem(t)
	handler := &SftpHandler{
		user: &User{Username: "fsetstat-user", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(),
		fs: filesystem,
	}
	client, transport, serverDone := startAbruptSFTPProtocolPair(t, handler)
	upload, err := client.OpenFile("staged.bin", os.O_WRONLY|os.O_CREATE)
	if err != nil { t.Fatal(err) }
	payload := []byte("staged upload")
	if n, err := upload.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("write staged upload=%d err=%v", n, err)
	}

	atime := time.Date(2026, 12, 17, 3, 20, 0, 0, time.UTC)
	mtime := time.Date(2026, 12, 18, 4, 30, 0, 0, time.UTC)
	// Exercise the actual SFTP SETSTAT packet path. The server library fills
	// the packet's private attribute bitmap when decoding the wire request;
	// constructing Request directly cannot faithfully model that state.
	if err := client.Chmod("staged.bin", 0o600); err != nil {
		_ = transport.Close()
		t.Fatalf("SETSTAT permissions on open staged writer: %v", err)
	}
	if err := client.Chtimes("staged.bin", atime, mtime); err != nil {
		_ = transport.Close()
		t.Fatalf("SETSTAT timestamps on open staged writer: %v", err)
	}
	if _, err := filesystem.Stat(context.Background(), "staged.bin"); !errors.Is(err, os.ErrNotExist) {
		_ = transport.Close()
		t.Fatalf("SETSTAT prematurely published staged file: %v", err)
	}
	if err := upload.Close(); err != nil { _ = transport.Close(); t.Fatalf("publish after SETSTAT: %v", err) }
	_ = client.Close()
	<-serverDone

	metadata, err := filesystem.Stat(context.Background(), "staged.bin")
	if err != nil { t.Fatal(err) }
	if metadata.Mode.Perm() != 0o600 || !metadata.ModTime.Equal(mtime) || !metadata.AccessTime.Equal(atime) {
		t.Fatalf("published metadata=%#v, want mode=0600 mtime=%s atime=%s", metadata, mtime, atime)
	}
}

func TestSFTPUmaskAppliesToFileAndDirectoryModes(t *testing.T) {
	filesystem := testSFTPFilesystem(t)
	handler := &SftpHandler{
		user: &User{Username: "umask-user", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(),
		fs: filesystem,
		umask: 0027,
		umaskSet: true,
	}
	client := startSFTPProtocolPair(t, handler)
	if err := client.Mkdir("private"); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := client.Stat("private")
	if err != nil || dirInfo.Mode().Perm() != 0750 {
		t.Fatalf("directory mode after umask 0027 = %v err=%v, want 0750", dirInfo, err)
	}
	file, err := client.OpenFile("private/data.bin", os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := file.Write([]byte("private payload")); err != nil || n != len("private payload") {
		t.Fatalf("file write=%d err=%v", n, err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	fileInfo, err := client.Stat("private/data.bin")
	if err != nil || fileInfo.Mode().Perm() != 0640 {
		t.Fatalf("file mode after umask 0027 = %v err=%v, want 0640", fileInfo, err)
	}
}

func TestSFTPRenameRequiresDeleteAndWritePermissions(t *testing.T) {
	filesystem := testSFTPFilesystem(t)
	writer, err := filesystem.BeginWrite(context.Background(), "source.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("source"), 0); err != nil { t.Fatal(err) }
	if err := writer.Close(); err != nil { t.Fatal(err) }

	handler := &SftpHandler{
		user: &User{Username: "write-only-user", Perms: PermRead | PermList | PermWrite},
		logger: zap.NewNop().Sugar(),
		fs: filesystem,
	}
	err = handler.Filecmd(&sftp.Request{Method: SSH_FXP_RENAME, Filepath: "source.bin", Target: "destination.bin"})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("rename without delete permission = %v, want permission denied", err)
	}
	if _, err := filesystem.Stat(context.Background(), "source.bin"); err != nil {
		t.Fatalf("source disappeared after denied rename: %v", err)
	}
	if _, err := filesystem.Stat(context.Background(), "destination.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination after denied rename error = %v, want not-exist", err)
	}
}

func startAbruptSFTPProtocolPair(t *testing.T,handler *SftpHandler)(*sftp.Client,net.Conn,<-chan error){
	t.Helper();clientConn,serverConn:=net.Pipe()
	server:=sftp.NewRequestServer(&abortOnDisconnectConn{ReadWriteCloser:serverConn,handler:handler},sftp.Handlers{FileGet:handler,FilePut:handler,FileCmd:handler,FileList:handler},sftp.WithRSAllocator())
	done:=make(chan error,1);go func(){err:=server.Serve();_ = server.Close();done<-err}()
	client,err:=sftp.NewClientPipe(clientConn,clientConn);if err!=nil{_ = clientConn.Close();_ = serverConn.Close();t.Fatal(err)}
	return client,clientConn,done
}

func TestSFTPDisconnectDoesNotPublishPartialReplacement(t *testing.T){
	filesystem:=testSFTPFilesystem(t)
	if err:=filesystem.Mkdir(context.Background(),"disconnect",0755);err!=nil{t.Fatal(err)}
	previous:=[]byte("previous-complete-content")
	initial,err:=filesystem.BeginWrite(context.Background(),"disconnect/file.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err:=initial.WriteAt(previous,0);err!=nil{t.Fatal(err)};if err:=initial.Close();err!=nil{t.Fatal(err)}
	handler:=&SftpHandler{user:&User{Username:"disconnect-user",Perms:PermRead|PermList|PermWrite|PermDelete},logger:zap.NewNop().Sugar(),fs:filesystem}
	client,conn,done:=startAbruptSFTPProtocolPair(t,handler)
	remote,err:=client.OpenFile("disconnect/file.bin",os.O_WRONLY);if err!=nil{t.Fatal(err)}
	if _,err:=remote.WriteAt([]byte("partial replacement"),0);err!=nil{t.Fatal(err)}
	_ = conn.Close()
	select{case<-done:case<-time.After(5*time.Second):t.Fatal("server did not detect disconnect")}
	_ = client.Close()
	reader,err:=filesystem.Read(context.Background(),"disconnect/file.bin");if err!=nil{t.Fatal(err)};defer reader.Close()
	got:=make([]byte,len(previous));n,err:=reader.ReadAt(got,0);if err!=nil&&err!=io.EOF{t.Fatal(err)}
	if n!=len(previous)||!bytes.Equal(got,previous){t.Fatalf("partial replacement published: n=%d bytes=%q",n,got)}
	// A fresh SFTP session can reconnect and complete a clean replacement
	// after the interrupted writer has been aborted.
	retryClient := startSFTPProtocolPair(t, handler)
	retryPayload := []byte("complete replacement after reconnect")
	retryWriter, err := retryClient.OpenFile("disconnect/file.bin", os.O_WRONLY|os.O_TRUNC)
	if err != nil { t.Fatalf("reconnect and open replacement: %v", err) }
	if n, err := retryWriter.WriteAt(retryPayload, 0); err != nil || n != len(retryPayload) {
		t.Fatalf("reconnected replacement write=%d err=%v", n, err)
	}
	if err := retryWriter.Close(); err != nil { t.Fatalf("publish reconnected replacement: %v", err) }
	retryReader, err := filesystem.Read(context.Background(), "disconnect/file.bin")
	if err != nil { t.Fatal(err) }
	retryGot := make([]byte, len(retryPayload))
	n, err = retryReader.ReadAt(retryGot, 0)
	_ = retryReader.Close()
	if err != nil && err != io.EOF { t.Fatal(err) }
	if n != len(retryPayload) || !bytes.Equal(retryGot, retryPayload) {
		t.Fatalf("reconnected replacement=%q n=%d err=%v", retryGot, n, err)
	}
}

func TestSFTPRejectsSymbolicAndHardLinks(t *testing.T) {
	handler := &SftpHandler{
		user: &User{Username: "link-user", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(),
		fs: testSFTPFilesystem(t),
	}
	for _, method := range []string{"Symlink", "Readlink", "Link", "Hardlink@openssh.com"} {
		err := handler.Filecmd(&sftp.Request{Method: method, Filepath: "target", Target: "link"})
		if !errors.Is(err, syscall.EOPNOTSUPP) {
			t.Errorf("%s returned %v, want operation-not-supported", method, err)
		}
	}
}


// TestSFTPConcurrentSessionsIsolateAccountsAndWriters exercises independent
// protocol sessions against the same and different CompactFS account volumes.
func TestSFTPConcurrentSessionsIsolateAccountsAndWriters(t *testing.T) {
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir: privateTestStorageDir(t)})
	if err != nil { t.Fatal(err) }
	defer func() { if err := manager.Close(); err != nil { t.Errorf("close CompactFS manager: %v", err) } }()

	ctx := context.Background()
	accountOne, err := manager.ForUser(ctx, 101)
	if err != nil { t.Fatal(err) }
	accountTwo, err := manager.ForUser(ctx, 202)
	if err != nil { t.Fatal(err) }

	newClient := func(username string, filesystem storage.Filesystem) *sftp.Client {
		handler := &SftpHandler{
			user: &User{Username: username, Perms: PermRead | PermList | PermWrite | PermDelete},
			logger: zap.NewNop().Sugar(),
			fs: filesystem,
		}
		return startSFTPProtocolPair(t, handler)
	}
	first := newClient("account-one-a", accountOne)
	second := newClient("account-one-b", accountOne)
	otherAccount := newClient("account-two", accountTwo)

	// A staged writer reserves the destination across sessions for the same
	// account. A second session must not silently replace that active writer.
	firstWriter, err := first.OpenFile("shared.bin", os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil { t.Fatal(err) }
	firstPayload := []byte("first session wins")
	if n, err := firstWriter.WriteAt(firstPayload, 0); err != nil || n != len(firstPayload) {
		t.Fatalf("first session staged write=%d err=%v", n, err)
	}
	if _, err := second.OpenFile("shared.bin", os.O_WRONLY|os.O_TRUNC); err == nil {
		t.Fatal("second session opened a destination already reserved by the first session")
	}

	// A different account may use the same virtual pathname without seeing or
	// modifying the first account's staged inode.
	otherPayload := []byte("isolated account payload")
	otherWriter, err := otherAccount.Create("shared.bin")
	if err != nil { t.Fatalf("create same virtual path in another account: %v", err) }
	if n, err := otherWriter.Write(otherPayload); err != nil || n != len(otherPayload) {
		t.Fatalf("other-account write=%d err=%v", n, err)
	}
	if err := otherWriter.Close(); err != nil { t.Fatal(err) }
	if err := firstWriter.Close(); err != nil { t.Fatal(err) }

	readAll := func(client *sftp.Client, name string) []byte {
		t.Helper()
		file, err := client.Open(name)
		if err != nil { t.Fatalf("open %q: %v", name, err) }
		got, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if readErr != nil { t.Fatalf("read %q: %v", name, readErr) }
		if closeErr != nil { t.Fatalf("close %q: %v", name, closeErr) }
		return got
	}
	if got := readAll(second, "shared.bin"); !bytes.Equal(got, firstPayload) {
		t.Fatalf("second same-account session read %q, want %q", got, firstPayload)
	}
	if got := readAll(otherAccount, "shared.bin"); !bytes.Equal(got, otherPayload) {
		t.Fatalf("other account read %q, want %q", got, otherPayload)
	}

	// Concurrent sessions writing distinct names in one account must make
	// independent progress without serialising or corrupting each other's data.
	type result struct { name string; payload []byte; err error }
	results := make(chan result, 2)
	for _, item := range []struct{ client *sftp.Client; name string; payload []byte }{
		{first, "parallel-a.bin", bytes.Repeat([]byte("A"), 256<<10)},
		{second, "parallel-b.bin", bytes.Repeat([]byte("B"), 256<<10)},
	} {
		item := item
		go func() {
			file, err := item.client.Create(item.name)
			if err != nil { results <- result{name:item.name, err:err}; return }
			n, writeErr := file.Write(item.payload)
			closeErr := file.Close()
			if writeErr == nil && n != len(item.payload) { writeErr = io.ErrShortWrite }
			results <- result{name:item.name, payload:item.payload, err:errors.Join(writeErr, closeErr)}
		}()
	}
	for range 2 {
		got := <-results
		if got.err != nil { t.Fatalf("concurrent upload %q: %v", got.name, got.err) }
		if actual := readAll(second, got.name); !bytes.Equal(actual, got.payload) {
			t.Fatalf("concurrent upload %q was corrupted", got.name)
		}
	}
}

// TestSFTPLargeUnicodeDeepAndSparseFiles covers the filesystem shapes that
// ordinary small-file protocol tests do not exercise.
func TestSFTPLargeUnicodeDeepAndSparseFiles(t *testing.T) {
	client := startSFTPProtocolPair(t, &SftpHandler{
		user: &User{Username: "large-file-user", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(),
		fs: testSFTPFilesystem(t),
	})

	components := []string{"資料", "深い", "nested-03", "nested-04", "nested-05", "nested-06", "nested-07", "nested-08", "nested-09", "nested-10", "nested-11", "nested-12"}
	path := ""
	for _, component := range components {
		if path == "" { path = component } else { path += "/" + component }
		if err := client.Mkdir(path); err != nil { t.Fatalf("mkdir %q: %v", path, err) }
	}

	const largeSize = 16 << 20
	largePayload := make([]byte, largeSize)
	for i := range largePayload { largePayload[i] = byte((i*31 + 7) % 251) }
	largePath := path + "/large.bin"
	large, err := client.Create(largePath)
	if err != nil { t.Fatal(err) }
	if n, err := large.Write(largePayload); err != nil || n != len(largePayload) {
		t.Fatalf("large upload=%d err=%v", n, err)
	}
	if err := large.Close(); err != nil { t.Fatal(err) }
	info, err := client.Stat(largePath)
	if err != nil || info.Size() != largeSize { t.Fatalf("large file stat=%v err=%v", info, err) }
	download, err := client.Open(largePath)
	if err != nil { t.Fatal(err) }
	downloaded, readErr := io.ReadAll(download)
	closeErr := download.Close()
	if readErr != nil || closeErr != nil { t.Fatalf("large download read=%v close=%v", readErr, closeErr) }
	if !bytes.Equal(downloaded, largePayload) { t.Fatal("large SFTP round-trip payload differs") }

	// A sparse logical file must retain its distant extent without allocating
	// or transferring the intervening hole as payload.
	sparsePath := path + "/sparse.bin"
	sparse, err := client.OpenFile(sparsePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil { t.Fatal(err) }
	const sparseOffset = int64(64 << 20)
	if n, err := sparse.WriteAt([]byte("TAIL"), sparseOffset); err != nil || n != 4 {
		t.Fatalf("sparse write=%d err=%v", n, err)
	}
	if err := sparse.Close(); err != nil { t.Fatal(err) }
	info, err = client.Stat(sparsePath)
	if err != nil || info.Size() != sparseOffset+4 { t.Fatalf("sparse stat=%v err=%v", info, err) }
	sparseRead, err := client.Open(sparsePath)
	if err != nil { t.Fatal(err) }
	hole := make([]byte, 32)
	if n, err := sparseRead.ReadAt(hole, 32<<20); err != nil || n != len(hole) {
		_ = sparseRead.Close()
		t.Fatalf("sparse hole read=%d err=%v", n, err)
	}
	if !bytes.Equal(hole, make([]byte, len(hole))) {
		_ = sparseRead.Close()
		t.Fatalf("sparse hole returned non-zero bytes: %v", hole)
	}
	tail := make([]byte, 4)
	if n, err := sparseRead.ReadAt(tail, sparseOffset); err != nil || n != 4 || string(tail) != "TAIL" {
		_ = sparseRead.Close()
		t.Fatalf("sparse tail=%q n=%d err=%v", tail, n, err)
	}
	if err := sparseRead.Close(); err != nil { t.Fatal(err) }

	// Many small files exercise directory growth and listing pagination.
	for i := 0; i < 300; i++ {
		name := fmt.Sprintf("%s/small-%03d", path, i)
		file, err := client.Create(name)
		if err != nil { t.Fatalf("create %q: %v", name, err) }
		if _, err := file.Write([]byte("small")); err != nil { _ = file.Close(); t.Fatalf("write %q: %v", name, err) }
		if err := file.Close(); err != nil { t.Fatalf("close %q: %v", name, err) }
	}
	entries, err := client.ReadDir(path)
	if err != nil { t.Fatal(err) }
	if len(entries) != 302 { t.Fatalf("deep directory entries=%d, want 302", len(entries)) }
}


func TestSFTPShutdownDrainAbortsActiveUploadBeforeStorageClose(t *testing.T) {
	filesystem := testSFTPFilesystem(t)
	if err := filesystem.Mkdir(context.Background(), "shutdown", 0755); err != nil {
		t.Fatal(err)
	}
	previous := []byte("previous committed content")
	initial, err := filesystem.BeginWrite(context.Background(), "shutdown/file.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt(previous, 0); err != nil { t.Fatal(err) }
	if err := initial.Close(); err != nil { t.Fatal(err) }

	handler := &SftpHandler{
		user: &User{Username: "shutdown-user", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(),
		fs: filesystem,
	}
	client, transport, serverDone := startAbruptSFTPProtocolPair(t, handler)
	upload, err := client.OpenFile("shutdown/file.bin", os.O_WRONLY)
	if err != nil { t.Fatal(err) }
	partial := []byte("uncommitted replacement bytes")
	if n, err := upload.WriteAt(partial, 0); err != nil || n != len(partial) {
		t.Fatalf("stage active upload=%d err=%v", n, err)
	}

	// Model the daemon's active-session accounting: the protocol handler is
	// outstanding until its server loop has observed transport closure.
	var sessions sync.WaitGroup
	sessions.Add(1)
	go func() {
		<-serverDone
		sessions.Done()
	}()
	gracefullyDrained := waitForSessionDrain(&sessions, 20*time.Millisecond, func() {
		_ = transport.Close()
	})
	if gracefullyDrained {
		t.Fatal("active upload unexpectedly drained before its transport was closed")
	}
	_ = client.Close()

	reader, err := filesystem.Read(context.Background(), "shutdown/file.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(previous))
	n, readErr := reader.ReadAt(got, 0)
	_ = reader.Close()
	if readErr != nil && readErr != io.EOF { t.Fatal(readErr) }
	if n != len(previous) || !bytes.Equal(got, previous) {
		t.Fatalf("shutdown published partial upload: n=%d content=%q", n, got)
	}
}

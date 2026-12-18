package admincontrol

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListenFetchAndSocketPermissions(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"admin.sock")
	server,err:=Listen(path,func()Snapshot{return Snapshot{ActiveConnections:3,Connections:[]ConnectionSummary{{Username:"later",RemoteAddr:"192.0.2.2",ConnectedAt:time.Date(2026,1,2,0,0,0,0,time.UTC)},{Username:"earlier",RemoteAddr:"192.0.2.1",ConnectedAt:time.Date(2026,1,1,0,0,0,0,time.UTC)}}}},filepath.Join(t.TempDir(),"missing.log"))
	if err!=nil{t.Fatal(err)};defer server.Close()
	info,err:=os.Stat(path);if err!=nil{t.Fatal(err)};if info.Mode().Perm()!=0600{t.Fatalf("socket permissions=%o",info.Mode().Perm())}
	ctx,cancel:=context.WithTimeout(context.Background(),time.Second);defer cancel()
	got,err:=Fetch(ctx,path);if err!=nil{t.Fatal(err)}
	if got.ActiveConnections!=3||got.ObservedAt.IsZero()||len(got.Connections)!=2||got.Connections[0].Username!="earlier"{t.Fatalf("unexpected snapshot: %#v",got)}
}
func TestListenRefusesExistingPath(t *testing.T){
	path:=filepath.Join(t.TempDir(),"existing.sock");if err:=os.WriteFile(path,[]byte("not a socket"),0600);err!=nil{t.Fatal(err)}
	if _,err:=Listen(path,func()Snapshot{return Snapshot{}},filepath.Join(t.TempDir(),"missing.log"));err==nil{t.Fatal("expected existing path to be refused")}
}
func TestReadLogTailIsBoundedAndKeepsNewestLines(t *testing.T){
	path:=filepath.Join(t.TempDir(),"sftp.log");if err:=os.WriteFile(path,[]byte("one\ntwo\nthree\nfour\n"),0600);err!=nil{t.Fatal(err)}
	lines,err:=ReadLogTail(path,2);if err!=nil{t.Fatal(err)};if len(lines)!=2||lines[0]!="three"||lines[1]!="four"{t.Fatalf("unexpected tail: %#v",lines)}
	lines,err=ReadLogTail(path,maxLogLines+100);if err!=nil{t.Fatal(err)};if len(lines)!=4{t.Fatalf("unexpected line count: %d",len(lines))}
}
func TestReadLogTailRejectsMissingFile(t *testing.T){if _,err:=ReadLogTail(filepath.Join(t.TempDir(),"missing.log"),10);err==nil{t.Fatal("expected missing file error")}}
func TestFetchLogsUsesLocalControlChannel(t *testing.T){
	dir:=t.TempDir();socket:=filepath.Join(dir,"admin.sock");logPath:=filepath.Join(dir,"sftp.log")
	if err:=os.WriteFile(logPath,[]byte("first\nsecond\nthird\n"),0600);err!=nil{t.Fatal(err)}
	server,err:=Listen(socket,func()Snapshot{return Snapshot{}},logPath);if err!=nil{t.Fatal(err)};defer server.Close()
	ctx,cancel:=context.WithTimeout(context.Background(),time.Second);defer cancel();lines,err:=FetchLogs(ctx,socket,2);if err!=nil{t.Fatal(err)}
	if len(lines)!=2||lines[0]!="second"||lines[1]!="third"{t.Fatalf("unexpected logs: %#v",lines)}
}

func TestListenReclaimsStaleSocketAfterProcessExit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.sock")
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	unixListener := stale.(*net.UnixListener)
	unixListener.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("expected stale socket path, info=%v err=%v", info, err)
	}

	server, err := Listen(path, func() Snapshot { return Snapshot{} }, filepath.Join(t.TempDir(), "missing.log"))
	if err != nil {
		t.Fatalf("listen should replace a confirmed stale socket: %v", err)
	}
	defer server.Close()
}

func TestListenRefusesAnActiveSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.sock")
	server, err := Listen(path, func() Snapshot { return Snapshot{} }, filepath.Join(t.TempDir(), "missing.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if _, err := Listen(path, func() Snapshot { return Snapshot{} }, filepath.Join(t.TempDir(), "missing.log")); err == nil {
		t.Fatal("second listener replaced an active admin socket")
	}
}

func TestListenRejectsWritableSocketParent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "admin.sock")
	if _, err := Listen(path, func() Snapshot { return Snapshot{} }, filepath.Join(t.TempDir(), "missing.log")); err == nil {
		t.Fatal("expected group/world-writable socket parent to be rejected")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket must not be created in an unsafe parent, err=%v", err)
	}
}

func TestListenCanonicalisesSocketParent(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "private")
	if err := os.Mkdir(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}
	server, err := Listen(filepath.Join(alias, "admin.sock"), func() Snapshot { return Snapshot{} }, filepath.Join(root, "missing.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if _, err := os.Lstat(filepath.Join(realDir, "admin.sock")); err != nil {
		t.Fatalf("socket was not created under canonical parent: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(alias, "admin.sock")); err != nil {
		t.Fatalf("canonical socket path should remain reachable through the alias: %v", err)
	}
}

package couchbase

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestFilesystemStagedWritesAndStableReaders(t *testing.T) {
	engine, err := Open(t.TempDir(), "filesystem-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(42)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "docs", 0750); err != nil { t.Fatal(err) }

	w, err := fs.BeginWrite(ctx, "docs/data.bin", storage.WriteOptions{Mode:0640})
	if err != nil { t.Fatal(err) }
	payload := []byte("database-resident-payload")
	if n, err := w.WriteAt(payload, 11); err != nil || n != len(payload) { t.Fatalf("WriteAt=%d err=%v",n,err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }
	if _, err := fs.Stat(ctx,"docs/data.bin"); !os.IsNotExist(err) { t.Fatalf("staged file became visible: %v",err) }
	if err := w.Close(); err != nil { t.Fatal(err) }

	old, err := fs.Read(ctx,"docs/data.bin")
	if err != nil { t.Fatal(err) }
	defer old.Close()
	want := append(make([]byte,11),payload...)
	got := make([]byte,len(want))
	if n,err:=old.ReadAt(got,0);err!=nil&&err!=io.EOF{t.Fatal(err)}else if n!=len(got){t.Fatalf("read %d bytes",n)}
	if !bytes.Equal(got,want){t.Fatalf("initial content=%q want=%q",got,want)}

	replacement,err:=fs.BeginWrite(ctx,"docs/data.bin",storage.WriteOptions{Mode:0600})
	if err!=nil{t.Fatal(err)}
	if _,err=replacement.WriteAt([]byte("replacement"),0);err!=nil{t.Fatal(err)}
	if err=replacement.Close();err!=nil{t.Fatal(err)}

	clear(got)
	if _,err=old.ReadAt(got,0);err!=nil&&err!=io.EOF{t.Fatal(err)}
	if !bytes.Equal(got,want){t.Fatalf("old reader changed after replacement: %q",got)}
	current,err:=fs.Read(ctx,"docs/data.bin");if err!=nil{t.Fatal(err)};defer current.Close()
	buf:=make([]byte,len("replacement"));if _,err=current.ReadAt(buf,0);err!=nil{t.Fatal(err)}
	if string(buf)!="replacement"{t.Fatalf("new content=%q",buf)}
}

func TestOpenWriterFollowsRename(t *testing.T) {
	engine,err:=Open(t.TempDir(),"rename-test");if err!=nil{t.Fatal(err)};defer engine.Close()
	fs:=engine.ForUser(7);ctx:=context.Background()
	if err=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	if err=fs.Mkdir(ctx,"before",0755);err!=nil{t.Fatal(err)}
	if err=fs.Mkdir(ctx,"after",0755);err!=nil{t.Fatal(err)}
	w,err:=fs.BeginWrite(ctx,"before/file",storage.WriteOptions{Mode:0644});if err!=nil{t.Fatal(err)}
	if _,err=w.WriteAt([]byte("survives rename"),0);err!=nil{t.Fatal(err)}
	if err=fs.Rename(ctx,"before/file","after/moved");err!=nil{t.Fatal(err)}
	if err=w.Close();err!=nil{t.Fatal(err)}
	if _,err=fs.Stat(ctx,"before/file");!os.IsNotExist(err){t.Fatalf("old path still exists: %v",err)}
	r,err:=fs.Read(ctx,"after/moved");if err!=nil{t.Fatal(err)};defer r.Close()
	buf:=make([]byte,len("survives rename"));if _,err=r.ReadAt(buf,0);err!=nil{t.Fatal(err)}
	if string(buf)!="survives rename"{t.Fatalf("renamed file content=%q",buf)}
}

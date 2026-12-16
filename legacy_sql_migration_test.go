//go:build linux && cgo

package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"testing"
	"time"

	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"go.uber.org/zap"
)

func TestMigrateLegacySQLFilesystemToCouchbase(t *testing.T) {
	ctx:=context.Background()
	sqlPath:=filepath.Join(t.TempDir(),"legacy.db")
	db,err:=sql.Open("sqlite",sqlPath);if err!=nil{t.Fatal(err)}
	db.SetMaxOpenConns(4)
	defer db.Close()
	if _,err=db.Exec("CREATE TABLE sftp_users(id INTEGER PRIMARY KEY,username TEXT NOT NULL)");err!=nil{t.Fatal(err)}
	if _,err=db.Exec("INSERT INTO sftp_users(id,username) VALUES(7,'migration-user')");err!=nil{t.Fatal(err)}
	if err=ensureFilesystemSchema(db,"sqlite");err!=nil{t.Fatal(err)}
	now:=time.Now().UTC().Truncate(time.Second)
	if _,err=db.Exec("INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time) VALUES(7,'docs','',TRUE,NULL,493,0,?,?)",now,now);err!=nil{t.Fatal(err)}
	result,err:=db.Exec("INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time) VALUES(7,'docs/payload.bin','docs',FALSE,NULL,416,11,?,?)",now,now)
	if err!=nil{t.Fatal(err)}
	fileID,err:=result.LastInsertId();if err!=nil{t.Fatal(err)}
	payload:=[]byte("hello world")
	if _,err=db.Exec("INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content) VALUES(7,?,0,?)",fileID,payload);err!=nil{t.Fatal(err)}

	engine,err:=cblstorage.Open(filepath.Join(t.TempDir(),"couchbase"),"migration-test")
	if err!=nil{t.Fatal(err)}
	defer engine.Close()
	store:=&UserStore{db:db,dbType:"sqlite"}
	logger:=zap.NewNop().Sugar()
	if err:=migrateLegacySQLFilesystem(ctx,store,engine,logger);err!=nil{t.Fatalf("migrate: %v",err)}

	fs:=engine.ForUser(7)
	meta,err:=fs.Stat(ctx,"docs/payload.bin");if err!=nil{t.Fatal(err)}
	if meta.Size!=int64(len(payload)){t.Fatalf("size=%d want=%d",meta.Size,len(payload))}
	reader,err:=fs.Read(ctx,"docs/payload.bin");if err!=nil{t.Fatal(err)}
	got:=make([]byte,len(payload));n,readErr:=reader.ReadAt(got,0);closeErr:=reader.Close()
	if readErr!=nil&&readErr!=io.EOF{t.Fatal(readErr)};if closeErr!=nil{t.Fatal(closeErr)}
	if n!=len(payload)||!bytes.Equal(got,payload){t.Fatalf("payload=%q n=%d",got,n)}
	marker,ok,err:=engine.SQLMigrationStatus(7)
	if err!=nil||!ok{t.Fatalf("migration marker present=%t err=%v",ok,err)}
	if marker.Files!=1||marker.Directories!=1||marker.Bytes!=int64(len(payload)){t.Fatalf("migration stats: %+v",marker)}

	// A second startup must recognise the verified marker and not duplicate nodes.
	if err:=migrateLegacySQLFilesystem(ctx,store,engine,logger);err!=nil{t.Fatalf("idempotent rerun: %v",err)}
	entries,err:=fs.List(ctx,"docs");if err!=nil{t.Fatal(err)}
	if len(entries)!=1||entries[0].Name!="payload.bin"{t.Fatalf("directory entries: %+v",entries)}
}

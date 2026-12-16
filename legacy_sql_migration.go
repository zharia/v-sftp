package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

type legacyFilesystemRow struct {
	id int64
	name string
	directory bool
	inline bool
	inlineSize int64
	mode int64
	size int64
	modTime time.Time
	accessTime time.Time
}

func sqlTableExists(db *sql.DB, dbType, table string) (bool,error) {
	var exists bool
	var err error
	if strings.EqualFold(dbType,"postgres") {
		err=db.QueryRow(rebindMigrationQuery("SELECT to_regclass(?) IS NOT NULL",true),table).Scan(&exists)
	} else {
		err=db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)",table).Scan(&exists)
	}
	return exists,err
}

type legacyInlineBlobReaderAt struct { db *sql.DB; query string; userID int; fileID int64; size int64 }
func (r *legacyInlineBlobReaderAt) ReadAt(p []byte,off int64)(int,error){
	if off<0{return 0,os.ErrInvalid};if len(p)==0{return 0,nil};if off>=r.size{return 0,io.EOF}
	want:=int64(len(p));if r.size-off<want{want=r.size-off}
	var data []byte
	if err:=r.db.QueryRow(r.query,off+1,want,r.userID,r.fileID).Scan(&data);err!=nil{return 0,err}
	n:=copy(p,data);if int64(n)<want{return n,io.ErrUnexpectedEOF};if want<int64(len(p)){return n,io.EOF};return n,nil
}

func hashReaderAt(reader io.ReaderAt,size int64) ([]byte,error) {
	h:=sha256.New()
	buffer:=make([]byte,1<<20)
	for offset:=int64(0);offset<size; {
		want:=int64(len(buffer));if size-offset<want{want=size-offset}
		n,err:=reader.ReadAt(buffer[:want],offset)
		if n>0 { _,_=h.Write(buffer[:n]);offset+=int64(n) }
		if err!=nil&&!errors.Is(err,io.EOF){return nil,err}
		if n==0&&offset<size{return nil,io.ErrUnexpectedEOF}
	}
	return h.Sum(nil),nil
}

func migrateLegacySQLFilesystem(ctx context.Context,store *UserStore,engine *cblstorage.Engine,logger interface{ Infof(string,...any) }) error {
	hasFiles,err:=sqlTableExists(store.db,store.dbType,"sftp_files")
	if err!=nil{return fmt.Errorf("inspect legacy filesystem table: %w",err)}
	hasChunks:=false
	if hasFiles { hasChunks,err=sqlTableExists(store.db,store.dbType,"sftp_file_chunks"); if err!=nil{return fmt.Errorf("inspect legacy file chunks: %w",err)} }
	users,err:=store.db.Query("SELECT id,username FROM sftp_users ORDER BY id")
	if err!=nil{return fmt.Errorf("enumerate accounts for storage migration: %w",err)}
	type account struct{id int;username string}
	var accounts []account
	for users.Next(){var item account;if err:=users.Scan(&item.id,&item.username);err!=nil{users.Close();return err};accounts=append(accounts,item)}
	if err:=users.Err();err!=nil{users.Close();return err};if err:=users.Close();err!=nil{return err}

	for _,user:=range accounts {
		if err:=ctx.Err();err!=nil{return err}
		target:=engine.ForUser(user.id)
		if err:=target.EnsureRoot(ctx);err!=nil{return fmt.Errorf("initialise Couchbase root for %s: %w",user.username,err)}
		if err:=target.Recover(ctx);err!=nil{return fmt.Errorf("recover Couchbase staging for %s: %w",user.username,err)}
		if !hasFiles { continue }
		if marker,ok,err:=engine.SQLMigrationStatus(user.id);err!=nil{return err}else if ok {
			logger.Infof("Couchbase migration already verified for %s (%d files, %d bytes, fingerprint %s)",user.username,marker.Files,marker.Bytes,marker.SourceFingerprint)
			continue
		}
		legacy:=&databaseFileSystem{db:store.db,dbType:store.dbType,userID:user.id}
		query:="SELECT id,path,is_directory,(content IS NOT NULL),COALESCE(length(content),0),mode,size,mod_time,access_time FROM sftp_files WHERE user_id=? ORDER BY LENGTH(path),path"
		rows,err:=store.db.Query(legacy.q(query),user.id)
		if err!=nil{return fmt.Errorf("enumerate legacy files for %s: %w",user.username,err)}
		fingerprint:=sha256.New()
		var files,dirs,totalBytes int64
		for rows.Next(){
			if err:=ctx.Err();err!=nil{rows.Close();return err}
			var row legacyFilesystemRow
			if err:=rows.Scan(&row.id,&row.name,&row.directory,&row.inline,&row.inlineSize,&row.mode,&row.size,&row.modTime,&row.accessTime);err!=nil{rows.Close();return fmt.Errorf("read legacy node for %s: %w",user.username,err)}
			if row.name=="" {
				if row.directory { mode:=os.FileMode(row.mode); update:=storage.MetadataUpdate{Mode:&mode}; if !row.modTime.IsZero(){mtime:=row.modTime;update.ModTime=&mtime};if !row.accessTime.IsZero(){atime:=row.accessTime;update.AccessTime=&atime};if err:=target.SetMetadata(ctx,"",update);err!=nil{rows.Close();return err} }
				continue
			}
			_,_=fmt.Fprintf(fingerprint,"%s\x00%t\x00%d\x00%d\x00%d\x00%d\n",row.name,row.directory,row.mode,row.size,row.modTime.UnixNano(),row.accessTime.UnixNano())
			if row.directory {
				meta,statErr:=target.Stat(ctx,row.name)
				if errors.Is(statErr,os.ErrNotExist) {
					if err:=target.Mkdir(ctx,row.name,os.FileMode(row.mode));err!=nil&&!errors.Is(err,os.ErrExist){rows.Close();return fmt.Errorf("import directory %s for %s: %w",row.name,user.username,err)}
					meta,statErr=target.Stat(ctx,row.name)
				}
				if statErr!=nil{rows.Close();return statErr};if !meta.Directory{rows.Close();return fmt.Errorf("legacy directory %s collides with a file in Couchbase",row.name)}
				mode:=os.FileMode(row.mode);mtime,atime:=row.modTime,row.accessTime
				if err:=target.SetMetadata(ctx,row.name,storage.MetadataUpdate{Mode:&mode,ModTime:&mtime,AccessTime:&atime});err!=nil{rows.Close();return err}
				dirs++;continue
			}
			var source io.ReaderAt
			size:=row.size
			if row.inline {
				if row.inlineSize!=size { rows.Close();return fmt.Errorf("legacy inline payload size mismatch for %s: metadata=%d payload=%d",row.name,size,row.inlineSize) }
				source=&legacyInlineBlobReaderAt{db:store.db,query:legacy.q("SELECT substr(content,?,?) FROM sftp_files WHERE user_id=? AND id=?"),userID:user.id,fileID:row.id,size:size}
			} else if hasChunks {
				source=&dbBlobReaderAt{fs:legacy,rowID:row.id,size:size}
			} else if size>0 {
				rows.Close();return fmt.Errorf("legacy payload missing for %s (size %d)",row.name,size)
			} else {
				source=bytes.NewReader(nil)
			}
			sourceHash,err:=hashReaderAt(source,size);if err!=nil{rows.Close();return fmt.Errorf("hash legacy file %s: %w",row.name,err)}
			_,_=fingerprint.Write([]byte(hex.EncodeToString(sourceHash)))
			writer,err:=target.BeginWrite(ctx,row.name,storage.WriteOptions{Mode:os.FileMode(row.mode),PreserveExisting:false})
			if err!=nil{rows.Close();return fmt.Errorf("begin Couchbase import for %s: %w",row.name,err)}
			buffer:=make([]byte,1<<20)
			for offset:=int64(0);offset<size;{
				want:=int64(len(buffer));if size-offset<want{want=size-offset}
				n,readErr:=source.ReadAt(buffer[:want],offset)
				if n>0{written,writeErr:=writer.WriteAt(buffer[:n],offset);if writeErr!=nil||written!=n{_ = writer.Abort();rows.Close();if writeErr==nil{writeErr=io.ErrShortWrite};return fmt.Errorf("write Couchbase import for %s: %w",row.name,writeErr)};offset+=int64(n);if err:=writer.Sync();err!=nil{_ = writer.Abort();rows.Close();return fmt.Errorf("sync Couchbase import for %s: %w",row.name,err)}}
				if readErr!=nil&&!errors.Is(readErr,io.EOF){_ = writer.Abort();rows.Close();return fmt.Errorf("read legacy file %s: %w",row.name,readErr)}
				if n==0&&offset<size{_ = writer.Abort();rows.Close();return fmt.Errorf("legacy file %s ended at %d of %d bytes",row.name,offset,size)}
			}
			if err:=writer.Truncate(size);err!=nil{_ = writer.Abort();rows.Close();return err}
			mtime,atime:=row.modTime,row.accessTime
			if err:=writer.SetMetadata(storage.MetadataUpdate{ModTime:&mtime,AccessTime:&atime});err!=nil{_ = writer.Abort();rows.Close();return err}
			if err:=writer.Close();err!=nil{rows.Close();return fmt.Errorf("publish Couchbase import for %s: %w",row.name,err)}
			reader,err:=target.Read(ctx,row.name);if err!=nil{rows.Close();return err}
			targetHash,hashErr:=hashReaderAt(reader,size);closeErr:=reader.Close()
			if hashErr!=nil{rows.Close();return fmt.Errorf("verify Couchbase file %s: %w",row.name,hashErr)}
			if closeErr!=nil{rows.Close();return closeErr}
			if !bytes.Equal(sourceHash,targetHash){rows.Close();return fmt.Errorf("SHA-256 mismatch after importing %s for %s",row.name,user.username)}
			files++;totalBytes+=size
		}
		if err:=rows.Err();err!=nil{rows.Close();return fmt.Errorf("enumerate legacy files for %s: %w",user.username,err)}
		if err:=rows.Close();err!=nil{return err}
		marker:=cblstorage.SQLMigrationMarker{UserID:user.id,SourceFingerprint:hex.EncodeToString(fingerprint.Sum(nil)),Files:files,Directories:dirs,Bytes:totalBytes}
		if err:=engine.CompleteSQLMigration(marker);err!=nil{return fmt.Errorf("record completed storage migration for %s: %w",user.username,err)}
		logger.Infof("Migrated %s to Couchbase Lite: %d files, %d directories, %d bytes; SHA-256 verified per file",user.username,files,dirs,totalBytes)
	}
	return nil
}

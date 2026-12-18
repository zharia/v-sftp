//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path"
	"sync"
	"syscall"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type couchbaseFuseNode struct {
	fs.Inode
	store storage.Filesystem
	name string
	perms Permission
	pendingMu sync.Mutex
	pending storage.Writer
}

type couchbaseFuseHandle struct {
	reader storage.Reader
	writer storage.Writer
	node *couchbaseFuseNode
	append bool
}

var (
	_ fs.NodeLookuper = (*couchbaseFuseNode)(nil)
	_ fs.NodeReaddirer = (*couchbaseFuseNode)(nil)
	_ fs.NodeGetattrer = (*couchbaseFuseNode)(nil)
	_ fs.NodeOpener = (*couchbaseFuseNode)(nil)
	_ fs.NodeMkdirer = (*couchbaseFuseNode)(nil)
	_ fs.NodeUnlinker = (*couchbaseFuseNode)(nil)
	_ fs.NodeRmdirer = (*couchbaseFuseNode)(nil)
	_ fs.NodeRenamer = (*couchbaseFuseNode)(nil)
	_ fs.NodeCreater = (*couchbaseFuseNode)(nil)
	_ fs.NodeSetattrer = (*couchbaseFuseNode)(nil)
	_ fs.FileReader = (*couchbaseFuseHandle)(nil)
	_ fs.FileWriter = (*couchbaseFuseHandle)(nil)
	_ fs.FileFlusher = (*couchbaseFuseHandle)(nil)
	_ fs.FileFsyncer = (*couchbaseFuseHandle)(nil)
	_ fs.FileReleaser = (*couchbaseFuseHandle)(nil)
)

func (n *couchbaseFuseNode) currentPath() string {
	if current:=n.Inode.Path(nil);current!="" { return current }
	return n.name
}
func (n *couchbaseFuseNode) child(name string) string {
	parent:=n.currentPath();if parent==""{return name};return path.Join(parent,name)
}
func (n *couchbaseFuseNode) checkMode(required os.FileMode) syscall.Errno {
	meta,err:=n.store.Stat(context.Background(),n.currentPath());if err!=nil{return fuseErr(err)}
	if meta.Mode.Perm()&required!=required{return syscall.EACCES};return 0
}
func (n *couchbaseFuseNode) setPending(writer storage.Writer) { n.pendingMu.Lock(); n.pending=writer; n.pendingMu.Unlock() }
func (n *couchbaseFuseNode) clearPending(writer storage.Writer) { n.pendingMu.Lock(); if n.pending==writer { n.pending=nil }; n.pendingMu.Unlock() }
func (n *couchbaseFuseNode) pendingWriter() storage.Writer {
	n.pendingMu.Lock(); defer n.pendingMu.Unlock()
	if n.pending==nil{return nil};if !n.pending.State().Active{return nil};return n.pending
}
func (n *couchbaseFuseNode) abortWriter(handle fs.FileHandle, writer storage.Writer) {
	if err := writer.Abort(); err != nil {
		log.Printf("FUSE abort after failed setattr %q: %v", n.currentPath(), err)
	}
	n.clearPending(writer)
	if h, ok := handle.(*couchbaseFuseHandle); ok && h.writer == writer {
		h.writer = nil
	}
}

func (n *couchbaseFuseNode) writerFor(handle fs.FileHandle) storage.Writer {
	if h,ok:=handle.(*couchbaseFuseHandle);ok&&h.writer!=nil{return h.writer};return n.pendingWriter()
}
func (n *couchbaseFuseNode) Lookup(ctx context.Context,name string,out *fuse.EntryOut)(*fs.Inode,syscall.Errno){
	if n.perms&PermList==0{return nil,syscall.EACCES};if !validFuseName(name){return nil,syscall.EINVAL};if e:=n.checkMode(0100);e!=0{return nil,e}
	meta,err:=n.store.Stat(ctx,n.child(name));if err!=nil{return nil,fuseErr(err)}
	child:=&couchbaseFuseNode{store:n.store,name:n.child(name),perms:n.perms}
	inode:=n.NewInode(ctx,child,fs.StableAttr{Mode:fuseMode(storageInfo{meta})})
	populateFuseAttr(&out.Attr,storageInfo{meta})
	return inode,0
}
func (n *couchbaseFuseNode) Readdir(ctx context.Context)(fs.DirStream,syscall.Errno){
	if n.perms&PermList==0{return nil,syscall.EACCES};if e:=n.checkMode(0500);e!=0{return nil,e}
	entries,err:=n.store.List(ctx,n.currentPath());if err!=nil{return nil,fuseErr(err)}
	out:=[]fuse.DirEntry{{Name:".",Mode:syscall.S_IFDIR},{Name:"..",Mode:syscall.S_IFDIR}}
	for _,entry:=range entries{out=append(out,fuse.DirEntry{Name:entry.Name,Mode:fuseMode(storageInfo{entry.Metadata})})}
	return fs.NewListDirStream(out),0
}
func (n *couchbaseFuseNode) Getattr(ctx context.Context,h fs.FileHandle,out *fuse.AttrOut)syscall.Errno{
	if writer:=n.writerFor(h);writer!=nil{
		meta:=writer.State().Metadata
		out.Mode=uint32(meta.Mode.Perm())|syscall.S_IFREG;out.Size=uint64(meta.Size);out.Uid=meta.UID;out.Gid=meta.GID
	}else{
		meta,err:=n.store.Stat(ctx,n.currentPath());if err!=nil{return fuseErr(err)}
		out.Mode=fuseMode(storageInfo{meta});out.Size=uint64(meta.Size);out.Uid=meta.UID;out.Gid=meta.GID
		out.Mtime=uint64(meta.ModTime.Unix());out.Atime=uint64(meta.AccessTime.Unix())
	}
	out.Uid=uint32(os.Getuid());out.Gid=uint32(os.Getgid())
	out.Nlink=1;if out.Mode&syscall.S_IFMT==syscall.S_IFDIR{out.Nlink=2};return 0
}
func (n *couchbaseFuseNode) Setattr(ctx context.Context,h fs.FileHandle,in *fuse.SetAttrIn,out *fuse.AttrOut)syscall.Errno{
	if n.perms&PermWrite==0{return syscall.EACCES}
	var update storage.MetadataUpdate
	if value,ok:=in.GetMode();ok{v:=os.FileMode(value);update.Mode=&v}
	if value,ok:=in.GetUID();ok{update.UID=&value}
	if value,ok:=in.GetGID();ok{update.GID=&value}
	if value,ok:=in.GetSize();ok{if value>uint64(^uint64(0)>>1){return syscall.EFBIG};v:=int64(value);update.Size=&v}
	if value,ok:=in.GetMTime();ok{update.ModTime=&value}
	if value,ok:=in.GetATime();ok{update.AccessTime=&value}
	if update.UID != nil || update.GID != nil { return syscall.EOPNOTSUPP }
	if writer:=n.writerFor(h);writer!=nil{
		if update.Size!=nil{
			if err:=writer.Truncate(*update.Size);err!=nil{
				n.abortWriter(h,writer)
				return fuseErr(err)
			}
			update.Size=nil
		}
		if err:=writer.SetMetadata(update);err!=nil{
			n.abortWriter(h,writer)
			return fuseErr(err)
		}
		return n.Getattr(ctx,h,out)
	}
	if err:=n.store.SetMetadata(ctx,n.currentPath(),update);err!=nil{return fuseErr(err)}
	return n.Getattr(ctx,h,out)
}
func (n *couchbaseFuseNode) Open(ctx context.Context,flags uint32)(fs.FileHandle,uint32,syscall.Errno){
	writable:=flags&(uint32(syscall.O_WRONLY)|uint32(syscall.O_RDWR))!=0
	if flags&uint32(syscall.O_TRUNC)!=0&&!writable{return nil,0,syscall.EACCES}
	required:=os.FileMode(0400);if writable{required=0200};if flags&uint32(syscall.O_RDWR)!=0{required=0600}
	if e:=n.checkMode(required);e!=0{return nil,0,e}
	if writable{
		if n.perms&PermWrite==0{return nil,0,syscall.EACCES}
		if flags&uint32(syscall.O_RDWR)!=0&&n.perms&PermRead==0{return nil,0,syscall.EACCES}
		writer,err:=n.store.BeginWrite(ctx,n.currentPath(),storage.WriteOptions{PreserveExisting:true,Append:flags&uint32(syscall.O_APPEND)!=0})
		if err!=nil{return nil,0,fuseErr(err)}
		if flags&uint32(syscall.O_TRUNC)!=0{if err=writer.Truncate(0);err!=nil{_ = writer.Abort();return nil,0,fuseErr(err)}}
		return &couchbaseFuseHandle{writer:writer,node:n,append:flags&uint32(syscall.O_APPEND)!=0},fuse.FOPEN_DIRECT_IO,0
	}
	if n.perms&PermRead==0{return nil,0,syscall.EACCES}
	reader,err:=n.store.Read(ctx,n.currentPath());if err!=nil{return nil,0,fuseErr(err)}
	return &couchbaseFuseHandle{reader:reader},fuse.FOPEN_DIRECT_IO,0
}
func (n *couchbaseFuseNode) Mkdir(ctx context.Context,name string,mode uint32,out *fuse.EntryOut)(*fs.Inode,syscall.Errno){
	if n.perms&PermWrite==0{return nil,syscall.EACCES};if e:=n.checkMode(0300);e!=0{return nil,e};if !validFuseName(name){return nil,syscall.EINVAL}
	childName:=n.child(name);if err:=n.store.Mkdir(ctx,childName,os.FileMode(mode));err!=nil{return nil,fuseErr(err)}
	meta,err:=n.store.Stat(ctx,childName);if err!=nil{return nil,fuseErr(err)}
	child:=&couchbaseFuseNode{store:n.store,name:childName,perms:n.perms};inode:=n.NewInode(ctx,child,fs.StableAttr{Mode:fuseMode(storageInfo{meta})})
	populateFuseAttr(&out.Attr,storageInfo{meta});return inode,0
}
func (n *couchbaseFuseNode) Rename(ctx context.Context,name string,newParent fs.InodeEmbedder,newName string,flags uint32)syscall.Errno{
	if flags!=0{return syscall.EOPNOTSUPP};if n.perms&PermDelete==0{return syscall.EACCES};if e:=n.checkMode(0300);e!=0{return e};if !validFuseName(name)||!validFuseName(newName){return syscall.EINVAL}
	dest,ok:=newParent.(*couchbaseFuseNode);if !ok||dest.store!=n.store{return syscall.EXDEV};if dest.perms&PermWrite==0{return syscall.EACCES};if e:=dest.checkMode(0300);e!=0{return e}
	return fuseErr(n.store.Rename(ctx,n.child(name),dest.child(newName)))
}
func (n *couchbaseFuseNode) Unlink(ctx context.Context,name string)syscall.Errno{
	if n.perms&PermDelete==0{return syscall.EACCES};if e:=n.checkMode(0300);e!=0{return e};if !validFuseName(name){return syscall.EINVAL};if err := n.store.Remove(ctx, n.child(name), false); err != nil { log.Printf("FUSE unlink %q failed: %v", n.child(name), err); return fuseErr(err) }; return 0
}
func (n *couchbaseFuseNode) Rmdir(ctx context.Context,name string)syscall.Errno{
	if n.perms&PermDelete==0{return syscall.EACCES};if e:=n.checkMode(0300);e!=0{return e};if !validFuseName(name){return syscall.EINVAL};return fuseErr(n.store.Remove(ctx,n.child(name),true))
}
func fuseCreateWriteOptions(flags, mode uint32) storage.WriteOptions {
	return storage.WriteOptions{
		Mode: os.FileMode(mode),
		PreserveExisting: flags&uint32(syscall.O_TRUNC) == 0,
		Exclusive: flags&uint32(syscall.O_EXCL) != 0,
	}
}

func (n *couchbaseFuseNode) Create(ctx context.Context,name string,flags,mode uint32,out *fuse.EntryOut)(*fs.Inode,fs.FileHandle,uint32,syscall.Errno){
	if n.perms&PermWrite==0{return nil,nil,0,syscall.EACCES};if e:=n.checkMode(0300);e!=0{return nil,nil,0,e};if !validFuseName(name){return nil,nil,0,syscall.EINVAL}
	childName:=n.child(name)
	writer,err:=n.store.BeginWrite(ctx,childName,fuseCreateWriteOptions(flags, mode))
	if err!=nil{return nil,nil,0,fuseErr(err)}
	child:=&couchbaseFuseNode{store:n.store,name:childName,perms:n.perms,pending:writer}
	inode:=n.NewInode(ctx,child,fs.StableAttr{Mode:syscall.S_IFREG|(mode&0777)})
	out.Mode=syscall.S_IFREG|(mode&0777);out.Size=0;out.Uid=uint32(os.Getuid());out.Gid=uint32(os.Getgid());out.Nlink=1
	now:=uint64(time.Now().Unix());out.Mtime,out.Atime,out.Ctime=now,now,now
	return inode,&couchbaseFuseHandle{writer:writer,node:child,append:flags&uint32(syscall.O_APPEND)!=0},fuse.FOPEN_DIRECT_IO,0
}
func (h *couchbaseFuseHandle) Read(ctx context.Context,dest []byte,off int64)(fuse.ReadResult,syscall.Errno){
	var n int;var err error
	if h.writer!=nil{n,err=h.writer.ReadAt(dest,off)}else if h.reader!=nil{n,err=h.reader.ReadAt(dest,off)}else{return nil,syscall.EBADF}
	if err!=nil&&!errors.Is(err,io.EOF){log.Printf("FUSE read %q offset=%d length=%d: %v",h.node.currentPath(),off,len(dest),err);return nil,fuseErr(err)};return fuse.ReadResultData(dest[:n]),0
}
func (h *couchbaseFuseHandle) Write(ctx context.Context,data []byte,off int64)(uint32,syscall.Errno){
	if h.writer==nil{return 0,syscall.EBADF};var n int;var err error
	if h.append{n,err=h.writer.Append(data)}else{n,err=h.writer.WriteAt(data,off)}
	if err!=nil{return uint32(n),fuseErr(err)};return uint32(n),0
}
func (h *couchbaseFuseHandle) Flush(context.Context)syscall.Errno{if h.writer==nil{return 0};return fuseErr(h.writer.Sync())}
func (h *couchbaseFuseHandle) Fsync(context.Context,uint32)syscall.Errno{if h.writer==nil{return 0};return fuseErr(h.writer.Sync())}
func (h *couchbaseFuseHandle) Release(context.Context)syscall.Errno{
	if h.writer!=nil{
		err:=h.writer.Close()
		if err!=nil {
			// A failed publication must not strand its private inode or reserve
			// the target name after the kernel releases the handle.
			name := ""
			if h.node != nil { name = h.node.currentPath() }
			if abortErr:=h.writer.Abort();abortErr!=nil {
				log.Printf("FUSE abort failed publication %q: %v (close error: %v)",name,abortErr,err)
			}
		}
		if h.node!=nil{
			h.node.clearPending(h.writer)
			if err==nil {
				// CompactFS publishes writes by replacing the target inode with
				// the committed private inode. Invalidate the kernel's cached
				// (parent,name) dentry so the next open performs LOOKUP and
				// receives the newly published inode. Existing open handles
				// retain their original inode, as POSIX requires.
				if name,parent:=h.node.Inode.Parent();parent!=nil {
					if notifyErr:=parent.NotifyEntry(name);notifyErr!=0 {
						log.Printf("FUSE invalidate committed entry %q: %v",h.node.currentPath(),notifyErr)
					}
				}
			}
		}
		return fuseErr(err)
	}
	if h.reader!=nil{return fuseErr(h.reader.Close())};return 0
}

func runCompactFSFuse(store *UserStore,manager *compactstorage.Manager,username,mountpoint string)error{
	if username==""||mountpoint==""{return errors.New("usage: v-sftp mount-fuse <username> <mountpoint>")}
	if manager==nil{return errors.New("CompactFS volume manager is not initialised")}
	absolute,err:=prepareDatabaseFuseMountpoint(mountpoint);if err!=nil{return err}
	user,err:=store.FetchUserByUsername(context.Background(),username);if err!=nil{return err};if user.Disabled{return errors.New("user is disabled")}
	if user.Perms&PermRead==0||user.Perms&PermList==0{return errors.New("FUSE browsing requires read and list permissions")}
	filesystem,err:=manager.ForUser(context.Background(),user.ID);if err!=nil{return err}
	root:=&couchbaseFuseNode{store:filesystem,name:"",perms:user.Perms}
	noCache:=time.Duration(0)
	server,err:=fs.Mount(absolute,root,&fs.Options{EntryTimeout:&noCache,AttrTimeout:&noCache,MountOptions:fuse.MountOptions{FsName:"v-sftp",Name:"v-sftp CompactFS view",Options:[]string{"default_permissions"}}})
	if err!=nil{return err}
	stop:=make(chan os.Signal,1);signal.Notify(stop,syscall.SIGINT,syscall.SIGTERM,syscall.SIGHUP);defer signal.Stop(stop)
	done:=make(chan struct{});go func(){server.Wait();close(done)}()
	select{case<-done:case sig:=<-stop:if err:=server.Unmount();err!=nil{return fmt.Errorf("unmount FUSE filesystem after %s: %w",sig,err)};<-done}
	return nil
}

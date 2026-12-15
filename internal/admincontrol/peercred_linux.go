//go:build linux

package admincontrol

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func peerUID(conn net.Conn)(int,error){
	unixConn,ok:=conn.(*net.UnixConn);if !ok{return 0,errors.New("not a Unix connection")}
	raw,err:=unixConn.SyscallConn();if err!=nil{return 0,err}
	var uid int;var controlErr error
	if err:=raw.Control(func(fd uintptr){cred,e:=unix.GetsockoptUcred(int(fd),unix.SOL_SOCKET,unix.SO_PEERCRED);if e!=nil{controlErr=e;return};uid=int(cred.Uid)});err!=nil{return 0,err}
	if controlErr!=nil{return 0,controlErr}
	_ = syscall.EBADF
	return uid,nil
}

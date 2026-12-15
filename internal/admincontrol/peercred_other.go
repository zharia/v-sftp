//go:build !linux

package admincontrol

import (
	"errors"
	"net"
)

func peerUID(net.Conn)(int,error){return 0,errors.New("peer credential verification is unsupported on this platform")}

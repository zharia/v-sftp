//go:build linux

package admincontrol

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/admin"
)

type fakeManagement struct {
	mu sync.Mutex
	users []admin.UserSummary
	disabled map[int]bool
	created int
}
func (f *fakeManagement) ListUsers(context.Context)([]admin.UserSummary,error){f.mu.Lock();defer f.mu.Unlock();return append([]admin.UserSummary(nil),f.users...),nil}
func (f *fakeManagement) SetUserDisabled(_ context.Context,id int,value bool)error{f.mu.Lock();defer f.mu.Unlock();f.disabled[id]=value;return nil}
func (f *fakeManagement) SetUserPermissions(context.Context,int,uint8)error{return nil}
func (f *fakeManagement) CreatePublicKeyUser(context.Context,string,string,string,string,uint8)(int,error){f.mu.Lock();defer f.mu.Unlock();f.created++;return 100+f.created,nil}
func (f *fakeManagement) CreatePasswordUser(context.Context,string,string,string,string,uint8)(int,error){f.mu.Lock();defer f.mu.Unlock();f.created++;return 100+f.created,nil}
func (f *fakeManagement) InspectStorage(context.Context)(StorageReport,error){return StorageReport{Backend:"database",DatabaseStatus:"connected",IntegrityStatus:"ok"},nil}

func TestVersionedManagementClientAndAuditIdentity(t *testing.T){
	dir:=t.TempDir();path:=filepath.Join(dir,"admin.sock");logPath:=filepath.Join(dir,"sftp.log")
	service:=&fakeManagement{users:[]admin.UserSummary{{ID:7,Username:"operator",DisplayName:"Operator",GroupName:"staff",Perms:3}},disabled:map[int]bool{}}
	var audit Actor;var operation,target string
	server,err:=ListenWithManagement(path,func()Snapshot{return Snapshot{}},logPath,service,func(a Actor,o,tgt string){audit=a;operation=o;target=tgt})
	if err!=nil{t.Fatal(err)};defer server.Close()
	client:=NewClient(path);ctx,cancel:=context.WithTimeout(context.Background(),2*time.Second);defer cancel()
	users,err:=client.ListUsers(ctx);if err!=nil{t.Fatal(err)}
	if len(users)!=1||users[0].ID!=7||users[0].Username!="operator"{t.Fatalf("unexpected users: %#v",users)}
	if err:=client.SetUserDisabled(ctx,7,true);err!=nil{t.Fatal(err)}
	if !service.disabled[7]||audit.UID!=os.Getuid()||operation!="users.set_disabled"||target!="user_id=7 disabled=true"{t.Fatalf("mutation/audit mismatch: disabled=%v actor=%#v op=%s target=%s",service.disabled[7],audit,operation,target)}
}

func TestMutationRequestIDIsIdempotentAndBoundToPayload(t *testing.T){
	dir:=t.TempDir();service:=&fakeManagement{disabled:map[int]bool{}}
	server,err:=ListenWithManagement(filepath.Join(dir,"admin.sock"),func()Snapshot{return Snapshot{}},filepath.Join(dir,"log"),service,nil)
	if err!=nil{t.Fatal(err)};defer server.Close()
	send:=func(payload string)protocolResponse{
		conn,err:=(&net.Dialer{}).Dial("unix",filepath.Join(dir,"admin.sock"));if err!=nil{t.Fatal(err)};defer conn.Close()
		_,_=io.WriteString(conn,payload+"\n");var result protocolResponse
		if err:=json.NewDecoder(conn).Decode(&result);err!=nil{t.Fatal(err)};return result
	}
	body:=`{"schema_version":"1","request_id":"stable-1","operation":"users.create_public_key","payload":{"username":"test","display_name":"Test","group_name":"staff","public_key":"ssh-ed25519 AAAA","permissions":3}}`
	first:=send(body);second:=send(body)
	if !first.OK||!second.OK||service.created!=1{t.Fatalf("duplicate mutation was not idempotent: first=%#v second=%#v created=%d",first,second,service.created)}
	conflict:=send(`{"schema_version":"1","request_id":"stable-1","operation":"users.create_public_key","payload":{"username":"other","display_name":"Other","group_name":"staff","public_key":"ssh-ed25519 AAAA","permissions":3}}`)
	if conflict.OK||conflict.Error==nil||conflict.Error.Code!="REQUEST_ID_CONFLICT"||service.created!=1{t.Fatalf("request ID conflict not rejected: %#v",conflict)}
}

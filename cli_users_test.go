//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
)

type cliManagementFixture struct {
	users []admin.UserSummary
	disabledCalls int
	permissionCalls int
	createCalls int
}
func (f *cliManagementFixture) ListUsers(context.Context)([]admin.UserSummary,error){return append([]admin.UserSummary(nil),f.users...),nil}
func (f *cliManagementFixture) SetUserDisabled(_ context.Context,id int,disabled bool)error{
	f.disabledCalls++
	for i:=range f.users{if f.users[i].ID==id{f.users[i].Disabled=disabled;return nil}}
	return fmt.Errorf("user not found")
}
func (f *cliManagementFixture) SetUserPermissions(_ context.Context,id int,perms uint8)error{
	f.permissionCalls++
	for i:=range f.users{if f.users[i].ID==id{f.users[i].Perms=perms;return nil}}
	return fmt.Errorf("user not found")
}
func (f *cliManagementFixture) CreatePublicKeyUser(_ context.Context,username,displayName,groupName,key string,perms uint8)(int,error){
	f.createCalls++;f.users=append(f.users,admin.UserSummary{ID:42,Username:username,DisplayName:displayName,GroupName:groupName,Perms:perms});return 42,nil
}
func (f *cliManagementFixture) CreatePasswordUser(_ context.Context,username,displayName,groupName,password string,perms uint8)(int,error){
	f.createCalls++;f.users=append(f.users,admin.UserSummary{ID:43,Username:username,DisplayName:displayName,GroupName:groupName,Perms:perms});return 43,nil
}
func (f *cliManagementFixture) InspectStorage(context.Context)(admincontrol.StorageReport,error){return admincontrol.StorageReport{Backend:"filesystem",DatabaseStatus:"connected",FilesystemRootStatus:"available"},nil}

func withCLIManagement(t *testing.T,fixture *cliManagementFixture)string{
	t.Helper()
	socket:=filepath.Join(t.TempDir(),"admin.sock")
	server,err:=admincontrol.ListenWithManagement(socket,func()admincontrol.Snapshot{return admincontrol.Snapshot{}},filepath.Join(t.TempDir(),"service.log"),fixture,nil)
	if err!=nil{t.Fatal(err)}
	t.Cleanup(func(){_ = server.Close()})
	t.Setenv("ADMIN_SOCKET_PATH",socket)
	return socket
}

func TestCLIUsersReadAndMutationUseDaemonProtocol(t *testing.T){
	fixture:=&cliManagementFixture{users:[]admin.UserSummary{{ID:7,Username:"alice",DisplayName:"Alice",GroupName:"staff",Perms:3}}}
	withCLIManagement(t,fixture)
	var out,stderr strings.Builder
	if code:=runCLI([]string{"--json","users","list"},&out,&stderr);code!=0{t.Fatalf("list exit=%d stderr=%s",code,stderr.String())}
	var response map[string]interface{}
	if err:=json.Unmarshal([]byte(out.String()),&response);err!=nil{t.Fatal(err)}
	if response["ok"]!=true{t.Fatalf("unexpected list response: %#v",response)}
	out.Reset();stderr.Reset()
	args:=[]string{"--json","--request-id","disable-alice-1","users","disable","7","--yes"}
	if code:=runCLI(args,&out,&stderr);code!=0{t.Fatalf("disable exit=%d stderr=%s",code,stderr.String())}
	if err:=json.Unmarshal([]byte(out.String()),&response);err!=nil{t.Fatal(err)}
	if response["request_id"]!="disable-alice-1"||response["ok"]!=true{t.Fatalf("request correlation failed: %#v",response)}
	out.Reset();stderr.Reset()
	if code:=runCLI(args,&out,&stderr);code!=0{t.Fatalf("retry exit=%d stderr=%s",code,stderr.String())}
	if fixture.disabledCalls!=1{t.Fatalf("identical retry executed %d mutations, want 1",fixture.disabledCalls)}
	if !fixture.users[0].Disabled{t.Fatal("account was not disabled")}
}

func TestCLIUsersCreateUsesBoundedPublicKeyFileAndRequestID(t *testing.T){
	fixture:=&cliManagementFixture{}
	withCLIManagement(t,fixture)
	keyPath:=filepath.Join(t.TempDir(),"alice.pub")
	if err:=os.WriteFile(keyPath,[]byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeKeyMaterial user@example"),0600);err!=nil{t.Fatal(err)}
	var out,stderr strings.Builder
	args:=[]string{"--json","--request-id","create-alice-1","users","create","--username","alice","--display-name","Alice Example","--group","staff","--public-key-file",keyPath,"--yes"}
	if code:=runCLI(args,&out,&stderr);code!=0{t.Fatalf("create exit=%d stderr=%s",code,stderr.String())}
	var response map[string]interface{}
	if err:=json.Unmarshal([]byte(out.String()),&response);err!=nil{t.Fatal(err)}
	if response["request_id"]!="create-alice-1"||response["ok"]!=true||fixture.createCalls!=1{t.Fatalf("unexpected create result: response=%#v calls=%d",response,fixture.createCalls)}
}

func TestCLIRequestIDAndPermissionParsing(t *testing.T){
	opts,_,err:=parseCLIOptions([]string{"--request-id","agent-17","--json","users","list"})
	if err!=nil||opts["request_id"]!="agent-17"{t.Fatalf("request ID parse: opts=%#v err=%v",opts,err)}
	if _,_,err:=parseCLIOptions([]string{"--request-id","bad request"});err==nil{t.Fatal("expected unsafe request ID to be rejected")}
	for input,want:=range map[string]uint8{"r,l":3,"r,w,x":13,"none":0,"x,w,l,r":15}{
		got,err:=parsePermissionFlags(input);if err!=nil||got!=want{t.Fatalf("%q => %d, %v; want %d",input,got,err,want)}
	}
	if _,err:=parsePermissionFlags("r,admin");err==nil{t.Fatal("expected unknown permission to be rejected")}
}

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
)

type fakeManagement struct {
	users []admin.UserSummary
	disabled int
	permissions int
}
func (f *fakeManagement) ListUsers(context.Context)([]admin.UserSummary,error){return f.users,nil}
func (f *fakeManagement) SetUserDisabled(_ context.Context,id int,disabled bool)error{f.disabled++;for i:=range f.users{if f.users[i].ID==id{f.users[i].Disabled=disabled}};return nil}
func (f *fakeManagement) SetUserPermissions(_ context.Context,id int,p uint8)error{f.permissions++;for i:=range f.users{if f.users[i].ID==id{f.users[i].Perms=p}};return nil}
func (f *fakeManagement) CreatePublicKeyUser(context.Context,string,string,string,string,uint8)(int,error){return 9,nil}
func (f *fakeManagement) CreatePasswordUser(context.Context,string,string,string,string,uint8)(int,error){return 10,nil}
func (f *fakeManagement) InspectStorage(context.Context)(admincontrol.StorageReport,error){return admincontrol.StorageReport{Backend:"database",DatabaseStatus:"connected",IntegrityStatus:"ok"},nil}

func setup(t *testing.T)(*Server,*fakeManagement){
	t.Helper();f:=&fakeManagement{users:[]admin.UserSummary{{ID:5,Username:"alice",DisplayName:"Alice",GroupName:"staff",Perms:3}}}
	path:=t.TempDir()+"/admin.sock"
	sock,err:=admincontrol.ListenWithManagement(path,func()admincontrol.Snapshot{return admincontrol.Snapshot{}},t.TempDir()+"/service.log",f,nil)
	if err!=nil{t.Fatal(err)};t.Cleanup(func(){_ = sock.Close()})
	return New(admincontrol.NewClient(path)),f
}
func TestMCPInitializeAndListTools(t *testing.T){
	s,_:=setup(t);input:=bytes.NewBufferString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n")
	var output bytes.Buffer;if err:=s.Serve(context.Background(),input,&output);err!=nil{t.Fatal(err)}
	lines:=strings.Split(strings.TrimSpace(output.String()),"\n");if len(lines)!=2{t.Fatalf("got %d messages: %s",len(lines),output.String())}
	var init map[string]any;if err:=json.Unmarshal([]byte(lines[0]),&init);err!=nil{t.Fatal(err)}
	if init["result"].(map[string]any)["protocolVersion"]!=ProtocolVersion{t.Fatalf("unexpected initialize: %s",lines[0])}
	var listed map[string]any;if err:=json.Unmarshal([]byte(lines[1]),&listed);err!=nil{t.Fatal(err)}
	if len(listed["result"].(map[string]any)["tools"].([]any))!=8{t.Fatalf("unexpected tools: %s",lines[1])}
}
func TestMCPToolCallsRequireConfirmationAndDelegate(t *testing.T){
	s,f:=setup(t)
	call:=func(args string)map[string]any{
		input:=bytes.NewBufferString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"users_set_enabled\",\"arguments\":"+args+"}}\n")
		var output bytes.Buffer;if err:=s.Serve(context.Background(),input,&output);err!=nil{t.Fatal(err)}
		var result map[string]any;if err:=json.Unmarshal(output.Bytes(),&result);err!=nil{t.Fatal(err)}
		return result
	}
	rejected:=call("{\"id\":5,\"enabled\":false}")
	if rejected["result"].(map[string]any)["isError"]!=true||f.disabled!=0{t.Fatal("unconfirmed mutation was not rejected")}
	accepted:=call("{\"id\":5,\"enabled\":false,\"confirm\":true,\"request_id\":\"mcp-disable-alice-1\"}")
	if accepted["result"].(map[string]any)["isError"]!=false||f.disabled!=1||!f.users[0].Disabled{t.Fatal("confirmed mutation did not reach daemon service")}
	retry:=call("{\"id\":5,\"enabled\":false,\"confirm\":true,\"request_id\":\"mcp-disable-alice-1\"}")
	if retry["result"].(map[string]any)["isError"]!=false||f.disabled!=1{t.Fatal("identical MCP retry executed mutation more than once")}
}
func TestMCPMalformedAndOversizedInput(t *testing.T){
	s,_:=setup(t)
	var output bytes.Buffer
	if err:=s.Serve(context.Background(),strings.NewReader("{bad json}\n"),&output);err!=nil{t.Fatal(err)}
	if !strings.Contains(output.String(),"Parse error"){t.Fatalf("missing parse error: %s",output.String())}
	var oversized strings.Builder;oversized.WriteString(strings.Repeat("x",maxMessageBytes+1));oversized.WriteByte('\n')
	if err:=s.Serve(context.Background(),strings.NewReader(oversized.String()),&output);err==nil{t.Fatal("oversized message accepted")}
}

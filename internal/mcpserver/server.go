package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"codelabs.co.zm/v-sftp/internal/admincontrol"
)

const ProtocolVersion = "2025-03-26"
const ServerName = "v-sftp"
const ServerVersion = "1.0.0"
const maxMessageBytes = 128 * 1024

type Server struct { client *admincontrol.Client }
func New(client *admincontrol.Client) *Server { return &Server{client:client} }

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID json.RawMessage `json:"id,omitempty"`
	Method string `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}
type rpcError struct { Code int `json:"code"`; Message string `json:"message"` }
type rpcResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID json.RawMessage `json:"id"`
	Result any `json:"result,omitempty"`
	Error *rpcError `json:"error,omitempty"`
}

func (s *Server) Serve(ctx context.Context, input io.Reader, output io.Writer) error {
	if s==nil || s.client==nil { return errors.New("MCP management client is required") }
	reader:=bufio.NewReaderSize(input,4096)
	for {
		line,err:=reader.ReadBytes(10)
		if len(line)>maxMessageBytes { return errors.New("MCP message exceeds 128 KiB") }
		if len(line)>0 {
			var req rpcRequest
			if decodeErr:=json.Unmarshal(line,&req);decodeErr!=nil {
				if writeErr:=writeMessage(output,rpcResponse{JSONRPC:"2.0",ID:json.RawMessage("null"),Error:&rpcError{Code:-32700,Message:"Parse error"}});writeErr!=nil{return writeErr}
			} else if req.JSONRPC!="2.0" {
				if writeErr:=s.reply(output,req.ID,nil,&rpcError{Code:-32600,Message:"Invalid Request"});writeErr!=nil{return writeErr}
			} else if req.ID==nil {
				if strings.HasPrefix(req.Method,"notifications/") { /* notifications have no response */ } else {
					if writeErr:=s.reply(output,nil,nil,&rpcError{Code:-32600,Message:"Invalid Request"});writeErr!=nil{return writeErr}
				}
			} else {
				result,rpcErr:=s.handle(ctx,req)
				if writeErr:=s.reply(output,req.ID,result,rpcErr);writeErr!=nil{return writeErr}
			}
		}
		if err!=nil { if errors.Is(err,io.EOF){return nil};return err }
	}
}
func (s *Server) reply(w io.Writer,id json.RawMessage,result any,e *rpcError)error{
	if id==nil{id=json.RawMessage("null")}
	return writeMessage(w,rpcResponse{JSONRPC:"2.0",ID:id,Result:result,Error:e})
}
func writeMessage(w io.Writer,v any)error{
	enc:=json.NewEncoder(w);enc.SetEscapeHTML(false);return enc.Encode(v)
}
func (s *Server) handle(ctx context.Context,req rpcRequest)(any,*rpcError){
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion":ProtocolVersion,
			"capabilities":map[string]any{"tools":map[string]any{"listChanged":false}},
			"serverInfo":map[string]string{"name":ServerName,"version":ServerVersion},
			"instructions":"v-sftp MCP adapter. All account operations are delegated to the daemon's local management socket. Mutating calls require confirm=true. Password creation sends the secret through this MCP transport; use only a trusted local MCP client that does not persist tool arguments or transcripts.",
		},nil
	case "ping": return map[string]any{},nil
	case "tools/list": return map[string]any{"tools":toolDefinitions()},nil
	case "tools/call":
		var params struct{Name string `json:"name"`;Arguments map[string]json.RawMessage `json:"arguments"`}
		if err:=json.Unmarshal(req.Params,&params);err!=nil{return nil,&rpcError{Code:-32602,Message:"Invalid params"}}
		result,err:=s.callTool(ctx,params.Name,params.Arguments)
		if err!=nil{return map[string]any{"content":[]any{map[string]string{"type":"text","text":err.Error()}},"isError":true},nil}
		encoded,_:=json.Marshal(result)
		return map[string]any{"content":[]any{map[string]string{"type":"text","text":string(encoded)}},"structuredContent":result,"isError":false},nil
	default:return nil,&rpcError{Code:-32601,Message:"Method not found"}
	}
}
func schema(properties map[string]any,required ...string)map[string]any{
	return map[string]any{"type":"object","properties":properties,"required":required,"additionalProperties":false}
}
func stringProp(description string)map[string]any{return map[string]any{"type":"string","description":description}}
func integerProp(description string)map[string]any{return map[string]any{"type":"integer","minimum":1,"description":description}}
func confirmationProp()map[string]any{return map[string]any{"type":"boolean","const":true,"description":"Must be true to authorize this mutation."}}
func requestIDProp()map[string]any{return map[string]any{"type":"string","minLength":1,"maxLength":128,"pattern":"^[A-Za-z0-9._:-]+$","description":"Optional caller-generated idempotency key. Reuse it only for an identical retry."}}
func (s *Server) clientFor(args map[string]json.RawMessage)*admincontrol.Client{client:=*s.client;if raw,ok:=args["request_id"];ok{var id string;if json.Unmarshal(raw,&id)==nil{client.RequestID=id}};return &client}
func toolDefinitions()[]map[string]any{
	return []map[string]any{
		{"name":"users_list","description":"List accounts. Credential material and filesystem paths are never returned.","inputSchema":schema(map[string]any{})},
		{"name":"storage_status","description":"Report storage backend, database connectivity, filesystem-root availability, and schema status without exposing paths or credentials.","inputSchema":schema(map[string]any{})},
		{"name":"storage_inspect","description":"Inspect virtual-file and payload totals, staged chunks, writer leases, and SQLite integrity where supported. Read-only; does not reclaim or modify data.","inputSchema":schema(map[string]any{})},
		{"name":"users_get","description":"Retrieve one account by numeric ID.","inputSchema":schema(map[string]any{"id":integerProp("Account ID")}, "id")},
		{"name":"users_set_enabled","description":"Enable or disable an account. Does not terminate existing SSH transports. Requires explicit confirmation.","inputSchema":schema(map[string]any{"id":integerProp("Account ID"),"enabled":map[string]any{"type":"boolean"},"confirm":confirmationProp(),"request_id":requestIDProp()},"id","enabled","confirm")},
		{"name":"users_set_permissions","description":"Replace the complete permission bitset: read=1, list=2, write=4, delete=8. Requires explicit confirmation.","inputSchema":schema(map[string]any{"id":integerProp("Account ID"),"permissions":map[string]any{"type":"integer","minimum":0,"maximum":15},"confirm":confirmationProp(),"request_id":requestIDProp()},"id","permissions","confirm")},
		{"name":"users_create_public_key","description":"Create an account authenticated by one OpenSSH public key. Requires explicit confirmation.","inputSchema":schema(map[string]any{"username":stringProp("Unique account username"),"display_name":stringProp("Display name"),"group_name":stringProp("Group name"),"public_key":stringProp("Single OpenSSH public key"),"permissions":map[string]any{"type":"integer","minimum":0,"maximum":15,"default":3},"confirm":confirmationProp(),"request_id":requestIDProp()},"username","display_name","group_name","public_key","confirm")},
		{"name":"users_create_password","description":"Create a password-authenticated account. The password is transmitted in MCP tool arguments; only use a trusted local MCP client that protects arguments and transcripts. Requires explicit confirmation.","inputSchema":schema(map[string]any{"username":stringProp("Unique account username"),"display_name":stringProp("Display name"),"group_name":stringProp("Group name"),"password":stringProp("Initial password, 12-72 bytes"),"permissions":map[string]any{"type":"integer","minimum":0,"maximum":15,"default":3},"confirm":confirmationProp(),"request_id":requestIDProp()},"username","display_name","group_name","password","confirm")},
	}
}
func stringArg(args map[string]json.RawMessage,key string)(string,error){
	raw,ok:=args[key];if !ok{return "",fmt.Errorf("missing required argument %q",key)}
	var value string;if err:=json.Unmarshal(raw,&value);err!=nil||strings.TrimSpace(value)==""{return "",fmt.Errorf("argument %q must be a non-empty string",key)}
	return value,nil
}
func intArg(args map[string]json.RawMessage,key string,min,max int)(int,error){
	raw,ok:=args[key];if !ok{return 0,fmt.Errorf("missing required argument %q",key)}
	var value int;if err:=json.Unmarshal(raw,&value);err!=nil||value<min||value>max{return 0,fmt.Errorf("argument %q must be between %d and %d",key,min,max)}
	return value,nil
}
func confirm(args map[string]json.RawMessage)error{
	raw,ok:=args["confirm"];if !ok{return errors.New("mutation requires confirm=true")}
	var value bool;if json.Unmarshal(raw,&value)!=nil||!value{return errors.New("mutation requires confirm=true")}
	return nil
}
func (s *Server) callTool(ctx context.Context,name string,args map[string]json.RawMessage)(any,error){
	if args==nil{args=map[string]json.RawMessage{}}
	switch name {
	case "users_list":
		users,err:=s.client.ListUsers(ctx);return users,err
	case "storage_status","storage_inspect":
		return s.client.InspectStorage(ctx)
	case "users_get":
		id,err:=intArg(args,"id",1,2147483647);if err!=nil{return nil,err}
		users,err:=s.client.ListUsers(ctx);if err!=nil{return nil,err}
		for _,user:=range users{if user.ID==id{return user,nil}}
		return nil,fmt.Errorf("USER_NOT_FOUND: no account exists with id %d",id)
	case "users_set_enabled":
		if err:=confirm(args);err!=nil{return nil,err}
		id,err:=intArg(args,"id",1,2147483647);if err!=nil{return nil,err}
		raw,ok:=args["enabled"];if !ok{return nil,errors.New("missing enabled")}
		var enabled bool;if err:=json.Unmarshal(raw,&enabled);err!=nil{return nil,errors.New("enabled must be boolean")}
		if err:=s.clientFor(args).SetUserDisabled(ctx,id,!enabled);err!=nil{return nil,err}
		return map[string]any{"id":id,"enabled":enabled},nil
	case "users_set_permissions":
		if err:=confirm(args);err!=nil{return nil,err}
		id,err:=intArg(args,"id",1,2147483647);if err!=nil{return nil,err}
		permissions,err:=intArg(args,"permissions",0,15);if err!=nil{return nil,err}
		if err:=s.clientFor(args).SetUserPermissions(ctx,id,uint8(permissions));err!=nil{return nil,err}
		return map[string]any{"id":id,"permissions":permissions},nil
	case "users_create_public_key":
		if err:=confirm(args);err!=nil{return nil,err}
		username,err:=stringArg(args,"username");if err!=nil{return nil,err}
		display,err:=stringArg(args,"display_name");if err!=nil{return nil,err}
		group,err:=stringArg(args,"group_name");if err!=nil{return nil,err}
		key,err:=stringArg(args,"public_key");if err!=nil{return nil,err}
		permissions:=3;if _,ok:=args["permissions"];ok{permissions,err=intArg(args,"permissions",0,15);if err!=nil{return nil,err}}
		id,err:=s.clientFor(args).CreatePublicKeyUser(ctx,username,display,group,key,uint8(permissions))
		return map[string]any{"id":id,"username":username,"authentication":"public_key"},err
	case "users_create_password":
		if err:=confirm(args);err!=nil{return nil,err}
		username,err:=stringArg(args,"username");if err!=nil{return nil,err}
		display,err:=stringArg(args,"display_name");if err!=nil{return nil,err}
		group,err:=stringArg(args,"group_name");if err!=nil{return nil,err}
		password,err:=stringArg(args,"password");if err!=nil{return nil,err}
		if len(password)<12||len(password)>72{return nil,errors.New("password must contain 12-72 bytes")}
		permissions:=3;if _,ok:=args["permissions"];ok{permissions,err=intArg(args,"permissions",0,15);if err!=nil{return nil,err}}
		id,err:=s.clientFor(args).CreatePasswordUser(ctx,username,display,group,password,uint8(permissions))
		password=""
		return map[string]any{"id":id,"username":username,"authentication":"password"},err
	default:return nil,fmt.Errorf("unknown tool %q",name)
	}
}


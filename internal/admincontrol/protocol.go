package admincontrol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"codelabs.co.zm/v-sftp/internal/admin"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

const ProtocolVersion = "1"
const maxProtocolRequestBytes = 64 * 1024
const maxProtocolResponseBytes = 256 * 1024

var requestIDPattern = regexp.MustCompile("^[A-Za-z0-9._:-]{1,128}$")

type Actor struct { UID int }

type StorageReport struct {
	Backend string `json:"backend"`
	DatabaseDriver string `json:"database_driver"`
	DatabaseStatus string `json:"database_status"`
	DatabaseLatencyMS int64 `json:"database_latency_ms"`
	UserCount int64 `json:"user_count"`
	FilesystemRootStatus string `json:"filesystem_root_status"`
	FilesystemSchemaVersion int `json:"filesystem_schema_version"`
	IntegrityStatus string `json:"integrity_status"`
	VirtualFileCount int64 `json:"virtual_file_count"`
	PayloadBytes int64 `json:"payload_bytes"`
	StagedChunkCount int64 `json:"staged_chunk_count"`
	WriterLeaseCount int64 `json:"writer_lease_count"`
	ExpiredWriterLeaseCount int64 `json:"expired_writer_lease_count"`
	DatabasePayloadMetricsAvailable bool `json:"database_payload_metrics_available"`
}
type ManagementService interface {
	ListUsers(context.Context) ([]admin.UserSummary, error)
	SetUserDisabled(context.Context, int, bool) error
	SetUserPermissions(context.Context, int, uint8) error
	CreatePublicKeyUser(context.Context, string, string, string, string, uint8) (int, error)
	CreatePasswordUser(context.Context, string, string, string, string, uint8) (int, error)
	InspectStorage(context.Context) (StorageReport, error)
}
type AuditFunc func(Actor, string, string)

type protocolRequest struct {
	SchemaVersion string `json:"schema_version"`
	RequestID string `json:"request_id"`
	Operation string `json:"operation"`
	Payload json.RawMessage `json:"payload,omitempty"`
}
type protocolError struct {
	Code string `json:"code"`
	Message string `json:"message"`
	Retryable bool `json:"retryable"`
}
type protocolResponse struct {
	SchemaVersion string `json:"schema_version"`
	RequestID string `json:"request_id"`
	OK bool `json:"ok"`
	Data any `json:"data"`
	Error *protocolError `json:"error"`
}
type cachedResponse struct { fingerprint string; body []byte }

func (s *Server) serveConnection(conn net.Conn, logPath string, snapshot func() Snapshot) error {
	_ = conn.SetDeadline(time.Now().Add(10*time.Second))
	decoder := json.NewDecoder(io.LimitReader(conn, maxProtocolRequestBytes+1))
	var probe map[string]json.RawMessage
	if err := decoder.Decode(&probe); err != nil { return err }
	raw, err := json.Marshal(probe)
	if err != nil { return err }
	if len(raw) > maxProtocolRequestBytes { return errors.New("request size out of bounds") }
	if _, versioned := probe["schema_version"]; versioned {
		return s.handleVersioned(conn, raw)
	}
	var legacy request
	if err := json.Unmarshal(raw, &legacy); err != nil { return err }
	if legacy.Operation == "logs" {
		lines, err := ReadLogTail(logPath, legacy.Limit)
		if err != nil { return json.NewEncoder(conn).Encode(response{Error:"log file unavailable"}) }
		return json.NewEncoder(conn).Encode(response{Logs:lines})
	}
	if legacy.Operation != "snapshot" { return json.NewEncoder(conn).Encode(response{Error:"unsupported operation"}) }
	value := snapshot()
	sortConnections(value.Connections)
	if value.ObservedAt.IsZero() { value.ObservedAt = time.Now().UTC() }
	return json.NewEncoder(conn).Encode(response{Snapshot:&value})
}

func (s *Server) handleVersioned(conn net.Conn, raw []byte) error {
	var req protocolRequest
	if err := json.Unmarshal(raw,&req); err != nil { return err }
	if req.SchemaVersion != ProtocolVersion {
		return writeProtocol(conn,protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"UNSUPPORTED_VERSION",Message:"unsupported protocol schema version"}})
	}
	if !requestIDPattern.MatchString(req.RequestID) {
		return writeProtocol(conn,protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"INVALID_REQUEST_ID",Message:"request_id must contain 1-128 safe characters"}})
	}
	actorUID, identityErr := peerUID(conn)
	if identityErr != nil && isMutation(req.Operation) {
		return writeProtocol(conn,protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"IDENTITY_UNAVAILABLE",Message:"cannot establish local peer identity"}})
	}
	if identityErr != nil { actorUID = -1 }
	fingerprint := sha256.Sum256(raw)
	key := fmt.Sprintf("%d:%s",actorUID,req.RequestID)
	s.requestMu.Lock()
	defer s.requestMu.Unlock()
	if cached, ok := s.requestCache[key]; ok {
		if cached.fingerprint != hex.EncodeToString(fingerprint[:]) {
			return writeProtocol(conn,protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"REQUEST_ID_CONFLICT",Message:"request_id was already used for a different request"}})
		}
		_, err := conn.Write(cached.body)
		return err
	}
	result := s.dispatch(req,Actor{UID:actorUID})
	body, err := json.Marshal(result)
	if err != nil { return err }
	body = append(body, byte(10))
	if len(body)>maxProtocolResponseBytes { return errors.New("response size out of bounds") }
	if isMutation(req.Operation) && result.OK {
		s.requestCache[key]=cachedResponse{fingerprint:hex.EncodeToString(fingerprint[:]),body:body}
		s.requestOrder=append(s.requestOrder,key)
		if len(s.requestOrder)>1024 {
			delete(s.requestCache,s.requestOrder[0])
			s.requestOrder=s.requestOrder[1:]
		}
	}
	_, err = conn.Write(body)
	return err
}

func (s *Server) dispatch(req protocolRequest, actor Actor) protocolResponse {
	result:=protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,OK:true}
	fail:=func(code,message string,retry bool)protocolResponse{return protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:code,Message:message,Retryable:retry}}}
	if s.management==nil { return fail("UNSUPPORTED_OPERATION","management operations are not enabled",false) }
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	switch req.Operation {
	case "users.list":
		users,err:=s.management.ListUsers(ctx);if err!=nil{return fail("INTERNAL_ERROR","could not list users",true)};result.Data=users
	case "storage.inspect":
		report,err:=s.management.InspectStorage(ctx);if err!=nil{return fail("STORAGE_INSPECTION_FAILED","could not inspect storage; verify database and storage configuration",true)};result.Data=report
	case "users.set_disabled":
		var p struct{ID int `json:"id"`;Disabled *bool `json:"disabled"`}
		if err:=json.Unmarshal(req.Payload,&p);err!=nil||p.ID<=0||p.Disabled==nil{return fail("INVALID_ARGUMENT","user id and disabled value are required",false)}
		if err:=s.management.SetUserDisabled(ctx,p.ID,*p.Disabled);err!=nil{return mapServiceError(req,err)}
		if s.audit!=nil{s.audit(actor,"users.set_disabled",fmt.Sprintf("user_id=%d disabled=%t",p.ID,*p.Disabled))}
	case "users.set_permissions":
		var p struct{ID int `json:"id"`;Permissions *uint8 `json:"permissions"`}
		if err:=json.Unmarshal(req.Payload,&p);err!=nil||p.ID<=0||p.Permissions==nil||*p.Permissions &^ uint8(15)!=0{return fail("INVALID_ARGUMENT","user id and supported permission bits are required",false)}
		if err:=s.management.SetUserPermissions(ctx,p.ID,*p.Permissions);err!=nil{return mapServiceError(req,err)}
		if s.audit!=nil{s.audit(actor,"users.set_permissions",fmt.Sprintf("user_id=%d permissions=%d",p.ID,*p.Permissions))}
	case "users.create_public_key":
		var p struct{Username string `json:"username"`;DisplayName string `json:"display_name"`;GroupName string `json:"group_name"`;PublicKey string `json:"public_key"`;Permissions uint8 `json:"permissions"`}
		if err:=json.Unmarshal(req.Payload,&p);err!=nil{return fail("INVALID_ARGUMENT","invalid account payload",false)}
		id,err:=s.management.CreatePublicKeyUser(ctx,p.Username,p.DisplayName,p.GroupName,p.PublicKey,p.Permissions);if err!=nil{return fail("INVALID_ARGUMENT",safeServiceMessage(err),false)}
		result.Data=map[string]int{"id":id};if s.audit!=nil{s.audit(actor,req.Operation,"user_id="+fmt.Sprint(id)+" username="+safeAuditValue(p.Username))}
	case "users.create_password":
		var p struct{Username string `json:"username"`;DisplayName string `json:"display_name"`;GroupName string `json:"group_name"`;Password string `json:"password"`;Permissions uint8 `json:"permissions"`}
		if err:=json.Unmarshal(req.Payload,&p);err!=nil{return fail("INVALID_ARGUMENT","invalid account payload",false)}
		id,err:=s.management.CreatePasswordUser(ctx,p.Username,p.DisplayName,p.GroupName,p.Password,p.Permissions);if err!=nil{return fail("INVALID_ARGUMENT",safeServiceMessage(err),false)}
		result.Data=map[string]int{"id":id};if s.audit!=nil{s.audit(actor,req.Operation,"user_id="+fmt.Sprint(id)+" username="+safeAuditValue(p.Username))}
	default:return fail("UNKNOWN_OPERATION","operation is not supported",false)
	}
	return result
}
func mapServiceError(req protocolRequest,err error)protocolResponse{
	if errors.Is(err,couchbasestorage.ErrAccountNotFound){return protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"USER_NOT_FOUND",Message:"no account exists with the requested id"}}}
	return protocolResponse{SchemaVersion:ProtocolVersion,RequestID:req.RequestID,Error:&protocolError{Code:"INVALID_ARGUMENT",Message:safeServiceMessage(err)}}
}
func safeServiceMessage(err error)string{
	if err==nil{return ""}
	message:=strings.TrimSpace(err.Error())
	if len(message)>240{return "operation rejected"}
	if strings.Contains(strings.ToLower(message),"password"){return "account credentials did not satisfy policy"}
	return message
}
func safeAuditValue(value string)string{
	value=strings.Map(func(r rune)rune{if r<32||r==127{return '_'};return r},value)
	if len(value)>64{return value[:64]}
	return value
}
func isMutation(op string)bool{return strings.HasPrefix(op,"users.set_")||strings.HasPrefix(op,"users.create_")}
func writeProtocol(w io.Writer,r protocolResponse)error{
	enc:=json.NewEncoder(w);return enc.Encode(r)
}

type Client struct { Path string; Timeout time.Duration; RequestID string }
func NewClient(path string)*Client{return &Client{Path:path,Timeout:5*time.Second}}
func (c *Client) call(ctx context.Context,operation string,payload any)(json.RawMessage,error){
	if c==nil||c.Path==""{return nil,errors.New("admin control client is not configured")}
	if ctx==nil{ctx=context.Background()}
	timeout:=c.Timeout;if timeout<=0{timeout=5*time.Second}
	callCtx,cancel:=context.WithTimeout(ctx,timeout);defer cancel()
	conn,err:=(&net.Dialer{}).DialContext(callCtx,"unix",c.Path);if err!=nil{return nil,err};defer conn.Close()
	if deadline,ok:=callCtx.Deadline();ok{_=conn.SetDeadline(deadline)}
	id:=c.RequestID;if id==""{id=fmt.Sprintf("cli-%d",time.Now().UnixNano())}
	req:=protocolRequest{SchemaVersion:ProtocolVersion,RequestID:id,Operation:operation}
	if payload!=nil{req.Payload,_=json.Marshal(payload)}
	if err:=json.NewEncoder(conn).Encode(req);err!=nil{return nil,err}
	var reply protocolResponse
	if err:=json.NewDecoder(io.LimitReader(conn,maxProtocolResponseBytes)).Decode(&reply);err!=nil{return nil,err}
	if reply.SchemaVersion!=ProtocolVersion||reply.RequestID!=id{return nil,errors.New("invalid management protocol response correlation")}
	if !reply.OK{
		if reply.Error==nil{return nil,errors.New("management operation failed without structured error")}
		return nil,fmt.Errorf("%s: %s",reply.Error.Code,reply.Error.Message)
	}
	raw,err:=json.Marshal(reply.Data);return raw,err
}
func (c *Client) ListUsers(ctx context.Context)([]admin.UserSummary,error){
	raw,err:=c.call(ctx,"users.list",nil);if err!=nil{return nil,err};var users []admin.UserSummary;err=json.Unmarshal(raw,&users);return users,err
}
func (c *Client) InspectStorage(ctx context.Context)(StorageReport,error){
	raw,err:=c.call(ctx,"storage.inspect",nil);if err!=nil{return StorageReport{},err};var report StorageReport;err=json.Unmarshal(raw,&report);return report,err
}
func (c *Client) SetUserDisabled(ctx context.Context,id int,disabled bool)error{_,err:=c.call(ctx,"users.set_disabled",map[string]any{"id":id,"disabled":disabled});return err}
func (c *Client) SetUserPermissions(ctx context.Context,id int,permissions uint8)error{_,err:=c.call(ctx,"users.set_permissions",map[string]any{"id":id,"permissions":permissions});return err}
func (c *Client) CreatePublicKeyUser(ctx context.Context,username,displayName,groupName,publicKey string,permissions uint8)(int,error){
	raw,err:=c.call(ctx,"users.create_public_key",map[string]any{"username":username,"display_name":displayName,"group_name":groupName,"public_key":publicKey,"permissions":permissions});if err!=nil{return 0,err};var result struct{ID int `json:"id"`};err=json.Unmarshal(raw,&result);return result.ID,err
}
func (c *Client) CreatePasswordUser(ctx context.Context,username,displayName,groupName,password string,permissions uint8)(int,error){
	raw,err:=c.call(ctx,"users.create_password",map[string]any{"username":username,"display_name":displayName,"group_name":groupName,"password":password,"permissions":permissions});if err!=nil{return 0,err};var result struct{ID int `json:"id"`};err=json.Unmarshal(raw,&result);return result.ID,err
}

package main

import (
 "bufio"
 "context"
 "crypto/rand"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net"
 "net/http"
 "os"
 "strconv"
 "strings"
 "time"
 "codelabs.co.zm/v-sftp/internal/admin"
 "codelabs.co.zm/v-sftp/internal/admincontrol"
 "codelabs.co.zm/v-sftp/internal/mcpserver"
)

var cliVersion = "dev"
const cliSchemaVersion = "1"

func runCLI(args []string, stdout, stderr io.Writer) int {
 opts, args, err := parseCLIOptions(args)
 if err != nil { writeCLIError(stdout,stderr,opts,"INVALID_ARGUMENT",err.Error(),false); return 2 }
 if len(args)>0 && args[0]=="mcp" { if len(args)!=2||args[1]!="serve" { return cliUsageError(stdout,stderr,opts,"usage: v-sftp mcp serve") }; if opts["request_id"].(string)!="" { return cliUsageError(stdout,stderr,opts,"--request-id is not applicable to MCP stdio") }; if err:=mcpserver.New(admincontrol.NewClient(adminSocketPath())).Serve(context.Background(),os.Stdin,stdout);err!=nil{fmt.Fprintln(stderr,"MCP server:",err);return 2};return 0 }
 if len(args)==0 || args[0]=="help" || args[0]=="--help" || args[0]=="-h" { printCLIHelp(stdout,opts); return 0 }
 ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second); defer cancel()
 var data interface{}; var output string; code:=0
 switch args[0] {
 case "version":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp version")}
  data=map[string]string{"version":cliVersion};output="v-sftp "+cliVersion
 case "capabilities":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp capabilities")}
  data=map[string]interface{}{"schema_version":cliSchemaVersion,"read_only":false,"management_schema_version":admincontrol.ProtocolVersion,"mutations_require_confirmation":true,"password_input":"stdin-only","caller_request_ids":true,"management_operations":[]string{"users.list","users.set_disabled","users.set_permissions","users.create_public_key","users.create_password","storage.inspect"},"commands":[]string{"version","capabilities","status","doctor","config show","storage status","storage inspect","users list","users get","users create","users enable","users disable","users permissions","mcp serve","connections list","connections count","logs tail","service health","service readiness","tui","mount-fuse"},"output_formats":[]string{"text","json"},"management_transport":"unix-domain-socket"}
  output="Operational and account-administration CLI; mutations use the daemon management socket."
 case "users":
  userData,userOutput,userCode,userErr:=runUsersCLI(ctx,args[1:],opts)
  if userErr!=nil{writeCLIError(stdout,stderr,opts,userErr.code,userErr.message,userErr.retryable);return userCode}
  data,output,code=userData,userOutput,userCode
 case "status":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp status")}
  s:=collectServiceStatus(ctx);data=s;output=formatServiceStatus(s);if s["readiness"].(map[string]interface{})["status"]!="ready"||s["control_channel"]!="connected"{code=2}
 case "doctor":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp doctor")}
  checks:=runDoctor(ctx)
  report,storageErr:=admincontrol.NewClient(adminSocketPath()).InspectStorage(ctx)
  if storageErr!=nil { checks=append(checks,map[string]interface{}{"name":"storage_inspection","status":"fail","detail":"daemon storage inspection unavailable"}) } else {
   checks=append(checks,map[string]interface{}{"name":"database","status":pass(report.DatabaseStatus=="connected"),"detail":report.DatabaseStatus})
   if report.Backend=="filesystem" { checks=append(checks,map[string]interface{}{"name":"filesystem_root","status":pass(report.FilesystemRootStatus=="available"),"detail":report.FilesystemRootStatus}) }
   if report.Backend=="database" { checks=append(checks,map[string]interface{}{"name":"storage_integrity","status":pass(report.IntegrityStatus=="ok"||report.IntegrityStatus=="connection_ok"),"detail":report.IntegrityStatus}) }
  }
  healthy:=allChecksPass(checks);data=map[string]interface{}{"checks":checks,"healthy":healthy};output=formatDoctor(checks);if !healthy{code=2}
 case "storage":
  if len(args)!=2||(args[1]!="status"&&args[1]!="inspect"){return cliUsageError(stdout,stderr,opts,"usage: v-sftp storage status|inspect")}
  report,e:=admincontrol.NewClient(adminSocketPath()).InspectStorage(ctx)
  if e!=nil{writeCLIError(stdout,stderr,opts,"STORAGE_INSPECTION_FAILED","daemon storage inspection unavailable: "+e.Error(),true);return 2}
  data=report;output=formatStorageReport(report)
  if report.DatabaseStatus!="connected"||(report.Backend=="filesystem"&&report.FilesystemRootStatus!="available")||(report.Backend=="database"&&report.IntegrityStatus!="ok"&&report.IntegrityStatus!="connection_ok"){code=2}
 case "config":
  if len(args)!=2||args[1]!="show"{return cliUsageError(stdout,stderr,opts,"usage: v-sftp config show")}
  c:=safeConfig();data=c;output=formatConfig(c)
 case "connections":
  if len(args)!=2||(args[1]!="list"&&args[1]!="count"){return cliUsageError(stdout,stderr,opts,"usage: v-sftp connections list|count")}
  s,e:=admincontrol.Fetch(ctx,adminSocketPath());if e!=nil{writeCLIError(stdout,stderr,opts,"CONTROL_UNAVAILABLE","cannot read local administrative socket: "+e.Error(),true);return 2}
  if args[1]=="count"{data=map[string]int{"active_connections":s.ActiveConnections};output=strconv.Itoa(s.ActiveConnections)}else{data=s;output=formatConnections(s)}
 case "logs":
  if len(args)<2||args[1]!="tail"{return cliUsageError(stdout,stderr,opts,"usage: v-sftp logs tail [--lines N]")}
  limit:=100
  for i:=2;i<len(args);i++{if args[i]!="--lines"||i+1>=len(args){return cliUsageError(stdout,stderr,opts,"usage: v-sftp logs tail [--lines N]")};i++;n,e:=strconv.Atoi(args[i]);if e!=nil||n<1||n>200{return cliUsageError(stdout,stderr,opts,"--lines must be between 1 and 200")};limit=n}
  lines,e:=admincontrol.FetchLogs(ctx,adminSocketPath(),limit);if e!=nil{writeCLIError(stdout,stderr,opts,"CONTROL_UNAVAILABLE","cannot read logs through local administrative socket: "+e.Error(),true);return 2}
  data=map[string]interface{}{"lines":lines,"count":len(lines),"limit":limit};output=strings.Join(lines,"\n")
 case "service":
  if len(args)!=2||(args[1]!="health"&&args[1]!="readiness"){return cliUsageError(stdout,stderr,opts,"usage: v-sftp service health|readiness")}
  path:="/livez";expected:="live";if args[1]=="readiness"{path="/readyz";expected="ready"}
  h:=probeHealth(ctx,healthURL()+path);data=h;output=fmt.Sprintf("%s (HTTP %d)",h["status"],h["http_status"]);if h["status"]!=expected{code=2}
 default:return cliUsageError(stdout,stderr,opts,"unknown command: "+args[0]+" (run 'v-sftp help')")
 }
 if opts["json"].(bool){writeCLIEnvelope(stdout,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":cliResponseID(opts),"ok":true,"data":data,"error":nil})}else{fmt.Fprintln(stdout,output)}
 return code
}
func parseCLIOptions(args []string)(map[string]interface{},[]string,error){
 o:=map[string]interface{}{"json":false,"request_id":""};rest:=make([]string,0,len(args))
 for i:=0;i<len(args);i++{switch args[i]{case "--json":o["json"]=true;case "--request-id":if i+1>=len(args){return o,nil,errors.New("--request-id requires a value")};i++;if !validCLIRequestID(args[i]){return o,nil,errors.New("--request-id must be 1-128 letters, digits, dot, underscore, colon or hyphen")};o["request_id"]=args[i];case "--output":if i+1>=len(args)||(args[i+1]!="json"&&args[i+1]!="text"){return o,nil,errors.New("--output must be json or text")};i++;o["json"]=args[i]=="json";default:rest=append(rest,args[i])}}
 return o,rest,nil
}
func cliResponseID(opts map[string]interface{})string{if value,ok:=opts["request_id"].(string);ok&&value!=""{return value};return newRequestID()}
func writeCLIEnvelope(w io.Writer,e map[string]interface{}){_=json.NewEncoder(w).Encode(e)}
func writeCLIError(w,stderr io.Writer,o map[string]interface{},code,msg string,retry bool){if o["json"].(bool){writeCLIEnvelope(w,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":cliResponseID(o),"ok":false,"data":nil,"error":map[string]interface{}{"code":code,"message":msg,"retryable":retry}})}else{fmt.Fprintln(stderr,"error:",msg)}}
func cliUsageError(w,stderr io.Writer,o map[string]interface{},msg string)int{writeCLIError(w,stderr,o,"INVALID_ARGUMENT",msg,false);return 2}
func newRequestID()string{var b [12]byte;if _,e:=rand.Read(b[:]);e!=nil{return strconv.FormatInt(time.Now().UnixNano(),16)};return hex.EncodeToString(b[:])}
func adminSocketPath()string{return getEnvOrDefault("ADMIN_SOCKET_PATH","./data/admin.sock")}
func healthURL()string{return "http://"+getEnvOrDefault("HEALTH_ADDR","127.0.0.1:8081")}
func probeHealth(ctx context.Context,url string)map[string]interface{}{
 req,e:=http.NewRequestWithContext(ctx,http.MethodGet,url,nil);if e!=nil{return map[string]interface{}{"status":"unreachable","http_status":0}}
 client:=&http.Client{Timeout:2*time.Second};resp,e:=client.Do(req);if e!=nil{return map[string]interface{}{"status":"unreachable","http_status":0}};defer resp.Body.Close()
 var p struct{Status string};_=json.NewDecoder(io.LimitReader(resp.Body,4096)).Decode(&p);if p.Status==""{p.Status=http.StatusText(resp.StatusCode)}
 return map[string]interface{}{"status":p.Status,"http_status":resp.StatusCode}
}
func collectServiceStatus(ctx context.Context)map[string]interface{}{
 live:=probeHealth(ctx,healthURL()+"/livez");ready:=probeHealth(ctx,healthURL()+"/readyz")
 s:=map[string]interface{}{"liveness":live,"readiness":ready,"control_channel":"unavailable","active_connections":0}
 if snap,e:=admincontrol.Fetch(ctx,adminSocketPath());e==nil{s["control_channel"]="connected";s["active_connections"]=snap.ActiveConnections;s["observed_at"]=snap.ObservedAt}
 return s
}
func runDoctor(ctx context.Context)[]map[string]interface{}{
 c:=safeConfig();checks:=make([]map[string]interface{},0,6)
 for _,k:=range []string{"listen_addr","health_addr"}{if _,_,e:=net.SplitHostPort(c[k]);e!=nil{checks=append(checks,map[string]interface{}{"name":k,"status":"fail","detail":"must be a host:port address"})}else{checks=append(checks,map[string]interface{}{"name":k,"status":"pass"})}}
 if c["admin_socket_path"]==""{checks=append(checks,map[string]interface{}{"name":"admin_socket_path","status":"fail","detail":"path is empty"})}else{checks=append(checks,map[string]interface{}{"name":"admin_socket_path","status":"pass"})}
 s:=collectServiceStatus(ctx);checks=append(checks,map[string]interface{}{"name":"service_liveness","status":pass(s["liveness"].(map[string]interface{})["status"]=="live"),"detail":s["liveness"].(map[string]interface{})["status"]},map[string]interface{}{"name":"service_readiness","status":pass(s["readiness"].(map[string]interface{})["status"]=="ready"),"detail":s["readiness"].(map[string]interface{})["status"]},map[string]interface{}{"name":"admin_control","status":pass(s["control_channel"]=="connected"),"detail":s["control_channel"]})
 return checks
}
func pass(ok bool)string{if ok{return "pass"};return "fail"}
func allChecksPass(c []map[string]interface{})bool{for _,x:=range c{if x["status"]!="pass"{return false}};return true}
func safeConfig()map[string]string{return map[string]string{"listen_addr":getEnvOrDefault("LISTEN_ADDR","0.0.0.0:2022"),"health_addr":getEnvOrDefault("HEALTH_ADDR","127.0.0.1:8081"),"admin_socket_path":adminSocketPath(),"storage_db_dir":getEnvOrDefault("STORAGE_DB_DIR","./data/storage"),"storage_db_name":getEnvOrDefault("STORAGE_DB_NAME","v-sftp"),"filesystem_storage_dir":getEnvOrDefault("FILESYSTEM_STORAGE_DIR","./data/filesystems"),"log_path":getEnvOrDefault("LOG_PATH","./logs/sftp.log")}}
func formatServiceStatus(s map[string]interface{})string{return fmt.Sprintf("Liveness: %s (HTTP %d)\nReadiness: %s (HTTP %d)\nAdmin control: %s\nActive connections: %d",s["liveness"].(map[string]interface{})["status"],s["liveness"].(map[string]interface{})["http_status"],s["readiness"].(map[string]interface{})["status"],s["readiness"].(map[string]interface{})["http_status"],s["control_channel"],s["active_connections"])}
func formatStorageReport(r admincontrol.StorageReport)string{
 var b strings.Builder
 fmt.Fprintf(&b,"Filesystem: %s\nAccount database: %s (%s, %d ms)\nAccounts: %d",r.Backend,r.DatabaseDriver,r.DatabaseStatus,r.DatabaseLatencyMS,r.UserCount)
 if r.DatabasePayloadMetricsAvailable { fmt.Fprintf(&b,"\nVirtual files: %d\nPayload bytes: %d\nStaged chunks: %d\nWriter leases: %d\nExpired leases: %d\nFilesystem schema: %d",r.VirtualFileCount,r.PayloadBytes,r.StagedChunkCount,r.WriterLeaseCount,r.ExpiredWriterLeaseCount,r.FilesystemSchemaVersion) }
 return b.String()
}
func formatConnections(s admincontrol.Snapshot)string{if len(s.Connections)==0{return "No active SSH connections."};var b strings.Builder;for _,c:=range s.Connections{fmt.Fprintf(&b,"%s\t%s\t%s\n",c.Username,c.RemoteAddr,c.ConnectedAt.Format(time.RFC3339))};return strings.TrimRight(b.String(),"\n")}
func formatDoctor(c []map[string]interface{})string{var b strings.Builder;for _,x:=range c{fmt.Fprintf(&b,"%s: %s",x["name"],x["status"]);if detail,ok:=x["detail"].(string);ok&&detail!=""{fmt.Fprintf(&b," (%s)",detail)};b.WriteByte('\n')};return strings.TrimRight(b.String(),"\n")}
func formatConfig(c map[string]string)string{var b strings.Builder;for _,k:=range []string{"listen_addr","health_addr","admin_socket_path","storage_db_dir","storage_db_name","filesystem_storage_dir","log_path"}{fmt.Fprintf(&b,"%s=%s\n",k,c[k])};return strings.TrimRight(b.String(),"\n")}
func printCLIHelp(w io.Writer,o map[string]interface{}){
 h:="v-sftp — SFTP service administration\n\nUsage: v-sftp [--json|--output json] [--request-id ID] <command> [arguments]\n\nCommands:\n  version                 Print version\n  capabilities            Describe supported commands and output contract\n  status                  Summarise service health and active connections\n  users list|get|create|enable|disable|permissions  Manage accounts\n  mcp serve               Run the stdio Model Context Protocol server\n  doctor                  Run read-only configuration and service checks\n  config show             Show non-secret effective configuration\n  storage status|inspect  Inspect storage health and integrity\n  connections list|count  Inspect active SSH transports\n  logs tail [--lines N]   Read up to 200 recent log lines\n  service health|readiness Probe HTTP health endpoints\n  tui                     Launch interactive administration TUI\n  mount-fuse USER MOUNTPOINT Mount a CompactFS account root (legacy alias: mount-couchbase-fuse)\n\nJSON mode emits one versioned envelope on stdout; diagnostics are not mixed into JSON."
 if o["json"].(bool){writeCLIEnvelope(w,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":newRequestID(),"ok":true,"data":map[string]string{"help":h},"error":nil})}else{fmt.Fprintln(w,h)}
}

type cliCommandError struct { code string; message string; retryable bool }
func cliErr(code,message string,retryable bool)*cliCommandError{return &cliCommandError{code:code,message:message,retryable:retryable}}

func runUsersCLI(ctx context.Context,args []string,opts map[string]interface{})(interface{},string,int,*cliCommandError){
 if len(args)==0{return nil,"",2,cliErr("INVALID_ARGUMENT","usage: v-sftp users list|get|create|enable|disable|permissions",false)}
 client:=admincontrol.NewClient(adminSocketPath());client.RequestID=opts["request_id"].(string)
 switch args[0]{
 case "list":
  if len(args)!=1{return nil,"",2,cliErr("INVALID_ARGUMENT","usage: v-sftp users list",false)}
  users,err:=client.ListUsers(ctx);if err!=nil{return nil,"",2,managementCLIError(err)}
  return users,formatUsers(users),0,nil
 case "get":
  if len(args)!=2{return nil,"",2,cliErr("INVALID_ARGUMENT","usage: v-sftp users get ID",false)}
  id,err:=strconv.Atoi(args[1]);if err!=nil||id<=0{return nil,"",2,cliErr("INVALID_ARGUMENT","user ID must be a positive integer",false)}
  users,err:=client.ListUsers(ctx);if err!=nil{return nil,"",2,managementCLIError(err)}
  for _,user:=range users{if user.ID==id{return user,formatUser(user),0,nil}}
  return nil,"",2,cliErr("USER_NOT_FOUND","no account exists with the requested id",false)
 case "enable","disable":
  if len(args)<2||len(args)>3{return nil,"",2,cliErr("INVALID_ARGUMENT","usage: v-sftp users enable|disable ID [--yes]",false)}
  id,err:=strconv.Atoi(args[1]);if err!=nil||id<=0{return nil,"",2,cliErr("INVALID_ARGUMENT","user ID must be a positive integer",false)}
  yes:=len(args)==3&&args[2]=="--yes";if len(args)==3&&!yes{return nil,"",2,cliErr("INVALID_ARGUMENT","only --yes is supported here",false)}
  disabled:=args[0]=="disable"
  if !confirmCLIAction(fmt.Sprintf("Set user %d disabled=%t",id,disabled),yes,false){return nil,"",1,cliErr("CONFIRMATION_REQUIRED","operation cancelled or requires --yes",false)}
  if err:=client.SetUserDisabled(ctx,id,disabled);err!=nil{return nil,"",2,managementCLIError(err)}
  return map[string]interface{}{"id":id,"disabled":disabled},fmt.Sprintf("User %d %s.",id,accountState(disabled)),0,nil
 case "permissions":
  if (len(args)!=4&&len(args)!=5)||args[2]!="--permissions"||(len(args)==5&&args[4]!="--yes"){return nil,"",2,cliErr("INVALID_ARGUMENT","usage: v-sftp users permissions ID --permissions r,l,w,x [--yes]",false)}
  id,err:=strconv.Atoi(args[1]);if err!=nil||id<=0{return nil,"",2,cliErr("INVALID_ARGUMENT","user ID must be a positive integer",false)}
  perms,err:=parsePermissionFlags(args[3]);if err!=nil{return nil,"",2,cliErr("INVALID_ARGUMENT",err.Error(),false)}
  yes:=len(args)==5&&args[4]=="--yes";if !confirmCLIAction(fmt.Sprintf("Replace user %d permissions with %s",id,permissionNames(perms)),yes,false){return nil,"",1,cliErr("CONFIRMATION_REQUIRED","permission replacement cancelled; non-interactive use requires --yes",false)}
  if err:=client.SetUserPermissions(ctx,id,perms);err!=nil{return nil,"",2,managementCLIError(err)}
  return map[string]interface{}{"id":id,"permissions":perms},fmt.Sprintf("User %d permissions set to %s.",id,permissionNames(perms)),0,nil
 case "create":return runCreateUserCLI(ctx,args[1:],opts["request_id"].(string))
 default:return nil,"",2,cliErr("INVALID_ARGUMENT","unknown users command; use list, get, create, enable, disable or permissions",false)
 }
}

func runCreateUserCLI(ctx context.Context,args []string,requestID string)(interface{},string,int,*cliCommandError){
 values:=map[string]string{};yes:=false;passwordStdin:=false
 for i:=0;i<len(args);i++{
  switch args[i]{
  case "--yes":yes=true
  case "--password-stdin":passwordStdin=true
  case "--username","--display-name","--group","--permissions","--public-key-file":
   if i+1>=len(args){return nil,"",2,cliErr("INVALID_ARGUMENT",args[i]+" requires a value",false)}
   key:=args[i];i++;values[key]=args[i]
  default:return nil,"",2,cliErr("INVALID_ARGUMENT","unknown create option: "+args[i],false)
  }
 }
 for _,key:=range []string{"--username","--display-name","--group"}{if strings.TrimSpace(values[key])==""{return nil,"",2,cliErr("INVALID_ARGUMENT",key+" is required",false)}}
 perms:=uint8(3);var err error
 if value,ok:=values["--permissions"];ok{perms,err=parsePermissionFlags(value);if err!=nil{return nil,"",2,cliErr("INVALID_ARGUMENT",err.Error(),false)}}
 if passwordStdin&&values["--public-key-file"]!=""{return nil,"",2,cliErr("INVALID_ARGUMENT","choose either --password-stdin or --public-key-file",false)}
 if !passwordStdin&&values["--public-key-file"]==""{return nil,"",2,cliErr("INVALID_ARGUMENT","one of --public-key-file or --password-stdin is required",false)}
 if !confirmCLIAction("Create account "+values["--username"],yes,passwordStdin){return nil,"",1,cliErr("CONFIRMATION_REQUIRED","account creation cancelled; non-interactive use requires --yes",false)}
 client:=admincontrol.NewClient(adminSocketPath());client.RequestID=requestID
 if passwordStdin{
  raw,readErr:=io.ReadAll(io.LimitReader(os.Stdin,4097));if readErr!=nil{return nil,"",2,cliErr("INPUT_ERROR","could not read password from stdin",false)}
  if len(raw)>4096{return nil,"",2,cliErr("INPUT_TOO_LARGE","password input exceeds 4096 bytes",false)}
  password:=strings.TrimSuffix(strings.TrimSuffix(string(raw),"\n"),"\r")
  if len(password)<12||len(password)>72{return nil,"",2,cliErr("INVALID_ARGUMENT","password must contain 12-72 bytes",false)}
  id,createErr:=client.CreatePasswordUser(ctx,values["--username"],values["--display-name"],values["--group"],password,perms);password=""
  if createErr!=nil{return nil,"",2,managementCLIError(createErr)}
  return map[string]interface{}{"id":id,"username":values["--username"],"authentication":"password"},fmt.Sprintf("Created password account %s (id %d).",values["--username"],id),0,nil
 }
 file,openErr:=os.Open(values["--public-key-file"]);if openErr!=nil{return nil,"",2,cliErr("INPUT_ERROR","could not open public-key file",false)};defer file.Close()
 raw,readErr:=io.ReadAll(io.LimitReader(file,16*1024+1));if readErr!=nil{return nil,"",2,cliErr("INPUT_ERROR","could not read public-key file",false)}
 if len(raw)>16*1024{return nil,"",2,cliErr("INPUT_TOO_LARGE","public-key file exceeds 16 KiB",false)}
 id,createErr:=client.CreatePublicKeyUser(ctx,values["--username"],values["--display-name"],values["--group"],string(raw),perms)
 if createErr!=nil{return nil,"",2,managementCLIError(createErr)}
 return map[string]interface{}{"id":id,"username":values["--username"],"authentication":"public_key"},fmt.Sprintf("Created public-key account %s (id %d).",values["--username"],id),0,nil
}

func validCLIRequestID(value string)bool{if len(value)<1||len(value)>128{return false};for _,r:=range value{if !(r>='a'&&r<='z')&&!(r>='A'&&r<='Z')&&!(r>='0'&&r<='9')&&r!='.'&&r!='_'&&r!=':'&&r!='-'{return false}};return true}
func confirmCLIAction(description string,yes,passwordInput bool)bool{
 if yes{return true};if passwordInput{return false}
 info,err:=os.Stdin.Stat();if err!=nil||info.Mode()&os.ModeCharDevice==0{return false}
 fmt.Fprintf(os.Stderr,"%s [y/N] ",description)
 answer,err:=bufio.NewReader(os.Stdin).ReadString('\n')
 return err==nil&&(strings.EqualFold(strings.TrimSpace(answer),"y")||strings.EqualFold(strings.TrimSpace(answer),"yes"))
}
func parsePermissionFlags(value string)(uint8,error){
 if strings.EqualFold(strings.TrimSpace(value),"none"){return 0,nil};if strings.TrimSpace(value)==""{return 0,fmt.Errorf("permissions must be a comma-separated combination of r,l,w,x")}
 var bits uint8
 for _,part:=range strings.Split(strings.ToLower(value),","){switch strings.TrimSpace(part){case "r":bits|=1;case "l":bits|=2;case "w":bits|=4;case "x":bits|=8;default:return 0,fmt.Errorf("unsupported permission %q; use r,l,w,x",part)}}
 return bits,nil
}
func permissionNames(bits uint8)string{
 var names []string
 for _,item:=range []struct{bit uint8;name string}{{1,"r"},{2,"l"},{4,"w"},{8,"x"}}{if bits&item.bit!=0{names=append(names,item.name)}}
 if len(names)==0{return "none"};return strings.Join(names,",")
}
func formatUsers(users []admin.UserSummary)string{
 if len(users)==0{return "No SFTP accounts."};var b strings.Builder
 for _,user:=range users{fmt.Fprintf(&b,"%d\t%s\t%s\t%s\t%s\t%s\n",user.ID,user.Username,user.DisplayName,user.GroupName,permissionNames(user.Perms),accountState(user.Disabled))}
 return strings.TrimRight(b.String(),"\n")
}
func formatUser(user admin.UserSummary)string{return fmt.Sprintf("ID: %d\nUsername: %s\nDisplay name: %s\nGroup: %s\nPermissions: %s\nStatus: %s",user.ID,user.Username,user.DisplayName,user.GroupName,permissionNames(user.Perms),accountState(user.Disabled))}
func accountState(disabled bool)string{if disabled{return "disabled"};return "enabled"}
func managementCLIError(err error)*cliCommandError{
 message:=err.Error()
 for _,code:=range []string{"USER_NOT_FOUND","INVALID_ARGUMENT","REQUEST_ID_CONFLICT","IDENTITY_UNAVAILABLE","UNSUPPORTED_VERSION","UNKNOWN_OPERATION"}{if strings.HasPrefix(message,code+":"){return cliErr(code,strings.TrimSpace(strings.TrimPrefix(message,code+":")),false)}}
 return cliErr("CONTROL_UNAVAILABLE",message,true)
}

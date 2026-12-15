package main

import (
 "context"
 "crypto/rand"
 "encoding/hex"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net"
 "net/http"
 "strconv"
 "strings"
 "time"
 "codelabs.co.zm/v-sftp/internal/admincontrol"
)

var cliVersion = "dev"
const cliSchemaVersion = "1"

func runCLI(args []string, stdout, stderr io.Writer) int {
 opts, args, err := parseCLIOptions(args)
 if err != nil { writeCLIError(stdout,stderr,opts,"INVALID_ARGUMENT",err.Error(),false); return 2 }
 if len(args)==0 || args[0]=="help" || args[0]=="--help" || args[0]=="-h" { printCLIHelp(stdout,opts); return 0 }
 ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second); defer cancel()
 var data interface{}; var output string; code:=0
 switch args[0] {
 case "version":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp version")}
  data=map[string]string{"version":cliVersion};output="v-sftp "+cliVersion
 case "capabilities":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp capabilities")}
  data=map[string]interface{}{"schema_version":cliSchemaVersion,"read_only":true,"management_schema_version":admincontrol.ProtocolVersion,"management_operations":[]string{"users.list","users.set_disabled","users.set_permissions","users.create_public_key","users.create_password"},"commands":[]string{"version","capabilities","status","doctor","config show","connections list","connections count","logs tail","service health","service readiness"},"output_formats":[]string{"text","json"},"management_transport":"unix-domain-socket"}
  output="Read-only operational CLI; JSON output and Unix-socket telemetry are available."
 case "status":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp status")}
  s:=collectServiceStatus(ctx);data=s;output=formatServiceStatus(s);if s["readiness"].(map[string]interface{})["status"]!="ready"||s["control_channel"]!="connected"{code=2}
 case "doctor":
  if len(args)!=1{return cliUsageError(stdout,stderr,opts,"usage: v-sftp doctor")}
  checks:=runDoctor(ctx);healthy:=allChecksPass(checks);data=map[string]interface{}{"checks":checks,"healthy":healthy};output=formatDoctor(checks);if !healthy{code=2}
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
 if opts["json"].(bool){writeCLIEnvelope(stdout,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":newRequestID(),"ok":true,"data":data,"error":nil})}else{fmt.Fprintln(stdout,output)}
 return code
}
func parseCLIOptions(args []string)(map[string]interface{},[]string,error){
 o:=map[string]interface{}{"json":false};rest:=make([]string,0,len(args))
 for i:=0;i<len(args);i++{switch args[i]{case "--json":o["json"]=true;case "--output":if i+1>=len(args)||(args[i+1]!="json"&&args[i+1]!="text"){return o,nil,errors.New("--output must be json or text")};i++;o["json"]=args[i]=="json";default:rest=append(rest,args[i])}}
 return o,rest,nil
}
func writeCLIEnvelope(w io.Writer,e map[string]interface{}){_=json.NewEncoder(w).Encode(e)}
func writeCLIError(w,stderr io.Writer,o map[string]interface{},code,msg string,retry bool){if o["json"].(bool){writeCLIEnvelope(w,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":newRequestID(),"ok":false,"data":nil,"error":map[string]interface{}{"code":code,"message":msg,"retryable":retry}})}else{fmt.Fprintln(stderr,"error:",msg)}}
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
func safeConfig()map[string]string{return map[string]string{"listen_addr":getEnvOrDefault("LISTEN_ADDR","0.0.0.0:2022"),"health_addr":getEnvOrDefault("HEALTH_ADDR","127.0.0.1:8081"),"admin_socket_path":adminSocketPath(),"storage_backend":strings.ToLower(getEnvOrDefault("STORAGE_BACKEND","filesystem")),"db_type":strings.ToLower(getEnvOrDefault("DB_TYPE","sqlite")),"log_path":getEnvOrDefault("LOG_PATH","./logs/sftp.log")}}
func formatServiceStatus(s map[string]interface{})string{return fmt.Sprintf("Liveness: %s (HTTP %d)\nReadiness: %s (HTTP %d)\nAdmin control: %s\nActive connections: %d",s["liveness"].(map[string]interface{})["status"],s["liveness"].(map[string]interface{})["http_status"],s["readiness"].(map[string]interface{})["status"],s["readiness"].(map[string]interface{})["http_status"],s["control_channel"],s["active_connections"])}
func formatConnections(s admincontrol.Snapshot)string{if len(s.Connections)==0{return "No active SSH connections."};var b strings.Builder;for _,c:=range s.Connections{fmt.Fprintf(&b,"%s\t%s\t%s\n",c.Username,c.RemoteAddr,c.ConnectedAt.Format(time.RFC3339))};return strings.TrimRight(b.String(),"\n")}
func formatDoctor(c []map[string]interface{})string{var b strings.Builder;for _,x:=range c{fmt.Fprintf(&b,"%s: %s",x["name"],x["status"]);if detail,ok:=x["detail"].(string);ok&&detail!=""{fmt.Fprintf(&b," (%s)",detail)};b.WriteByte('\n')};return strings.TrimRight(b.String(),"\n")}
func formatConfig(c map[string]string)string{var b strings.Builder;for _,k:=range []string{"listen_addr","health_addr","admin_socket_path","storage_backend","db_type","log_path"}{fmt.Fprintf(&b,"%s=%s\n",k,c[k])};return strings.TrimRight(b.String(),"\n")}
func printCLIHelp(w io.Writer,o map[string]interface{}){
 h:="v-sftp — SFTP service administration\n\nUsage: v-sftp [--json|--output json] <command> [arguments]\n\nCommands:\n  version                 Print version\n  capabilities            Describe supported commands and output contract\n  status                  Summarise service health and active connections\n  doctor                  Run read-only configuration and service checks\n  config show             Show non-secret effective configuration\n  connections list|count  Inspect active SSH transports\n  logs tail [--lines N]   Read up to 200 recent log lines\n  service health|readiness Probe HTTP health endpoints\n  tui                     Launch interactive administration TUI\n  mount-db-fuse ...       Mount a database-backed user root\n\nJSON mode emits one versioned envelope on stdout; diagnostics are not mixed into JSON."
 if o["json"].(bool){writeCLIEnvelope(w,map[string]interface{}{"schema_version":cliSchemaVersion,"request_id":newRequestID(),"ok":true,"data":map[string]string{"help":h},"error":nil})}else{fmt.Fprintln(w,h)}
}

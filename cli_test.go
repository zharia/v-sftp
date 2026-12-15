package main

import("bytes";"encoding/json";"strings";"testing")
func TestCLIJSONEnvelopeAndFlagPlacement(t *testing.T){
 var out,stderr bytes.Buffer;if code:=runCLI([]string{"version","--json"},&out,&stderr);code!=0{t.Fatalf("exit=%d output=%s",code,out.String())}
 var got map[string]interface{};if e:=json.Unmarshal(out.Bytes(),&got);e!=nil{t.Fatal(e)}
 if got["ok"]!=true||got["schema_version"]!="1"||got["request_id"]==""{t.Fatalf("bad envelope: %#v",got)};if stderr.Len()!=0{t.Fatalf("stderr=%s",stderr.String())}
}
func TestCLIJSONErrorShape(t *testing.T){
 var out bytes.Buffer;if code:=runCLI([]string{"--json","unknown"},&out,&bytes.Buffer{});code!=2{t.Fatalf("exit=%d",code)}
 var got map[string]interface{};if e:=json.Unmarshal(out.Bytes(),&got);e!=nil{t.Fatal(e)}
 if got["ok"]!=false||got["error"]==nil||got["data"]!=nil{t.Fatalf("bad error envelope: %#v",got)}
}
func TestCLIConfigNeverExposesDSN(t *testing.T){
 t.Setenv("DB_DSN","postgres://secret-user:secret-password@example.invalid/db");var out bytes.Buffer
 if code:=runCLI([]string{"config","show"},&out,&bytes.Buffer{});code!=0{t.Fatalf("exit=%d",code)}
 if strings.Contains(out.String(),"secret-password")||strings.Contains(out.String(),"secret-user"){t.Fatalf("DSN leaked: %s",out.String())}
}
func TestCLIRejectsInvalidLogLimit(t *testing.T){
 var out bytes.Buffer;if code:=runCLI([]string{"--json","logs","tail","--lines","201"},&out,&bytes.Buffer{});code!=2{t.Fatalf("exit=%d",code)}
 var got map[string]interface{};if e:=json.Unmarshal(out.Bytes(),&got);e!=nil{t.Fatal(e)}
 if got["error"]==nil{t.Fatalf("expected error envelope: %#v",got)}
}
func TestStorageCommandRequiresManagementSocket(t *testing.T){
 t.Setenv("ADMIN_SOCKET_PATH",t.TempDir()+"/missing.sock");var out,stderr bytes.Buffer
 if code:=runCLI([]string{"--json","storage","inspect"},&out,&stderr);code!=2{t.Fatalf("exit=%d",code)}
 var got map[string]interface{};if err:=json.Unmarshal(out.Bytes(),&got);err!=nil{t.Fatal(err)}
 if got["ok"]!=false||got["error"]==nil{t.Fatalf("unexpected envelope: %#v",got)}
}
func TestDoctorValidatesAddressSyntax(t *testing.T){
 t.Setenv("LISTEN_ADDR","not-an-address");t.Setenv("HEALTH_ADDR","127.0.0.1:8081");t.Setenv("ADMIN_SOCKET_PATH","/tmp/v-sftp.sock")
 checks:=runDoctor(t.Context());if checks[0]["status"]!="fail"{t.Fatalf("invalid address passed: %#v",checks[0])}
}

func TestCLIHelpDocumentsServeCommand(t *testing.T) {
 var out bytes.Buffer
 if code := runCLI([]string{"help"}, &out, &bytes.Buffer{}); code != 0 {
  t.Fatalf("exit=%d", code)
 }
 if !strings.Contains(out.String(), "serve") {
  t.Fatalf("help does not document daemon startup: %s", out.String())
 }
}

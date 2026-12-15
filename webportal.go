package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"database/sql"
	"golang.org/x/crypto/ssh"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

//go:embed portal/*
var portalAssets embed.FS

const portalSessionCookie = "v_sftp_portal"
const portalSessionTTL = 12 * time.Hour

type portalSession struct { User *User; CSRF string; Expires time.Time }
type webPortal struct {
	store *UserStore
	backend string
	logger *zap.SugaredLogger
	dummyHash []byte
	limiter *authAttemptLimiter
	mu sync.RWMutex
	sessions map[string]portalSession
	secureCookie bool
	signupEnabled bool
	signupLimiter *authAttemptLimiter
}
type portalFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Directory bool `json:"directory"`
	Size int64 `json:"size"`
	Modified time.Time `json:"modified"`
	Mode string `json:"mode"`
}
type portalListing struct {
	Path string `json:"path"`
	Parent string `json:"parent"`
	Items []portalFile `json:"items"`
	Count int `json:"count"`
}

func newWebPortal(store *UserStore, backend string, logger *zap.SugaredLogger) (*webPortal,error) {
	dummy,err:=bcrypt.GenerateFromPassword([]byte("v-sftp-portal-invalid-auth-placeholder"),bcrypt.DefaultCost)
	if err!=nil{return nil,err}
	return &webPortal{store:store,backend:backend,logger:logger,dummyHash:dummy,limiter:newAuthAttemptLimiter(8,time.Minute,4096),sessions:make(map[string]portalSession),secureCookie:strings.EqualFold(getEnvOrDefault("WEB_COOKIE_SECURE","true"),"true"),signupEnabled:strings.EqualFold(strings.TrimSpace(getEnvOrDefault("WEB_SIGNUP_ENABLED","false")),"true"),signupLimiter:newAuthAttemptLimiter(3,time.Minute,4096)},nil
}
func (p *webPortal) handler() http.Handler {
	mux:=http.NewServeMux()
	mux.HandleFunc("GET /",p.serveLanding)
	mux.HandleFunc("GET /portal/",p.serveApp)
	mux.HandleFunc("GET /portal/api/config",p.config)
	mux.HandleFunc("POST /portal/api/login",p.login)
	mux.HandleFunc("POST /portal/api/signup",p.signup)
	mux.HandleFunc("POST /portal/api/logout",p.authenticated(p.logout))
	mux.HandleFunc("GET /portal/api/me",p.authenticated(p.me))
	mux.HandleFunc("GET /portal/api/ssh-keys",p.authenticated(p.listSSHKeys))
	mux.HandleFunc("POST /portal/api/ssh-keys",p.authenticated(p.addSSHKey))
	mux.HandleFunc("DELETE /portal/api/ssh-keys",p.authenticated(p.removeSSHKey))
	mux.HandleFunc("GET /portal/api/files",p.authenticated(p.list))
	mux.HandleFunc("GET /portal/api/metadata",p.authenticated(p.metadata))
	mux.HandleFunc("GET /portal/api/download",p.authenticated(p.download))
	mux.HandleFunc("GET /portal/api/preview",p.authenticated(p.preview))
	mux.HandleFunc("GET /portal/assets.css",p.asset("portal/assets.css","text/css; charset=utf-8"))
	mux.HandleFunc("GET /portal/assets.js",p.asset("portal/assets.js","text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /portal/gallery.js",p.asset("portal/gallery.js","text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /portal/metadata.js",p.asset("portal/metadata.js","text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /portal/landing.css",p.asset("portal/landing.css","text/css; charset=utf-8"))
	return portalSecurityHeaders(mux)
}
func portalSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		w.Header().Set("X-Content-Type-Options","nosniff"); w.Header().Set("Referrer-Policy","same-origin"); w.Header().Set("X-Frame-Options","DENY")
		w.Header().Set("Permissions-Policy","camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy","default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
		next.ServeHTTP(w,r)
	})
}
func (p *webPortal) asset(name,contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter,r *http.Request){data,err:=portalAssets.ReadFile(name);if err!=nil{http.NotFound(w,r);return};w.Header().Set("Content-Type",contentType);w.Header().Set("Cache-Control","public, max-age=300");_,_=w.Write(data)}
}
func (p *webPortal) serveLanding(w http.ResponseWriter,r *http.Request) {
	if r.URL.Path != "/" { http.NotFound(w,r); return }
	data,err:=portalAssets.ReadFile("portal/landing.html"); if err!=nil { http.Error(w,"landing page unavailable",500); return }
	if !p.signupEnabled { data=[]byte(strings.ReplaceAll(string(data), `id="landing-signup-link"`, `id="landing-signup-link" hidden`)); data=[]byte(strings.ReplaceAll(string(data), `id="landing-signup-cta"`, `id="landing-signup-cta" hidden`)) }
	w.Header().Set("Content-Type","text/html; charset=utf-8"); w.Header().Set("Cache-Control","no-store"); _,_=w.Write(data)
}
func (p *webPortal) serveApp(w http.ResponseWriter,r *http.Request) {
	if r.URL.Path!="/portal/"&&r.URL.Path!="/portal/index.html"{http.NotFound(w,r);return}
	data,err:=portalAssets.ReadFile("portal/index.html");if err!=nil{http.Error(w,"portal unavailable",500);return}
	w.Header().Set("Content-Type","text/html; charset=utf-8");w.Header().Set("Cache-Control","no-store");_,_=w.Write(data)
}
func portalJSON(w http.ResponseWriter,status int,value any){w.Header().Set("Content-Type","application/json");w.Header().Set("Cache-Control","no-store");w.WriteHeader(status);_=json.NewEncoder(w).Encode(value)}
func portalError(w http.ResponseWriter,status int,code string){portalJSON(w,status,map[string]string{"error":code})}
func (p *webPortal) setCookie(w http.ResponseWriter,token string,expires time.Time){http.SetCookie(w,&http.Cookie{Name:portalSessionCookie,Value:token,Path:"/portal/",HttpOnly:true,Secure:p.secureCookie,SameSite:http.SameSiteStrictMode,Expires:expires,MaxAge:int(time.Until(expires).Seconds())})}
func (p *webPortal) clearCookie(w http.ResponseWriter){http.SetCookie(w,&http.Cookie{Name:portalSessionCookie,Value:"",Path:"/portal/",HttpOnly:true,Secure:p.secureCookie,SameSite:http.SameSiteStrictMode,MaxAge:-1})}
func (p *webPortal) deleteSession(token string){p.mu.Lock();delete(p.sessions,token);p.mu.Unlock()}
func (p *webPortal) login(w http.ResponseWriter,r *http.Request){
	host,_,_:=net.SplitHostPort(r.RemoteAddr);if host==""{host=r.RemoteAddr}
	now:=time.Now()
	if !p.limiter.Allow(host,now){portalError(w,429,"authentication_rate_limited");return}
	r.Body=http.MaxBytesReader(w,r.Body,8<<10)
	var input struct{Username string `json:"username"`;Password string `json:"password"`}
	if err:=json.NewDecoder(r.Body).Decode(&input);err!=nil||strings.TrimSpace(input.Username)==""||len(input.Password)>1024{portalError(w,400,"invalid_request");return}
	if !p.limiter.AllowAccount(input.Username,time.Now()){portalError(w,429,"authentication_rate_limited");return}
	ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
	user,lookupErr:=p.store.FetchUserByUsername(ctx,strings.TrimSpace(input.Username))
	hash:=p.dummyHash;eligible:=lookupErr==nil&&user!=nil&&!user.Disabled&&user.PasswordHash.Valid
	if eligible{hash=[]byte(user.PasswordHash.String)}
	passwordErr:=bcrypt.CompareHashAndPassword(hash,[]byte(input.Password))
	if !eligible||passwordErr!=nil{if lookupErr!=nil&&!errors.Is(lookupErr,context.Canceled){p.logger.Warnf("Portal authentication lookup failed: %v",lookupErr)};portalError(w,401,"invalid_credentials");return}
	if user.Perms&PermList==0{portalError(w,403,"file_listing_not_permitted");return}
	if !p.startSession(w,user){return}
}
func (p *webPortal) config(w http.ResponseWriter,r *http.Request){portalJSON(w,http.StatusOK,map[string]bool{"signup_enabled":p.signupEnabled})}
func (p *webPortal) startSession(w http.ResponseWriter,user *User)bool{
	tokenBytes:=make([]byte,32);csrfBytes:=make([]byte,32)
	if _,err:=rand.Read(tokenBytes);err!=nil{portalError(w,500,"session_creation_failed");return false}
	if _,err:=rand.Read(csrfBytes);err!=nil{portalError(w,500,"session_creation_failed");return false}
	token:=hex.EncodeToString(tokenBytes);csrf:=hex.EncodeToString(csrfBytes);expires:=time.Now().Add(portalSessionTTL)
	p.mu.Lock();for key,session:=range p.sessions{if time.Now().After(session.Expires){delete(p.sessions,key)}};if len(p.sessions)>=8192{p.mu.Unlock();portalError(w,503,"session_capacity_reached");return false};p.sessions[token]=portalSession{User:user,CSRF:csrf,Expires:expires};p.mu.Unlock();p.setCookie(w,token,expires)
	portalJSON(w,http.StatusOK,map[string]any{"csrf":csrf,"user":map[string]string{"username":user.Username,"display_name":user.DisplayName}})
	return true
}
func (p *webPortal) signup(w http.ResponseWriter,r *http.Request){
	if !p.signupEnabled{portalError(w,http.StatusNotFound,"not_found");return}
	host,_,_:=net.SplitHostPort(r.RemoteAddr);if host==""{host=r.RemoteAddr}
	now:=time.Now()
	if !p.signupLimiter.Allow(host,now){portalError(w,http.StatusTooManyRequests,"signup_rate_limited");return}
	r.Body=http.MaxBytesReader(w,r.Body,8<<10)
	var input struct{Username string `json:"username"`;DisplayName string `json:"display_name"`;Password string `json:"password"`}
	if err:=json.NewDecoder(r.Body).Decode(&input);err!=nil{portalError(w,http.StatusBadRequest,"invalid_request");return}
	input.Username=strings.TrimSpace(input.Username);input.DisplayName=strings.TrimSpace(input.DisplayName)
	if input.Username==""||input.DisplayName==""||len(input.DisplayName)>120||len(input.Password)<12||len(input.Password)>72{portalError(w,http.StatusBadRequest,"invalid_signup_details");return}
	if !p.signupLimiter.AllowAccount(input.Username,time.Now()){portalError(w,http.StatusTooManyRequests,"signup_rate_limited");return}
	ctx,cancel:=context.WithTimeout(r.Context(),10*time.Second);defer cancel()
	_,err:=p.store.CreatePasswordUser(ctx,input.Username,input.DisplayName,"self-service",input.Password,uint8(PermRead|PermList|PermWrite))
	if err!=nil{p.logger.Warnf("Self-service account creation rejected for username=%q: %v",input.Username,err);portalError(w,http.StatusConflict,"account_unavailable");return}
	user,err:=p.store.FetchUserByUsername(ctx,input.Username)
	if err!=nil||user==nil{p.logger.Errorf("Self-service account created but could not be loaded: username=%q",input.Username);portalError(w,http.StatusInternalServerError,"account_created_session_failed");return}
	if !p.startSession(w,user){return}
}
func (p *webPortal) session(r *http.Request)(string,portalSession,bool){
	cookie,err:=r.Cookie(portalSessionCookie);if err!=nil{return "",portalSession{},false}
	p.mu.RLock();s,ok:=p.sessions[cookie.Value];p.mu.RUnlock()
	if !ok||time.Now().After(s.Expires)||s.User==nil||s.User.Disabled{p.deleteSession(cookie.Value);return cookie.Value,portalSession{},false}
	return cookie.Value,s,true
}
func (p *webPortal) authenticated(next http.HandlerFunc)http.HandlerFunc{
	return func(w http.ResponseWriter,r *http.Request){
		token,s,ok:=p.session(r);if !ok{p.clearCookie(w);portalError(w,401,"session_expired");return}
		if r.Method!=http.MethodGet&&r.Method!=http.MethodHead{csrf:=r.Header.Get("X-CSRF-Token");if csrf==""||subtle.ConstantTimeCompare([]byte(csrf),[]byte(s.CSRF))!=1{portalError(w,403,"csrf_check_failed");return}}
		ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second)
		user,err:=p.store.FetchUserByUsername(ctx,s.User.Username);cancel()
		if err!=nil||user==nil||user.Disabled{p.deleteSession(token);p.clearCookie(w);portalError(w,401,"session_expired");return}
		s.User=user
		r=r.WithContext(context.WithValue(r.Context(),portalSessionContextKey{},s));next.ServeHTTP(w,r)
	}
}
type portalSessionContextKey struct{}
func portalCurrent(r *http.Request)portalSession{s,_:=r.Context().Value(portalSessionContextKey{}).(portalSession);return s}
func (p *webPortal) me(w http.ResponseWriter,r *http.Request){s:=portalCurrent(r);portalJSON(w,200,map[string]any{"csrf":s.CSRF,"user":map[string]string{"username":s.User.Username,"display_name":s.User.DisplayName}})}
func (p *webPortal) logout(w http.ResponseWriter,r *http.Request){cookie,_:=r.Cookie(portalSessionCookie);if cookie!=nil{p.deleteSession(cookie.Value)};p.clearCookie(w);portalJSON(w,200,map[string]bool{"ok":true})}
func portalPath(raw string)(string,error){
	if strings.ContainsRune(raw,0){return "",os.ErrInvalid};if strings.ContainsRune(raw,92){return "",os.ErrPermission}
	for _,part:=range strings.Split(raw,"/"){if part==".."||strings.HasPrefix(part,atomicUploadTempPrefix){return "",os.ErrPermission}}
	clean:=path.Clean("/"+strings.TrimLeft(raw,"/"));if clean=="/"{return "",nil};return strings.TrimPrefix(clean,"/"),nil
}
func (p *webPortal) filesystem(s portalSession)(*databaseFileSystem,*os.Root,error){
	if p.backend=="database"{fs:=&databaseFileSystem{db:p.store.db,dbType:p.store.dbType,userID:s.User.ID};return fs,nil,nil}
	root,err:=openExistingUserFilesystemRoot(s.User);return nil,root,err
}
func (p *webPortal) list(w http.ResponseWriter,r *http.Request){
	s:=portalCurrent(r);if s.User.Perms&PermList==0{portalError(w,403,"permission_denied");return}
	name,err:=portalPath(r.URL.Query().Get("path"));if err!=nil{portalError(w,400,"invalid_path");return}
	fs,root,err:=p.filesystem(s);if err!=nil{portalError(w,500,"storage_unavailable");return};if root!=nil{defer root.Close()}else{defer fs.close()}
	var entries []os.FileInfo
	if fs!=nil{entries,err=fs.list(name)}else{rel:=name;if rel==""{rel="."};var dir *os.File;dir,err=root.Open(rel);if err==nil{var dirEntries []os.DirEntry;dirEntries,err=dir.ReadDir(-1);_=dir.Close();if err==nil{entries=make([]os.FileInfo,0,len(dirEntries));for _,entry:=range dirEntries{entryPath:=entry.Name();if name!=""{entryPath=path.Join(name,entry.Name())};var info os.FileInfo;info,err=root.Stat(entryPath);if err!=nil{break};entries=append(entries,info)}}}}
	if err!=nil{if errors.Is(err,os.ErrNotExist)&&fs!=nil&&name==""{entries=[]os.FileInfo{}}else if errors.Is(err,os.ErrNotExist){portalError(w,404,"folder_not_found");return}else if errors.Is(err,os.ErrPermission){portalError(w,403,"permission_denied");return}else{portalError(w,400,"folder_unavailable");return}}
	items:=make([]portalFile,0,len(entries))
	for _,info:=range entries{if strings.HasPrefix(info.Name(),atomicUploadTempPrefix){continue};itemPath:=info.Name();if name!=""{itemPath=name+"/"+info.Name()};items=append(items,portalFile{Name:info.Name(),Path:itemPath,Directory:info.IsDir(),Size:info.Size(),Modified:info.ModTime(),Mode:info.Mode().Perm().String()})}
	parent:="";if name!=""{parent=path.Dir(name);if parent=="."{parent=""}}
	portalJSON(w,200,portalListing{Path:name,Parent:parent,Items:items,Count:len(items)})
}
func portalPreviewType(name string) string {
 switch strings.ToLower(path.Ext(name)) {
 case ".jpg", ".jpeg": return "image/jpeg"
 case ".png": return "image/png"
 case ".gif": return "image/gif"
 case ".webp": return "image/webp"
 case ".avif": return "image/avif"
 case ".pdf": return "application/pdf"
 case ".txt", ".md", ".csv", ".log", ".json", ".xml": return "text/plain; charset=utf-8"
 default: return ""
 }
}

// preview serves an allowlist of passive formats inline; active formats such
// as SVG and HTML are deliberately excluded.
func (p *webPortal) preview(w http.ResponseWriter, r *http.Request) {
 s:=portalCurrent(r)
 if s.User.Perms&PermRead==0 { portalError(w,403,"permission_denied"); return }
 name,err:=portalPath(r.URL.Query().Get("path"))
 if err!=nil||name=="" { portalError(w,400,"invalid_path"); return }
 contentType:=portalPreviewType(name)
 if contentType=="" { portalError(w,415,"preview_not_supported"); return }
 fs,root,err:=p.filesystem(s); if err!=nil { portalError(w,500,"storage_unavailable"); return }
 var reader io.ReadSeeker; var info os.FileInfo
 if fs!=nil {
  defer fs.close(); info,err=fs.stat(name)
  if err==nil&&info.IsDir(){err=os.ErrInvalid}
  if err==nil { var rowID,storedSize int64; err=fs.db.QueryRow(fs.q("SELECT id,size FROM sftp_files WHERE user_id=? AND path=? AND is_directory=FALSE"),fs.userID,name).Scan(&rowID,&storedSize); if err==nil { reader=io.NewSectionReader(&dbBlobReaderAt{fs:fs,rowID:rowID,size:storedSize},0,storedSize) } }
 } else {
  defer root.Close(); rel,e:=virtualPath(name); err=e
  if err==nil { var file *os.File; file,err=root.Open(rel); if err==nil { info,err=file.Stat(); if err==nil&&info.IsDir(){err=os.ErrInvalid}; if err==nil{reader=file}else{_=file.Close()} } }
 }
 if err!=nil { if errors.Is(err,os.ErrNotExist){portalError(w,404,"file_not_found")}else if errors.Is(err,os.ErrPermission){portalError(w,403,"permission_denied")}else{portalError(w,400,"file_unavailable")}; return }
 w.Header().Set("Content-Type",contentType)
 w.Header().Set("Content-Disposition",mime.FormatMediaType("inline",map[string]string{"filename":path.Base(name)}))
 w.Header().Set("Cache-Control","private, no-store")
 w.Header().Set("X-Content-Type-Options","nosniff")
 http.ServeContent(w,r,path.Base(name),info.ModTime(),reader)
}

func (p *webPortal) download(w http.ResponseWriter,r *http.Request){
	s:=portalCurrent(r);if s.User.Perms&PermRead==0{portalError(w,403,"permission_denied");return}
	name,err:=portalPath(r.URL.Query().Get("path"));if err!=nil||name==""{portalError(w,400,"invalid_path");return}
	fs,root,err:=p.filesystem(s);if err!=nil{portalError(w,500,"storage_unavailable");return}
	var reader io.ReadSeeker;var info os.FileInfo
	if fs!=nil{defer fs.close();info,err=fs.stat(name);if err==nil&&info.IsDir(){err=os.ErrInvalid};if err==nil{var rowID int64;var storedSize int64;err=fs.db.QueryRow(fs.q("SELECT id,size FROM sftp_files WHERE user_id=? AND path=? AND is_directory=FALSE"),fs.userID,name).Scan(&rowID,&storedSize);if err==nil{reader=io.NewSectionReader(&dbBlobReaderAt{fs:fs,rowID:rowID,size:storedSize},0,storedSize)}}}else{defer root.Close();rel,e:=virtualPath(name);err=e;if err==nil{var f *os.File;f,err=root.Open(rel);if err==nil{info,err=f.Stat();if err==nil&&info.IsDir(){err=os.ErrInvalid};if err==nil{reader=f}else{_=f.Close()}}}}
	if err!=nil{if errors.Is(err,os.ErrNotExist){portalError(w,404,"file_not_found")}else if errors.Is(err,os.ErrPermission){portalError(w,403,"permission_denied")}else{portalError(w,400,"file_unavailable")};return}
	w.Header().Set("Content-Type","application/octet-stream");w.Header().Set("Content-Disposition","attachment; filename="+strconv.Quote(path.Base(name)));w.Header().Set("X-Content-Type-Options","nosniff")
	http.ServeContent(w,r,path.Base(name),info.ModTime(),reader)
}


type portalSSHKey struct { Fingerprint string `json:"fingerprint"`; Type string `json:"type"`; Comment string `json:"comment"` }

func portalSSHKeys(user *User) ([]portalSSHKey, error) {
	if user == nil || !user.PublicKey.Valid { return []portalSSHKey{}, nil }
	keys, err := parseStoredPublicKeys(user.PublicKey.String); if err != nil { return nil, err }
	result := make([]portalSSHKey, 0, len(keys))
	for _, item := range keys { _, comment, _, _, _ := ssh.ParseAuthorizedKey([]byte(item.AuthorizedKey)); result = append(result, portalSSHKey{Fingerprint:item.Fingerprint, Type:item.Key.Type(), Comment:comment}) }
	return result, nil
}
func (p *webPortal) listSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := portalSSHKeys(portalCurrent(r).User); if err != nil { p.logger.Warnf("Could not parse stored SSH keys: %v", err); portalError(w, 500, "ssh_key_store_invalid"); return }
	portalJSON(w, 200, map[string]any{"keys":keys})
}
func (p *webPortal) addSSHKey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 17<<10); var input struct { PublicKey string `json:"public_key"` }
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil { portalError(w, 400, "invalid_request"); return }
	key, err := validateUserPublicKey(input.PublicKey); if err != nil { portalError(w, 400, "invalid_public_key"); return }
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second); defer cancel()
	if err := p.store.AddUserPublicKey(ctx, portalCurrent(r).User.ID, input.PublicKey); err != nil {
		if errors.Is(err, sql.ErrNoRows) { portalError(w, 404, "account_not_found"); return }
		if strings.Contains(err.Error(), "already registered") { portalError(w, 409, "key_already_registered"); return }
		if strings.Contains(err.Error(), "at most 20") { portalError(w, 409, "key_limit_reached"); return }
		p.logger.Warnf("Portal SSH key registration failed: %v", err); portalError(w, 400, "ssh_key_rejected"); return
	}
	portalJSON(w, 201, map[string]string{"fingerprint":key.Fingerprint})
}
func (p *webPortal) removeSSHKey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<10); var input struct { Fingerprint string `json:"fingerprint"` }
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Fingerprint) > 128 { portalError(w, 400, "invalid_request"); return }
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second); defer cancel()
	if err := p.store.RemoveUserPublicKey(ctx, portalCurrent(r).User.ID, input.Fingerprint); err != nil {
		if errors.Is(err, sql.ErrNoRows) { portalError(w, 404, "key_not_found"); return }
		p.logger.Warnf("Portal SSH key revocation failed: %v", err); portalError(w, 400, "ssh_key_revoke_failed"); return
	}
	portalJSON(w, 200, map[string]bool{"ok":true})
}

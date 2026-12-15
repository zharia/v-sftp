package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"
)

func TestExtractPortalMetadataImageDimensions(t *testing.T) {
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0,0,37,19))
	img.Set(0,0,color.White)
	if err:=png.Encode(&data,img);err!=nil{t.Fatal(err)}
	info:=metadataTestInfo{name:"sample.png",size:int64(data.Len()),mod:time.Unix(100,0)}
	got:=extractPortalMetadata(bytes.NewReader(data.Bytes()),info,"sample.png")
	if got.MIMEType!="image/png"||got.Category!="Image"||got.Width!=37||got.Height!=19||got.Format!="png" { t.Fatalf("unexpected image metadata: %#v",got) }
}
func TestExtractPortalMetadataPDFFields(t *testing.T) {
	data:=[]byte("%PDF-1.7\n1 0 obj << /Type /Page >> endobj\n2 0 obj << /Type /Page >> endobj\n/Title (Quarterly report) /Author (Analyst) /Creator (Writer) /Producer (PDF Engine)")
	info:=metadataTestInfo{name:"report.pdf",size:int64(len(data)),mod:time.Now()}
	got:=extractPortalMetadata(bytes.NewReader(data),info,"report.pdf")
	if got.MIMEType!="application/pdf"||got.PDFVersion!="1.7"||got.Title!="Quarterly report"||got.Author!="Analyst"||got.PageCount!=2 { t.Fatalf("unexpected PDF metadata: %#v",got) }
}
func TestMetadataCategory(t *testing.T) {
	for input,want:=range map[string]string{"image/jpeg":"Image","audio/mpeg":"Audio","video/mp4":"Video","application/pdf":"Document","text/plain":"Text","application/zip":"Archive"} { if got:=metadataCategory(input);got!=want{t.Errorf("%q: got %q want %q",input,got,want)} }
}
type metadataTestInfo struct{name string;size int64;mod time.Time}
func(i metadataTestInfo)Name()string{return i.name}
func(i metadataTestInfo)Size()int64{return i.size}
func(i metadataTestInfo)Mode()os.FileMode{return 0}
func(i metadataTestInfo)ModTime()time.Time{return i.mod}
func(i metadataTestInfo)IsDir()bool{return false}
func(i metadataTestInfo)Sys()any{return nil}

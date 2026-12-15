package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func TestExtractPortalMetadataUsesRegisteredImageHandler(t *testing.T) {
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 37, 19))
	img.Set(0, 0, color.White)
	if err := png.Encode(&data, img); err != nil { t.Fatal(err) }
	info := metadataTestInfo{name: "sample.png", size: int64(data.Len()), mod: time.Unix(100, 0)}
	got := extractPortalMetadata(bytes.NewReader(data.Bytes()), info, "sample.png")
	if got.MIMEType != "image/png" { t.Fatalf("MIME type = %q, want image/png", got.MIMEType) }
	if got.Category != "Image" { t.Fatalf("category = %q, want Image", got.Category) }
	if !got.Extracted || len(got.Entries) == 0 { t.Fatalf("image handler returned no metadata: %#v", got) }
}

func TestExtractPortalMetadataUsesNamedReaderForTextFormats(t *testing.T) {
	data := []byte("---\ntitle: Field Notes\nauthor: Example Author\n---\n\nA short document.\n")
	info := metadataTestInfo{name: "notes.md", size: int64(len(data)), mod: time.Unix(200, 0)}
	got := extractPortalMetadata(bytes.NewReader(data), info, "notes.md")
	if !strings.Contains(got.MIMEType, "text/") { t.Fatalf("MIME type = %q, want a text media type", got.MIMEType) }
	if !got.Extracted { t.Fatalf("text handler returned no metadata: %#v", got) }
}


func TestExtractPortalMetadataPDFUsesLibrary(t *testing.T) {
	data := metadataPDFFixture("/Title (Quarterly Figures) /Author (Finance Team) /Creator (Excel) /Producer (PDF Engine)")
	info := metadataTestInfo{name: "report.pdf", size: int64(len(data)), mod: time.Unix(400, 0)}
	got := extractPortalMetadata(bytes.NewReader(data), info, "report.pdf")
	if got.MIMEType != "application/pdf" || got.Category != "Document" {
		t.Fatalf("PDF classification = %q / %q", got.MIMEType, got.Category)
	}
	fields := make(map[string]string, len(got.Entries))
	for _, entry := range got.Entries {
		fields[entry.Namespace+":"+entry.Key] = entry.Value
	}
	for key, want := range map[string]string{
		"dc:title": "Quarterly Figures",
		"dc:creator": "Finance Team",
		"pdf:version": "1.7",
		"pdf:pages": "1",
	} {
		if fields[key] != want {
			t.Errorf("%s = %q, want %q (all fields: %#v)", key, fields[key], want, fields)
		}
	}
}

func metadataPDFFixture(info string) []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] >>",
		"<< " + info + " >>",
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 4 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

func TestExtractPortalMetadataEnforcesInputLimit(t *testing.T) {
	info := metadataTestInfo{name: "large.bin", size: metadataMaxInputSize + 1, mod: time.Unix(300, 0)}
	got := extractPortalMetadata(bytes.NewReader(nil), info, "large.bin")
	if got.Extracted { t.Fatalf("oversized file should not be extracted: %#v", got) }
	if !strings.Contains(got.Note, "limited") { t.Fatalf("expected size-limit note, got %q", got.Note) }
}

func TestMetadataCategory(t *testing.T) {
	for input, want := range map[string]string{
		"image/jpeg": "Image", "audio/mpeg": "Audio", "video/mp4": "Video",
		"application/pdf": "Document",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document": "Document",
		"text/plain": "Text", "application/zip": "Archive", "message/rfc822": "Message",
	} {
		if got := metadataCategory(input); got != want { t.Errorf("%q: got %q want %q", input, got, want) }
	}
}

type metadataTestInfo struct { name string; size int64; mod time.Time }
func (i metadataTestInfo) Name() string { return i.name }
func (i metadataTestInfo) Size() int64 { return i.size }
func (i metadataTestInfo) Mode() os.FileMode { return 0 }
func (i metadataTestInfo) ModTime() time.Time { return i.mod }
func (i metadataTestInfo) IsDir() bool { return false }
func (i metadataTestInfo) Sys() any { return nil }

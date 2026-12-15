package main

import (
	"bytes"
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

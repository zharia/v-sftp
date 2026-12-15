package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestExtractPortalMetadataUsesRegisteredImageHandler(t *testing.T) {
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 37, 19))
	img.Set(0, 0, color.White)
	if err := png.Encode(&data, img); err != nil { t.Fatal(err) }
	info := metadataTestInfo{name: "sample.png", size: int64(data.Len()), mod: time.Unix(100, 0)}
	got := extractPortalMetadata(context.Background(), bytes.NewReader(data.Bytes()), info, "sample.png")
	if got.MIMEType != "image/png" { t.Fatalf("MIME type = %q, want image/png", got.MIMEType) }
	if got.Category != "Image" { t.Fatalf("category = %q, want Image", got.Category) }
	if !got.Extracted || len(got.Entries) == 0 { t.Fatalf("image handler returned no metadata: %#v", got) }
}

func TestExtractPortalMetadataUsesNamedReaderForTextFormats(t *testing.T) {
	data := []byte("---\ntitle: Field Notes\nauthor: Example Author\n---\n\nA short document.\n")
	info := metadataTestInfo{name: "notes.md", size: int64(len(data)), mod: time.Unix(200, 0)}
	got := extractPortalMetadata(context.Background(), bytes.NewReader(data), info, "notes.md")
	if !strings.Contains(got.MIMEType, "text/") { t.Fatalf("MIME type = %q, want a text media type", got.MIMEType) }
	if !got.Extracted { t.Fatalf("text handler returned no metadata: %#v", got) }
}


func TestExtractPortalMetadataPDFUsesLibrary(t *testing.T) {
	data := metadataPDFFixture("/Title (Quarterly Figures) /Author (Finance Team) /Creator (Excel) /Producer (PDF Engine)")
	info := metadataTestInfo{name: "report.pdf", size: int64(len(data)), mod: time.Unix(400, 0)}
	got := extractPortalMetadata(context.Background(), bytes.NewReader(data), info, "report.pdf")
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
	got := extractPortalMetadata(context.Background(), bytes.NewReader(nil), info, "large.bin")
	if got.Extracted { t.Fatalf("oversized file should not be extracted: %#v", got) }
	if !strings.Contains(got.Note, "limited") { t.Fatalf("expected size-limit note, got %q", got.Note) }
}


func TestExtractPortalMetadataUsesOfficeDocumentHandler(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"docProps/core.xml": `<?xml version="1.0" encoding="UTF-8"?><cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Quarterly Field Report</dc:title><dc:creator>Metadata Test</dc:creator></cp:coreProperties>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Report body</w:t></w:r></w:p></w:body></w:document>`,
	}
	for name, body := range files {
		entry, err := archive.Create(name)
		if err != nil { t.Fatal(err) }
		if _, err := entry.Write([]byte(body)); err != nil { t.Fatal(err) }
	}
	if err := archive.Close(); err != nil { t.Fatal(err) }

	info := metadataTestInfo{name: "report.docx", size: int64(data.Len()), mod: time.Unix(400, 0)}
	got := extractPortalMetadata(context.Background(), bytes.NewReader(data.Bytes()), info, "report.docx")
	if got.MIMEType != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
		t.Fatalf("MIME type = %q", got.MIMEType)
	}
	if !got.Extracted { t.Fatalf("Office handler returned no metadata: %#v", got) }
	fields := make(map[string]string)
	for _, entry := range got.Entries { fields[entry.Namespace+":"+entry.Key] = entry.Value }
	if fields["dc:title"] != "Quarterly Field Report" { t.Errorf("dc:title = %q", fields["dc:title"]) }
	if fields["dc:creator"] != "Metadata Test" { t.Errorf("dc:creator = %q", fields["dc:creator"]) }
}

func TestExtractPortalMetadataHonoursRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := []byte("title: should not be extracted")
	info := metadataTestInfo{name: "notes.md", size: int64(len(data)), mod: time.Unix(500, 0)}
	got := extractPortalMetadata(ctx, bytes.NewReader(data), info, "notes.md")
	if got.Extracted { t.Fatalf("cancelled extraction returned metadata: %#v", got) }
}

func TestTruncateMetadataValuePreservesUTF8(t *testing.T) {
	value := strings.Repeat("a", metadataMaxValueSize-1) + "€"
	got := truncateMetadataValue(value, metadataMaxValueSize)
	if !strings.HasSuffix(got, "…") { t.Fatalf("truncated value has no ellipsis: %q", got) }
	if !utf8.ValidString(got) { t.Fatalf("truncated value is invalid UTF-8") }
	if len(got) > metadataMaxValueSize+3 { t.Fatalf("truncated value too long: %d", len(got)) }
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

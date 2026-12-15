package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type portalMetadata struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64 `json:"size"`
	Modified time.Time `json:"modified"`
	MIMEType string `json:"mime_type"`
	Category string `json:"category"`
	Extension string `json:"extension"`
	Width int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	Format string `json:"format,omitempty"`
	PDFVersion string `json:"pdf_version,omitempty"`
	Title string `json:"title,omitempty"`
	Author string `json:"author,omitempty"`
	Creator string `json:"creator,omitempty"`
	Producer string `json:"producer,omitempty"`
	PageCount int `json:"page_count,omitempty"`
	Extracted bool `json:"extracted"`
	Note string `json:"note,omitempty"`
}

var pdfVersionPattern = regexp.MustCompile(`%PDF-([0-9.]+)`)
var pdfFieldPatterns = map[string]*regexp.Regexp{
	"title": regexp.MustCompile(`/Title\\s*\\(([^)]{0,512})\\)`),
	"author": regexp.MustCompile(`/Author\\s*\\(([^)]{0,512})\\)`),
	"creator": regexp.MustCompile(`/Creator\\s*\\(([^)]{0,512})\\)`),
	"producer": regexp.MustCompile(`/Producer\\s*\\(([^)]{0,512})\\)`),
}
var pdfPagePattern = regexp.MustCompile(`/Type\\s*/Page(?:\\s|/|>)`)

func metadataCategory(contentType string) string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	switch {
	case strings.HasPrefix(mediaType, "image/"): return "Image"
	case strings.HasPrefix(mediaType, "audio/"): return "Audio"
	case strings.HasPrefix(mediaType, "video/"): return "Video"
	case mediaType == "application/pdf": return "Document"
	case strings.HasPrefix(mediaType, "text/"): return "Text"
	case strings.Contains(mediaType, "zip") || strings.Contains(mediaType, "compressed") || strings.Contains(mediaType, "archive"): return "Archive"
	default: return "File"
	}
}

func extractPortalMetadata(reader io.ReaderAt, info os.FileInfo, filePath string) portalMetadata {
	name := path.Base(filePath)
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	result := portalMetadata{Name:name, Path:filePath, Size:info.Size(), Modified:info.ModTime(), Extension:ext, Category:"File"}
	sniff := make([]byte, 512)
	n, _ := reader.ReadAt(sniff, 0)
	sniff = sniff[:n]
	contentType := http.DetectContentType(sniff)
	if byExt := mime.TypeByExtension(path.Ext(name)); byExt != "" && contentType == "application/octet-stream" { contentType = byExt }
	result.MIMEType = contentType
	result.Category = metadataCategory(contentType)
	result.Extracted = true

	if strings.HasPrefix(contentType, "image/") && info.Size() <= 32<<20 {
		limit := info.Size()
		if limit > 8<<20 { limit = 8<<20 }
		data := make([]byte, limit)
		n, err := reader.ReadAt(data, 0)
		if err == nil || errors.Is(err, io.EOF) {
			cfg, format, decodeErr := image.DecodeConfig(bytes.NewReader(data[:n]))
			if decodeErr == nil {
				result.Width, result.Height, result.Format = cfg.Width, cfg.Height, format
			} else {
				result.Note = "Image dimensions could not be decoded."
			}
		}
	}
	if contentType == "application/pdf" && info.Size() > 0 {
		limit := info.Size()
		if limit > 2<<20 { limit = 2<<20; result.Note = "PDF metadata scan limited to the first 2 MiB." }
		data := make([]byte, limit)
		n, _ := reader.ReadAt(data, 0)
		content := string(data[:n])
		if match := pdfVersionPattern.FindStringSubmatch(content); len(match) == 2 { result.PDFVersion = match[1] }
		for key, pattern := range pdfFieldPatterns {
			match := pattern.FindStringSubmatch(content)
			if len(match) != 2 { continue }
			value := strings.TrimSpace(strings.ToValidUTF8(match[1], "�"))
			switch key { case "title": result.Title=value; case "author": result.Author=value; case "creator": result.Creator=value; case "producer": result.Producer=value }
		}
		result.PageCount = len(pdfPagePattern.FindAllStringIndex(content, -1))
		if result.PageCount == 0 { result.Note = strings.TrimSpace(result.Note+" PDF page count may be unavailable for compressed object streams.") }
	}
	return result
}

func (p *webPortal) metadata(w http.ResponseWriter, r *http.Request) {
	s := portalCurrent(r)
	if s.User.Perms&PermList == 0 { portalError(w, http.StatusForbidden, "permission_denied"); return }
	name, err := portalPath(r.URL.Query().Get("path"))
	if err != nil || name == "" { portalError(w, http.StatusBadRequest, "invalid_path"); return }
	fs, root, err := p.filesystem(s)
	if err != nil { portalError(w, http.StatusInternalServerError, "storage_unavailable"); return }
	var reader io.ReaderAt
	var info os.FileInfo
	if fs != nil {
		defer fs.close()
		info, err = fs.stat(name)
		if err == nil && info.IsDir() { err = os.ErrInvalid }
		if err == nil {
			var rowID, storedSize int64
			err = fs.db.QueryRow(fs.q("SELECT id,size FROM sftp_files WHERE user_id=? AND path=? AND is_directory=FALSE"), fs.userID, name).Scan(&rowID, &storedSize)
			if err == nil { reader = &dbBlobReaderAt{fs:fs, rowID:rowID, size:storedSize} }
		}
	} else {
		defer root.Close()
		rel, pathErr := virtualPath(name)
		err = pathErr
		if err == nil {
			var file *os.File
			file, err = root.Open(rel)
			if err == nil {
				info, err = file.Stat()
				if err == nil && info.IsDir() { err = os.ErrInvalid }
				if err == nil { reader = file } else { _ = file.Close() }
			}
		}
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) { portalError(w, http.StatusNotFound, "file_not_found")
		} else if errors.Is(err, os.ErrPermission) { portalError(w, http.StatusForbidden, "permission_denied")
		} else { portalError(w, http.StatusBadRequest, "file_unavailable") }
		return
	}
	if reader == nil { portalError(w, http.StatusInternalServerError, "metadata_unavailable"); return }
	result := extractPortalMetadata(reader, info, name)
	portalJSON(w, http.StatusOK, result)
}

var _ = fmt.Sprintf
var _ = strconv.Itoa
var _ = json.Valid

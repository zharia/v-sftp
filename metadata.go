package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	filemetadata "github.com/mutablelogic/go-metadata"

	_ "github.com/mutablelogic/go-metadata/application"
	_ "github.com/mutablelogic/go-metadata/audio"
	_ "github.com/mutablelogic/go-metadata/image"
	_ "github.com/mutablelogic/go-metadata/message"
	_ "github.com/mutablelogic/go-metadata/text"
	_ "github.com/mutablelogic/go-metadata/video"
)

const (
	metadataMaxInputSize = int64(512 << 20)
	metadataMaxEntries   = 256
	metadataMaxValueSize = 4096
	metadataTimeout      = 30 * time.Second
)

type portalMetadataEntry struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	Value     string `json:"value"`
}

type portalMetadata struct {
	Name      string                `json:"name"`
	Path      string                `json:"path"`
	Size      int64                 `json:"size"`
	Modified  time.Time             `json:"modified"`
	MIMEType  string                `json:"mime_type"`
	Category  string                `json:"category"`
	Extension string                `json:"extension"`
	Entries   []portalMetadataEntry `json:"entries"`
	Extracted bool                  `json:"extracted"`
	Note      string                `json:"note,omitempty"`
}

type portalNamedReader struct {
	io.ReadSeeker
	name string
}

func (r portalNamedReader) Name() string { return r.name }

func metadataCategory(contentType string) string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		return "Image"
	case strings.HasPrefix(mediaType, "audio/"):
		return "Audio"
	case strings.HasPrefix(mediaType, "video/"):
		return "Video"
	case strings.HasPrefix(mediaType, "text/"):
		return "Text"
	case strings.Contains(mediaType, "pdf"),
		strings.Contains(mediaType, "document"),
		strings.Contains(mediaType, "spreadsheet"),
		strings.Contains(mediaType, "presentation"),
		strings.Contains(mediaType, "epub"):
		return "Document"
	case strings.Contains(mediaType, "zip"),
		strings.Contains(mediaType, "compressed"),
		strings.Contains(mediaType, "archive"),
		strings.Contains(mediaType, "tar"):
		return "Archive"
	case strings.Contains(mediaType, "message"),
		strings.Contains(mediaType, "email"):
		return "Message"
	default:
		return "File"
	}
}

func truncateMetadataValue(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + "…"
}

func extractPortalMetadata(ctx context.Context, reader io.ReaderAt, info os.FileInfo, filePath string) portalMetadata {
	name := path.Base(filePath)
	result := portalMetadata{
		Name: name, Path: filePath, Size: info.Size(), Modified: info.ModTime(),
		Extension: strings.TrimPrefix(strings.ToLower(path.Ext(name)), "."),
		Category: "File", Entries: []portalMetadataEntry{},
	}
	if reader == nil || info.Size() < 0 {
		result.Note = "The file could not be read for metadata extraction."
		return result
	}
	if info.Size() > metadataMaxInputSize {
		result.Note = fmt.Sprintf("Metadata extraction is limited to files of %d MiB; this file is larger.", metadataMaxInputSize>>20)
		return result
	}

	input := portalNamedReader{
		ReadSeeker: io.NewSectionReader(reader, 0, info.Size()),
		name:       name,
	}
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()

	contentType, extracted, err := filemetadata.Extract(
		ctx,
		input,
		filemetadata.WithMaxSize(metadataMaxInputSize),
	)
	result.MIMEType = contentType
	result.Category = metadataCategory(contentType)

	for _, item := range extracted {
		value := strings.TrimSpace(item.Value())
		if value == "" {
			continue
		}
		if len(value) > metadataMaxValueSize {
			value = truncateMetadataValue(value, metadataMaxValueSize)
		}
		result.Entries = append(result.Entries, portalMetadataEntry{
			Namespace: item.NS(),
			Key:       item.Key(),
			Value:     value,
		})
	}
	sort.SliceStable(result.Entries, func(i, j int) bool {
		if result.Entries[i].Namespace != result.Entries[j].Namespace {
			return result.Entries[i].Namespace < result.Entries[j].Namespace
		}
		return result.Entries[i].Key < result.Entries[j].Key
	})
	if len(result.Entries) > metadataMaxEntries {
		result.Entries = result.Entries[:metadataMaxEntries]
		result.Note = fmt.Sprintf("Showing the first %d metadata fields.", metadataMaxEntries)
	}
	result.Extracted = len(result.Entries) > 0

	if err != nil && !errors.Is(err, filemetadata.ErrNotImplemented) {
		note := "Some metadata could not be extracted: " + err.Error()
		if len(note) > metadataMaxValueSize {
			note = truncateMetadataValue(note, metadataMaxValueSize)
		}
		if result.Note != "" {
			result.Note += " "
		}
		result.Note += note
	}
	if !result.Extracted && result.Note == "" {
		result.Note = "No additional embedded metadata was found for this file type."
	}
	return result
}

func (p *webPortal) metadata(w http.ResponseWriter, r *http.Request) {
	s := portalCurrent(r)
	if s.User.Perms&PermList == 0 {
		portalError(w, http.StatusForbidden, "permission_denied")
		return
	}
	name, err := portalPath(r.URL.Query().Get("path"))
	if err != nil || name == "" {
		portalError(w, http.StatusBadRequest, "invalid_path")
		return
	}
	fs, root, err := p.filesystem(s)
	if err != nil {
		portalError(w, http.StatusInternalServerError, "storage_unavailable")
		return
	}

	var reader io.ReaderAt
	var info os.FileInfo
	if fs != nil {
		defer fs.close()
		info, err = fs.stat(name)
		if err == nil && info.IsDir() {
			err = os.ErrInvalid
		}
		if err == nil {
			var rowID, storedSize int64
			err = fs.db.QueryRow(fs.q("SELECT id,size FROM sftp_files WHERE user_id=? AND path=? AND is_directory=FALSE"), fs.userID, name).Scan(&rowID, &storedSize)
			if err == nil {
				reader = &dbBlobReaderAt{fs: fs, rowID: rowID, size: storedSize}
			}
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
				if err == nil && info.IsDir() {
					err = os.ErrInvalid
				}
				if err == nil {
					reader = file
					defer file.Close()
				} else {
					_ = file.Close()
				}
			}
		}
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			portalError(w, http.StatusNotFound, "file_not_found")
		} else if errors.Is(err, os.ErrPermission) {
			portalError(w, http.StatusForbidden, "permission_denied")
		} else {
			portalError(w, http.StatusBadRequest, "file_unavailable")
		}
		return
	}
	if reader == nil {
		portalError(w, http.StatusInternalServerError, "metadata_unavailable")
		return
	}
	result := extractPortalMetadata(r.Context(), reader, info, name)
	portalJSON(w, http.StatusOK, result)
}

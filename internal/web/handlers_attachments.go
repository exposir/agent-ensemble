// [INPUT]: 依赖同包 Server、internal/store（HomeDir/NewID）与标准库 net/http、encoding/base64、mime、io、os、path/filepath
// [OUTPUT]: 提供多模态附件上传（POST /api/attachments，支持 multipart 与 JSON base64，限 25MB）与带 CSP/nosniff 及位图白名单内联的防穿越读取（GET /api/attachments/{file}）
// [POS]: internal/web 的本地附件持久化路由层，将图片与文档落盘至 ~/.ensemble/attachments 供多模态 Agent 与前端缩略图共享读取
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package web

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/exposir/agent-ensemble/internal/store"
)

const attachmentCSP = "sandbox; default-src 'none'; img-src 'self' data:"

func isInlineSafeBitmapMime(mimeType string) bool {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

const maxAttachmentBytes = 25 << 20 // 25 MB

type attachmentMeta struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	StoredName string `json:"stored_name"`
	Path       string `json:"path"`
	MimeType   string `json:"mime_type"`
	Size       int64  `json:"size"`
	IsImage    bool   `json:"is_image"`
	URL        string `json:"url"`
}

func (s *Server) attachmentsDir() string {
	return filepath.Join(s.store.HomeDir(), "attachments")
}

func sanitizeAttachmentName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == "/" || base == ".." {
		base = "attachment"
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "._")
	if clean == "" {
		clean = "attachment"
	}
	runes := []rune(clean)
	if len(runes) > 80 {
		ext := filepath.Ext(clean)
		stem := string(runes[:max(1, 80-len([]rune(ext)))])
		clean = stem + ext
	}
	return clean
}

func detectAttachmentMime(filename, declared string, data []byte) string {
	if ext := strings.ToLower(filepath.Ext(filename)); ext != "" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			return strings.Split(byExt, ";")[0]
		}
	}
	if d := strings.TrimSpace(strings.Split(declared, ";")[0]); d != "" && d != "application/octet-stream" {
		return d
	}
	if len(data) > 0 {
		return strings.Split(http.DetectContentType(data), ";")[0]
	}
	return "application/octet-stream"
}

func extForMime(mimeType string) string {
	switch strings.ToLower(strings.Split(mimeType, ";")[0]) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	case "application/pdf":
		return ".pdf"
	case "text/markdown":
		return ".md"
	case "text/plain":
		return ".txt"
	case "application/json":
		return ".json"
	}
	return ""
}

func (s *Server) handleAttachments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var (
		origName string
		declared string
		data     []byte
	)

	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBytes+2<<20)
		if err := r.ParseMultipartForm(maxAttachmentBytes); err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "attachment exceeds 25MB limit or invalid multipart payload"})
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing form field 'file'"})
			return
		}
		defer file.Close()
		origName = hdr.Filename
		declared = hdr.Header.Get("Content-Type")
		limited := io.LimitReader(file, maxAttachmentBytes+1)
		data, err = io.ReadAll(limited)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if int64(len(data)) > maxAttachmentBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "attachment exceeds 25MB limit"})
			return
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, (maxAttachmentBytes*4/3)+2<<20)
		var req struct {
			Name       string `json:"name"`
			MimeType   string `json:"mime_type"`
			DataBase64 string `json:"data_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rawB64 := strings.TrimSpace(req.DataBase64)
		if idx := strings.Index(rawB64, ","); strings.HasPrefix(rawB64, "data:") && idx > 0 {
			if req.MimeType == "" {
				meta := strings.TrimPrefix(rawB64[:idx], "data:")
				req.MimeType = strings.Split(meta, ";")[0]
			}
			rawB64 = rawB64[idx+1:]
		}
		dec, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base64 attachment payload"})
			return
		}
		if int64(len(dec)) > maxAttachmentBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "attachment exceeds 25MB limit"})
			return
		}
		origName = req.Name
		declared = req.MimeType
		data = dec
	}

	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "attachment is empty"})
		return
	}

	mimeType := detectAttachmentMime(origName, declared, data)
	safeName := sanitizeAttachmentName(origName)
	if filepath.Ext(safeName) == "" {
		if ext := extForMime(mimeType); ext != "" {
			safeName += ext
		}
	}
	attID := store.NewID("att")
	storedName := fmt.Sprintf("%s_%s", attID, safeName)

	dir := s.attachmentsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	absPath := filepath.Join(dir, storedName)
	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	displayName := strings.TrimSpace(origName)
	if displayName == "" {
		displayName = safeName
	}
	writeJSON(w, http.StatusCreated, attachmentMeta{
		ID:         attID,
		Name:       displayName,
		StoredName: storedName,
		Path:       absPath,
		MimeType:   mimeType,
		Size:       int64(len(data)),
		IsImage:    strings.HasPrefix(strings.ToLower(mimeType), "image/"),
		URL:        "/api/attachments/" + storedName,
	})
}

func (s *Server) handleAttachmentFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw := strings.TrimPrefix(r.URL.Path, "/api/attachments/")
	if raw == "" || strings.Contains(raw, "/") || strings.Contains(raw, "\\") || strings.Contains(raw, "..") {
		http.NotFound(w, r)
		return
	}
	base := filepath.Base(raw)
	if base != raw || base == "." || base == ".." {
		http.NotFound(w, r)
		return
	}
	absPath := filepath.Join(s.attachmentsDir(), base)
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", attachmentCSP)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	mimeType := detectAttachmentMime(base, "", nil)
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	if !isInlineSafeBitmapMime(mimeType) {
		disp := mime.FormatMediaType("attachment", map[string]string{"filename": base})
		if disp == "" {
			disp = fmt.Sprintf("attachment; filename=%q", base)
		}
		w.Header().Set("Content-Disposition", disp)
	}
	http.ServeFile(w, r, absPath)
}

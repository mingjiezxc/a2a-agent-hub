package attachments

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Register mounts the attachment download route.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/attachments/{id}/content", auth.RequireUser(http.HandlerFunc(s.handleContent)))
}

// inlineImageTypes are the raster formats safe to render inline. Everything
// else (HTML, SVG, scripts, unknown binaries) is served as an attachment so a
// browser never renders hostile content from the hub origin.
var inlineImageTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
	"image/bmp":  true,
}

func principal(r *http.Request) (userID string, isAdmin bool, err error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return "", false, apperr.Unauthorized("请先登录")
	}
	return p.User.ID, p.User.IsAdmin(), nil
}

func (s *Service) handleContent(w http.ResponseWriter, r *http.Request) {
	userID, isAdmin, err := principal(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	att, err := s.Get(r.Context(), userID, isAdmin, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	body, err := s.Open(r.Context(), att)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	defer body.Close()

	ctype := att.MIME
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	disposition := "attachment"
	if inlineImageTypes[ctype] {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Disposition", contentDisposition(disposition, att.Name))
	if att.SizeBytes > 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", att.SizeBytes))
	}
	w.WriteHeader(http.StatusOK)
	written, copyErr := io.Copy(w, body)
	if copyErr != nil {
		slog.Warn("attachments: download stream interrupted",
			"attachment_id", att.ID, "written", written, "error", copyErr)
	} else if att.SizeBytes > 0 && written != att.SizeBytes {
		slog.Warn("attachments: stored object size differs from metadata",
			"attachment_id", att.ID, "written", written, "metadata_size", att.SizeBytes)
	}
}

// contentDisposition renders an ASCII fallback plus an RFC 5987 UTF-8 name.
func contentDisposition(kind, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "attachment"
	}
	ascii := strings.Map(func(r rune) rune {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' && r != ';' && r != '%' {
			return r
		}
		return '_'
	}, name)
	if ascii == "" {
		ascii = "attachment"
	}
	return fmt.Sprintf("%s; filename=%q; filename*=UTF-8''%s", kind, ascii, rfc5987Escape(name))
}

// rfc5987Escape encodes a file name for the filename* parameter with the
// RFC 5987 attr-char set (only ALPHA / DIGIT and !#$&+-.^_`|~ stay literal).
func rfc5987Escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("!#$&+-.^_`|~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

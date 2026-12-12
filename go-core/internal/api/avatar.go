package api

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

// handleAvatar serves a site's favicon as real image bytes.
//
// Sites store their icon as a ~96 KB `data:image/...;base64,...` blob. Inlining
// that into /api/sites and /api/dashboard made those payloads 99% image data
// (197 KB of which 196 KB was two copies of the same icon) and dominated the
// first paint. Here it is served once, gzip-free, with a strong ETag so the
// browser keeps it for a day.
func (s *Server) handleAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	site, err := s.mgr.Store().GetSite(r.Context(), id)
	if err != nil || site == nil || site.Avatar == "" {
		http.NotFound(w, r)
		return
	}
	raw := site.Avatar
	if !strings.HasPrefix(raw, "data:") {
		http.Redirect(w, r, raw, http.StatusFound)
		return
	}
	comma := strings.Index(raw, ",")
	if comma < 0 {
		http.NotFound(w, r)
		return
	}
	meta := strings.TrimPrefix(raw[:comma], "data:")
	ctype := meta
	if i := strings.Index(meta, ";"); i >= 0 {
		ctype = meta[:i]
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	payload := raw[comma+1:]
	var data []byte
	if strings.Contains(meta, "base64") {
		data, err = base64.StdEncoding.DecodeString(payload)
	} else {
		data = []byte(payload)
	}
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	sum := md5.Sum(data)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

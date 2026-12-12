package api

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// asset is one embedded static file, kept in memory together with its gzip
// form and a content hash used as a strong ETag.
type asset struct {
	data  []byte
	gz    []byte
	etag  string
	ctype string
}

// assetCache serves embedded files straight from memory.
//
// http.FileServer over embed.FS can neither compress nor produce validators:
// embed.FS reports a zero ModTime, so no Last-Modified and no ETag is ever
// emitted and every refresh has to re-download the whole file (echarts alone
// is ~1 MB). Pre-rendering gzip and hashing here turns repeat visits into 304s
// and cuts the transfer to roughly a third.
type assetCache struct {
	mu sync.RWMutex
	m  map[string]*asset
	fs fs.FS
}

func newAssetCache(fsys fs.FS) *assetCache {
	return &assetCache{m: make(map[string]*asset), fs: fsys}
}

func (a *assetCache) get(name string) (*asset, bool) {
	a.mu.RLock()
	cached, ok := a.m[name]
	a.mu.RUnlock()
	if ok {
		return cached, true
	}
	data, err := fs.ReadFile(a.fs, name)
	if err != nil {
		return nil, false
	}
	sum := md5.Sum(data)
	a2 := &asset{
		data:  data,
		etag:  `"` + hex.EncodeToString(sum[:]) + `"`,
		ctype: mimeByName(name),
	}
	var buf bytes.Buffer
	if zw, zerr := gzip.NewWriterLevel(&buf, gzip.BestCompression); zerr == nil {
		_, _ = zw.Write(data)
		_ = zw.Close()
		if buf.Len() > 0 && buf.Len() < len(data) {
			a2.gz = buf.Bytes()
		}
	}
	a.mu.Lock()
	a.m[name] = a2
	a.mu.Unlock()
	return a2, true
}

func (a *assetCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	item, ok := a.get(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("ETag", item.etag)
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	w.Header().Set("Vary", "Accept-Encoding")
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, item.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := item.data
	if item.gz != nil && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		body = item.gz
	}
	w.Header().Set("Content-Type", item.ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, value := range r.Header.Values("Accept-Encoding") {
		for _, encoding := range strings.Split(value, ",") {
			parts := strings.Split(encoding, ";")
			if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
				continue
			}
			quality := 1.0
			for _, param := range parts[1:] {
				key, val, ok := strings.Cut(strings.TrimSpace(param), "=")
				if ok && strings.EqualFold(key, "q") {
					parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
					if err != nil || !(parsed >= 0 && parsed <= 1) {
						return false
					}
					quality = parsed
				}
			}
			return quality > 0
		}
	}
	return false
}

func mimeByName(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// gzipResponseWriter compresses a JSON/API response on the fly.
type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
}

func (g *gzipResponseWriter) start() {
	g.Header().Set("Content-Encoding", "gzip")
	g.Header().Add("Vary", "Accept-Encoding")
	g.Header().Del("Content-Length")
	g.gz = gzip.NewWriter(g.ResponseWriter)
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.Header().Del("Content-Length")
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz == nil {
		return g.ResponseWriter.Write(b)
	}
	return g.gz.Write(b)
}

func (g *gzipResponseWriter) finish() {
	if g.gz != nil {
		_ = g.gz.Close()
	}
}

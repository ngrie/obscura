package web

import (
	"bytes"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

// dist holds the Vite build. Only .gitkeep is committed, so the binary
// builds without a frontend and then serves notBuiltPage.
//
//go:embed all:dist
var dist embed.FS

func embeddedDist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // the directive guarantees the directory
	}
	return sub
}

// Inline styles would violate the CSP, so this page is unstyled.
const notBuiltPage = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Obscura</title></head>
<body>
<h1>Obscura</h1>
<p>The web frontend was not built into this binary. Run <code>make build</code>
or use <code>make dev</code> during development.</p>
</body>
</html>
`

// Extensions that Go's built-in MIME table may lack, depending on the
// system's mime.types.
var assetTypes = map[string]string{
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".html":        "text/html; charset=utf-8",
	".json":        "application/json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".txt":         "text/plain; charset=utf-8",
	".webmanifest": "application/manifest+json",
}

type spa struct {
	fsys  fs.FS
	index []byte
}

func newSPA(fsys fs.FS) *spa {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		index = []byte(notBuiltPage)
	}
	return &spa{fsys: fsys, index: index}
}

// ServeHTTP serves static files from the build. Hashed files below
// /assets/ never change and may be cached forever; any other unknown path
// gets index.html so that the client-side router can handle it.
func (s *spa) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	isAsset := strings.HasPrefix(name, "assets/")
	if name != "" && name != "index.html" && !hidden(name) && s.serveFile(w, r, name, isAsset) {
		return
	}
	if isAsset {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(s.index))
}

func hidden(name string) bool {
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func (s *spa) serveFile(w http.ResponseWriter, r *http.Request, name string, immutable bool) bool {
	f, err := s.fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	ext := path.Ext(name)
	ctype, ok := assetTypes[ext]
	if !ok {
		ctype = mime.TypeByExtension(ext)
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	if immutable {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Del("Pragma")
	}
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}

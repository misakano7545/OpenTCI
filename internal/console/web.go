package console

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/misakano7545/OpenTCI/internal/common"
)

//go:embed web/*
var webFS embed.FS

func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request) {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	if r.URL.Path == "/console" || r.URL.Path == "/console/" {
		r = r.Clone(r.Context())
		r.URL.Path = "/index.html"
	}
	if r.URL.Path == "/favicon.ico" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.FileServer(http.FS(sub)).ServeHTTP(w, r)
}

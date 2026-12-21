package guesttool

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed web/*
var gtWebFS embed.FS

// guestWebHandler serves the built-in GuestTool UI (web/index.html).
func guestWebHandler() http.Handler {
	sub, err := fs.Sub(gtWebFS, "web")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.FileServer(http.FS(sub))
}

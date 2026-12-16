package main

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/egoist/mygo"
)

//go:embed all:webdist
var webDistFS embed.FS

func webDistSubFS() fs.FS {
	sub, err := fs.Sub(webDistFS, "webdist")
	if err != nil {
		panic(err)
	}
	return sub
}

func newAppMux(hub *PreviewHub) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", hub.ServeMJPEG)
	mux.HandleFunc("/frame", hub.ServeLatestFrame)
	mux.Handle("/", mygo.FileServer(webDistSubFS()))
	return mux
}

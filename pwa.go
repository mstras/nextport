package main

import (
	"embed"
	"fmt"
	"log"
	"net/http"
	"strings"
)

//go:embed icons
var icons embed.FS

//go:embed sw.js
var worker []byte

var iconColors = map[string]string{"nextport": "#1f5f99", "hermit": "#8fd9cf", "jack": "#f4c430", "tug": "#7fb8e6", "beacon": "#22305c", "vintage": "#f6cfd9"}

// addPWA serves what browsers need to install nextport. None of it is private.
func addPWA(mux *http.ServeMux, icon string) {
	color, ok := iconColors[icon]
	if !ok {
		log.Fatalf("ICON: %q isn't one of nextport, hermit, jack, tug, beacon, vintage", icon)
	}
	serve := func(path, kind string, body []byte) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(body)
		})
	}
	for _, f := range []string{".svg", "-180.png", "-192.png", "-512.png", "-mask.png"} {
		kind := "image/png"
		if strings.HasSuffix(f, "svg") {
			kind = "image/svg+xml"
		}
		b, err := icons.ReadFile("icons/" + icon + f)
		if err != nil {
			log.Fatal(err)
		}
		serve("/icon"+f, kind, b)
	}
	serve("/sw.js", "text/javascript", worker)
	serve("/manifest.webmanifest", "application/manifest+json", fmt.Appendf(nil, `{"id":"/","name":"nextport","short_name":"nextport",
"description":"Ports in use, and the next one to use","start_url":"/","scope":"/","display":"standalone",
"background_color":%q,"theme_color":"#2b3c48","icons":[
{"src":"/icon-192.png","sizes":"192x192","type":"image/png"},
{"src":"/icon-512.png","sizes":"512x512","type":"image/png"},
{"src":"/icon-mask.png","sizes":"512x512","type":"image/png","purpose":"maskable"}]}`, color))
}

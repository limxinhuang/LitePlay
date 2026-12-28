package main

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
)

//go:embed web/*
var pages embed.FS

// Both entry points share the same media controls. Render static markup once.
func consoleHTML(path string) []byte {
	t := template.Must(template.ParseFS(pages, path, "web/admin/components.html"))
	var buf bytes.Buffer
	if err := t.Execute(&buf, nil); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

var standaloneHTML = consoleHTML("web/admin/index.html")
var hostedHTML = consoleHTML("web/host/index.html")

const browserCookie = "liteplay_device"

func sessionCookie(w http.ResponseWriter, token string) {
	age := 30 * 24 * 3600
	if token == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
}

func browserWrite(r *http.Request) bool {
	return r.Header.Get("Origin") != "" && r.Header.Get("X-LitePlay") == "1"
}

// 两个监听器先独立验证 Host。原生播放器不会发送浏览器来源头。
func sameSiteRequest(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	for _, origin := range r.Header.Values("Origin") {
		if origin != "http://"+r.Host {
			return false
		}
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return r.Method == "GET" && (r.URL.Path == "/" || r.URL.Path == "/admin/" || r.URL.Path == "/admin")
}

func servePage(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	path := r.URL.Path
	switch path {
	case "/":
		path = "/index.html"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "/admin", "/admin/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == "GET" {
			w.Write(standaloneHTML)
		}
		return true
	case "/icon.svg", "/admin/server.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case "/app.css", "/admin/admin.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "/app.js", "/admin/admin.js", "/admin/monitor.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	default:
		return false
	}
	b, err := pages.ReadFile("web" + path)
	if err != nil {
		fail(w, 500)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" {
		_, _ = w.Write(b)
	} else {
		w.WriteHeader(200)
	}
	return true
}

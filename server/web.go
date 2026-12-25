package main

import (
	"embed"
	"net/http"
)

//go:embed web/*
var pages embed.FS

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
	return r.Method == "GET" && r.URL.Path == "/"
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
	case "/icon.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case "/app.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "/app.js":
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

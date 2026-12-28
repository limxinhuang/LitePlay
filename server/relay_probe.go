package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

const probeSize = 4 << 20

type probeResult struct {
	Status  string  `json:"status"`
	Bytes   int64   `json:"bytes"`
	FirstMS int64   `json:"firstMS"`
	Mbps    float64 `json:"mbps"`
}

// Only the authenticated local console can start a probe. Use the same
// consumer path as a phone, pinned to our own current playback certificate.
func (a *access) measureRelay(ctx context.Context) probeResult {
	info := a.route.Load()
	if info == nil {
		return probeResult{Status: "disabled"}
	}
	m := info.meter
	key := make([]byte, 32)
	rand.Read(key)
	token := "Probe " + hex.EncodeToString(key)
	m.Lock()
	m.month()
	switch {
	case m.stream != nil:
		m.Unlock()
		return probeResult{Status: "playing"}
	case time.Now().Before(m.nextProbe):
		m.Unlock()
		return probeResult{Status: "wait"}
	case m.state.Used+probeSize > m.limit:
		m.Unlock()
		return probeResult{Status: "quota"}
	}
	m.nextProbe = time.Now().Add(15 * time.Second)
	m.probe = token
	m.Unlock()
	defer func() {
		m.Lock()
		if m.probe == token {
			m.probe = ""
		}
		m.Unlock()
	}()
	result := probeResult{Status: "unreachable"}
	cert, err := x509.ParseCertificate(info.Certificate)
	if err != nil {
		return result
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, DisableKeepAlives: true, DisableCompression: true}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+net.JoinHostPort(info.IP, strconv.Itoa(info.Port))+"/probe", nil)
	if err != nil {
		return result
	}
	req.Header.Set("Authorization", token)
	start := time.Now()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return result
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != probeSize {
		return result
	}
	var first [1]byte
	if _, err = io.ReadFull(resp.Body, first[:]); err != nil {
		return result
	}
	received := time.Now()
	result.FirstMS = received.Sub(start).Milliseconds()
	n, err := io.Copy(io.Discard, resp.Body)
	elapsed := time.Since(received).Seconds()
	result.Bytes = n + 1
	result.Status = "partial"
	if err == nil && result.Bytes == probeSize {
		result.Status = "ok"
	}
	if elapsed > 0 {
		result.Mbps = float64(n) * 8 / elapsed / 1e6
	}
	return result
}

// The one-use capability is scoped to this reverse listener. A device token
// or ordinary LAN request cannot generate test traffic.
func (m *remoteMeter) sendProbe(w http.ResponseWriter, r *http.Request) {
	m.Lock()
	if m.probe == "" || r.Header.Get("Authorization") != m.probe {
		m.Unlock()
		fail(w, 403)
		return
	}
	m.probe = ""
	m.Unlock()
	block := make([]byte, 32<<10)
	rand.Read(block)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(probeSize))
	writer := countedStream{w, m}
	for sent := 0; sent < probeSize; sent += len(block) {
		m.Lock()
		playing := m.stream != nil
		m.Unlock()
		if playing || r.Context().Err() != nil {
			return
		}
		if _, err := writer.Write(block); err != nil {
			return
		}
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLinuxControl(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	name := fmt.Sprintf("@liteplay-test-%d", os.Getpid())
	stop, err := listenControl(name, a)
	check(t, err)
	defer stop()
	if closeOther, err := listenControl(name, a); err == nil {
		closeOther()
		t.Fatal("second listener")
	}
	call := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		check(t, sendControl(name, args, &out))
		return out.String()
	}
	if sendControl(name, []string{"pair\ndevices"}, io.Discard) == nil {
		t.Fatal("invalid command")
	}
	if !regexp.MustCompile(`[0-9]{8}`).MatchString(call("admin")) {
		t.Fatal("missing management code")
	}
	code := regexp.MustCompile(`[0-9]{6}`).FindString(call("pair"))
	if code == "" {
		t.Fatal("missing code")
	}
	w := accessRequest(a, "POST", "/pair", "", fmt.Sprintf(`{"name":"电视","code":%q}`, code))
	if w.Code != 201 {
		t.Fatal("cannot exchange code")
	}
	var c credential
	check(t, json.Unmarshal(w.Body.Bytes(), &c))
	list := call("devices")
	if !strings.Contains(list, "电视") || strings.Contains(list, c.Token) {
		t.Fatal("device list")
	}
	id := folders(t, s, "")[0].ID
	r := httptest.NewRequest("GET", "/stream/"+id, nil)
	r.Header.Set("Authorization", "Bearer "+c.Token)
	r.Header.Set("Range", "bytes=1-3")
	resp := httptest.NewRecorder()
	a.ServeHTTP(resp, r)
	if resp.Code != 206 || resp.Body.String() != "123" {
		t.Fatal("stream failed")
	}
	call("revoke", strconv.FormatInt(c.ID, 10))
	if accessRequest(a, "GET", "/stream/"+id, c.Token, "").Code != 401 || strings.Contains(call("devices"), "电视") {
		t.Fatal("revocation failed")
	}
}

package main

import (
	"strings"
	"testing"
	"time"
)

func TestVolumeGuard(t *testing.T) {
	const uuid = "aaaaaaaa-1234-4321-bbbb-9876543210ab"
	const mount = "/Volumes/Media"
	var g volumeGuard
	if g.configure("bad") == nil || g.configure("") != nil {
		t.Fatal("volume argument")
	}
	never := func() string { t.Fatal("unexpected lookup"); return "" }
	if g.matches("/", "root", never) || g.matches("/System/Volumes/Data", "data", never) || !g.matches(mount, "usb", never) {
		t.Fatal("mount state")
	}
	g.expected = uuid
	checkID := func() string { return strings.ToUpper(uuid) }
	if !g.matches(mount, "disk2", checkID) || !g.matches(mount, "disk2", never) {
		t.Fatal("matching volume")
	}
	if g.matches(mount, "disk3", func() string { return "other" }) {
		t.Fatal("wrong volume")
	}
	if g.matches(mount, "disk2", func() string { return "" }) {
		t.Fatal("probe failure")
	}
	if !g.matches(mount, "disk2", checkID) {
		t.Fatal("reconnect")
	}
	g.validUntil = time.Time{}
	if g.matches(mount, "disk2", func() string { return "other" }) {
		t.Fatal("stale cache")
	}
}

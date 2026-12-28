package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAuditSettings(t *testing.T) {
	a, m, tree := moveFixture(t)
	m.settings.Enabled = false
	cookie := adminLogin(t, a)
	for i, body := range []string{`{"enabled":true,"configVersion":0,"quotaGB":4}`, `{"enabled":false,"configVersion":1,"quotaGB":2}`} {
		if w := adminCall(t, a, "POST", "move-settings", body, cookie); w.Code != 200 {
			t.Fatal(w.Code)
		}
		data, err := os.ReadFile(filepath.Join(tree.Data, "move.json"))
		if err != nil {
			t.Fatal(err)
		}
		var saved moveSettings
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		if saved != m.settings {
			t.Errorf("save %d: memory enabled=%v quota=%d version=%d, disk enabled=%v quota=%d version=%d", i+1, m.settings.Enabled, m.settings.QuotaGB, m.settings.ConfigVersion, saved.Enabled, saved.QuotaGB, saved.ConfigVersion)
		}
	}
}

func TestSettingsRestartAndWriteFailure(t *testing.T) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	if err := os.MkdirAll(filepath.Join(tree.Target, "chosen"), 0700); err != nil {
		t.Fatal(err)
	}
	previous := m.sink.ScopeID()
	m.dir = filepath.Join(tree.Data, "absent")
	if w := adminCall(t, a, "POST", "move-settings", `{"enabled":false,"scope":"chosen","configVersion":0}`, cookie); w.Code != 500 {
		t.Fatal(w.Code)
	}
	if !m.settings.Enabled || m.sink.ScopeID() != previous {
		t.Fatal("失败后设置变化")
	}
	m.dir = tree.Data
	if w := adminCall(t, a, "POST", "move-settings", `{"enabled":false,"scope":"chosen","configVersion":0}`, cookie); w.Code != 200 {
		t.Fatal(w.Code)
	}
	m.close()
	next, err := newMoveService(tree.Target, tree.Data, "volume-test00000000000000000001", "测试", "")
	if err != nil {
		t.Fatal(err)
	}
	defer next.close()
	if next.settings != m.settings || next.settings.Enabled {
		t.Fatal("重启后开关变化")
	}
}

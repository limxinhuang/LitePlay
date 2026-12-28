package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPiTelemetry(t *testing.T) {
	var m hostMonitor
	if m.cpuSample("cpu 25 0 25 50 0 0 0 0 0 0") != nil {
		t.Fatal("first sample")
	}
	if cpu := m.cpuSample("cpu 40 0 35 120 5 0 0 0 2 0"); cpu == nil || *cpu != 25 {
		t.Fatal("cpu")
	}
	for raw, want := range map[string]uint32{"throttled=0x50005\n": 0x50005, "throttled=0x0": 0} {
		if v := parseBoardStatus(raw); v == nil || *v != want {
			t.Fatal("power flags")
		}
	}
	if parseBoardStatus("permission denied") != nil {
		t.Fatal("false normal")
	}
	first := m.sample(t.Context())
	if first.Memory == 0 || first.Available == 0 || first.Load == nil {
		t.Fatal("proc data")
	}
}
func TestSMARTParsing(t *testing.T) {
	data := []byte(`{"serial_number":"private","smart_status":{"passed":true},"temperature":{"current":37},"power_on_time":{"hours":230},"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":0}},{"id":197,"raw":{"value":0}}]}}`)
	healthy := parseSMART(data, 0)
	if healthy.Status != "passed" || *healthy.Temperature != 37 || *healthy.Hours != 230 || *healthy.Reallocated != 0 || *healthy.Pending != 0 {
		t.Fatal("health summary")
	}
	b, err := json.Marshal(healthy)
	check(t, err)
	if strings.Contains(string(b), "private") {
		t.Fatal("leaked SMART fields")
	}
	for code, want := range map[int]string{3: "sleep", 8: "failed", 64: "warning", 4: "unknown"} {
		if parseSMART(data, code).Status != want {
			t.Fatal("exit flags", code)
		}
	}
	for raw, want := range map[string]string{
		"bad": "unavailable", `{"smart_status":{"passed":false}}`: "failed",
		`{"messages":["Permission denied"]}`: "permission", `{}`: "unsupported",
		`{"ata_smart_attributes":{"table":[{"id":197,"raw":{"value":1}}]}}`: "warning",
	} {
		if parseSMART([]byte(raw), 0).Status != want {
			t.Fatal("wrong SMART status", want)
		}
	}
	s, _, _ := fixture(t)
	root, err := s.root()
	check(t, err)
	defer root.Close()
	if readSmart(t.Context(), root, "").Status != "uuid" {
		t.Fatal("missing volume guard")
	}
	if _, err := physicalDisk("../sda"); err == nil {
		t.Fatal("invalid disk")
	}
}

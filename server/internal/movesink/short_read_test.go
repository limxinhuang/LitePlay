package movesink

import (
	"bytes"
	"liteplay/server/internal/movetest"
	"testing"
)

func TestAuditShortBody(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "audit")
	s.SetPolicy(1500, 5, nil)
	data := movetest.Bytes(21, 1000)
	bid, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"audit.mkv"}, [][]byte{data})
	fid := parseManifest(t, raw).Files[0].FileID
	body := bytes.NewReader(data[:700])
	_, err := s.Chunk(d.ID, ChunkHeader{BatchID: bid, FileID: fid, Epoch: s.Epoch(), Offset: 0, Length: 1000, SHA256: movetest.Checksum(data)}, body)
	if err == nil || body.Len() != 0 {
		t.Fatal("no short read")
	}
	_, used, res, _ := s.QuotaOverview()
	if used != 700 {
		t.Errorf("read 700, charged %d, reserved %d", used, res)
	}
}

package movesink

import (
	"bytes"
	"errors"
	"liteplay/server/internal/movetest"
	"testing"
	"time"
)

func TestMonthQuotaAndFailure(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(23, 1000)
	id, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"test.mp4"}, [][]byte{data})
	fid := parseManifest(t, raw).Files[0].FileID
	now := time.Date(2030, 12, 31, 23, 59, 59, 0, time.Local)
	s.now = func() time.Time { return now }
	s.SetPolicy(600, 5, nil)
	send := func(start, end int, wantErr bool) {
		t.Helper()
		b := bytes.NewReader(data[start:end])
		_, err := s.Chunk(d.ID, ChunkHeader{BatchID: id, FileID: fid, Epoch: s.Epoch(), Offset: int64(start), Length: int64(end - start), SHA256: movetest.Checksum(data[start:end])}, b)
		if wantErr && (!errors.Is(err, ErrQuota) || b.Len() != end-start) {
			t.Fatalf("额度拒收时读入了数据或错误分类异常 %v", err)
		}
		if !wantErr && err != nil {
			t.Fatal(err)
		}
	}
	send(0, 500, false)
	send(500, 700, true)
	now = now.Add(time.Second)
	send(500, 700, false)
	if mo, used, r, _ := s.QuotaOverview(); mo != "2031-01" || used != 200 || r != 0 {
		t.Fatal(mo, used, r)
	}
	now = now.Add(-time.Second)
	send(700, 750, true)
	now = now.Add(time.Second)
	if _, err := s.db.Exec("CREATE TRIGGER fail_quota BEFORE UPDATE ON move_quota BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	buf := bytes.NewReader(data[700:])
	_, err := s.Chunk(d.ID, ChunkHeader{BatchID: id, FileID: fid, Epoch: s.Epoch(), Offset: 700, Length: 300, SHA256: movetest.Checksum(data[700:])}, buf)
	if err == nil || buf.Len() != 300 {
		t.Fatal("账本不可写时仍接收正文")
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_quota"); err != nil {
		t.Fatal(err)
	}
	send(700, 1000, false)
	tree.VerifyOutside(t)
}

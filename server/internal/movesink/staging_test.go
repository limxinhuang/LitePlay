package movesink

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movetest"
)

func TestStagingUpgradeCancelled(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	id, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"old.mkv"}, [][]byte{movetest.Bytes(31, 800)})
	m := parseManifest(t, raw)
	f := &m.Files[0]
	// 旧版本的取消记录仍保留 367 MiB 断点。截长临时文件，不使用真实片源。
	const size = 367 << 20
	f.Size = size * 2
	raw, err := m.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(tree.Target, stagingRel(id, f.FileID))
	if err = os.Truncate(name, size); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE move_files SET size=?,durable=?,state=? WHERE batch_id=?`, f.Size, size, moveproto.FileReceiving, id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE move_batches SET manifest=?,digest=?,reserved=?,cancel_intent=1,state=? WHERE id=?`, raw, moveproto.DigestBytes(raw), size, moveproto.StateCancelled, id); err != nil {
		t.Fatal(err)
	}
	if used, err := s.StagingUsage(); err != nil || used != size {
		t.Fatal("升级前暂存占用不符", used, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openSink(t, tree, ".")
	s.SetMountProbe(func() bool { return true })
	s.StartStagingMaintenance()
	deadline := time.Now().Add(5 * time.Second)
	for {
		used, err := s.StagingUsage()
		if err != nil {
			t.Fatal(err)
		}
		if used == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("启动未回收旧版暂存")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = os.Lstat(name); !os.IsNotExist(err) {
		t.Fatal("旧版暂存仍在")
	}
	batches, err := s.AdminBatches()
	if err != nil || len(batches) != 1 || batches[0].StagingBytes != 0 || batches[0].DurableBytes != size {
		t.Fatal("暂存和历史传输量未区分", err)
	}
	if err = s.CleanupStaging(id); err != nil {
		t.Fatal("重复清理失败", err)
	}
	tree.VerifyOutside(t)
}

func TestStagingRetention(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(31, 800)
	paths := map[string]string{}
	ids := map[string]string{}
	for _, state := range []string{"failed", "paused", "transferring", "manual", "committed", "recent", "review"} {
		id, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{state + ".mp4"}, [][]byte{data})
		f := parseManifest(t, raw).Files[0]
		sendChunks(t, s, d.ID, id, f.FileID, data[:300], 300)
		ids[state] = id
		paths[state] = filepath.Join(tree.Target, stagingRel(id, f.FileID))
		switch state {
		case "failed", "manual":
			s.failBatch(id, ErrSync)
		case "paused":
			if _, err := s.Pause(d.ID, id, 0); err != nil {
				t.Fatal(err)
			}
		case "committed", "review":
			if _, err := s.db.Exec("UPDATE move_batches SET state=? WHERE id=?", state, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkFile := func(key string, exists bool) {
		t.Helper()
		_, err := os.Lstat(paths[key])
		if exists && err != nil || !exists && !os.IsNotExist(err) {
			t.Fatal(key, exists, err)
		}
	}
	base := time.Now().Add(-StagingRetention).UnixMilli()
	if _, err := s.db.Exec("UPDATE move_batches SET updated=? WHERE id<>?", base, ids["recent"]); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openSink(t, tree, ".")
	now := time.UnixMilli(base).Add(StagingRetention - time.Millisecond)
	s.now = func() time.Time { return now }
	s.sweepStaging()
	for key := range paths {
		checkFile(key, true)
	}
	if err := s.CleanupStaging(ids["manual"]); err != nil {
		t.Fatal(err)
	}
	checkFile("manual", false)
	if err := s.CleanupStaging(ids["paused"]); !errors.Is(err, ErrState) {
		t.Fatal("暂停被清理", err)
	}
	if err := s.CleanupStaging(ids["recent"]); !errors.Is(err, ErrState) {
		t.Fatal("传输中被清理", err)
	}
	// 7 天到期前的断点可以续写，续写后重新计时。
	id := ids["transferring"]
	st, err := s.Status(d.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	h := ChunkHeader{BatchID: id, FileID: st.Files[0].FileID, Epoch: s.Epoch(), Offset: 300, Length: 500, SHA256: movetest.Checksum(data[300:])}
	if _, err = s.Chunk(d.ID, h, bytes.NewReader(data[300:])); err != nil {
		t.Fatal("续写失败", err)
	}
	now = now.Add(time.Millisecond)
	s.sweepStaging()
	checkFile("failed", false)
	checkFile("transferring", true)
	now = now.Add(StagingRetention)
	s.sweepStaging()
	checkFile("transferring", false)
	if _, err = s.Chunk(d.ID, h, bytes.NewReader(data[300:])); !errors.Is(err, ErrState) {
		t.Fatal("过期后仍可写入", err)
	}
	for _, key := range []string{"paused", "committed", "review"} {
		checkFile(key, true)
	}
	tree.VerifyOutside(t)
}

func TestStagingOwnership(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(11, 800)
	id, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"keep.mp4", "drop.mp4"}, [][]byte{data, data})
	m := parseManifest(t, raw)
	for _, f := range m.Files {
		sendChunks(t, s, d.ID, id, f.FileID, data[:300], 300)
	}
	if _, err := s.db.Exec("UPDATE move_files SET state=? WHERE batch_id=? AND file_id=?", moveproto.FilePublished, id, m.Files[0].FileID); err != nil {
		t.Fatal(err)
	}
	// 取消时有块仍在写，等后台检查时卷已经离线。
	s.writeMu.Lock()
	_, err := s.Cancel(d.ID, id, 0)
	s.writeMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s.SetMountProbe(func() bool { return false })
	s.sweepStaging()
	if used, err := s.StagingUsage(); used != 300 || err != nil {
		t.Fatal("离线时不得清理", used, err)
	}
	s.SetMountProbe(func() bool { return true })
	path := filepath.Join(tree.Target, stagingRel(id, m.Files[1].FileID))
	extra := filepath.Join(tree.Target, "extra.mp4")
	if err := os.Link(path, extra); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanupStaging(id); !errors.Is(err, ErrStaging) {
		t.Fatal("硬链接必须保留", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	s.sweepStaging()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("归属核验通过后应回收")
	}
	if _, err := os.Stat(filepath.Join(tree.Target, stagingRel(id, m.Files[0].FileID))); err != nil {
		t.Fatal("触碰已发布项", err)
	}
	tree.VerifyOutside(t)
}

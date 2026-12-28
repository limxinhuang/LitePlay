package movetest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFixtures(t *testing.T) {
	tree := NewTree(t)
	a := WriteFile(t, filepath.Join(tree.SourceA, "第 1 集.mkv"), 1, 1<<20)
	b := WriteFile(t, filepath.Join(tree.SourceB, "第 1 集.mkv"), 2, 1<<20)
	if a == b {
		t.Fatal("不同 seed 必须产生不同内容")
	}
	if a != MustHash(t, filepath.Join(tree.SourceA, "第 1 集.mkv")) {
		t.Fatal("哈希不一致")
	}
	if len(Bytes(3, 0)) != 0 {
		t.Fatal("零长度")
	}
	tree.VerifyOutside(t)
	// 哨兵被改动时必须报错。
	if err := os.WriteFile(tree.Outside.Path, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if tree.Outside.Check() == nil {
		t.Fatal("哨兵校验未拦截改动")
	}
}

func TestVideoSample(t *testing.T) {
	dir := t.TempDir()
	sum := VideoSample(t, dir, "样本.mp4")
	if sum == "" {
		t.Fatal("缺少哈希")
	}
	info, err := os.Stat(filepath.Join(dir, "样本.mp4"))
	if err != nil || info.Size() < 10000 {
		t.Fatalf("样本过小: %v", err)
	}
}

// Package movetest 为视频搬移测试提供隔离夹具：合成字节、源/目标目录树、
// 哨兵文件与独立 SHA-256 校验。只使用调用方传入的临时目录，不访问真实片源、
// 生产数据库或线上服务。合成字节不是可解码视频；需要真实解码时另用 FFmpeg。
package movetest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Bytes 生成确定性的伪随机内容。相同 seed 与长度得到相同字节，
// 不同 seed 的内容不同，便于构造同长度不同内容的样本。
func Bytes(seed int64, n int64) []byte {
	if n < 0 {
		panic("movetest: negative size")
	}
	b := make([]byte, n)
	state := uint64(seed)*6361136223846793005 + 1441111111111163407
	for i := range b {
		state = state*6361136223846793005 + 1441111111111163407
		b[i] = byte(state >> 33)
	}
	return b
}

// Hash 流式计算文件 SHA-256，内存占用与文件大小无关。
func Hash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WriteFile 写入合成样本并返回独立计算的哈希。
func WriteFile(t testing.TB, path string, seed, n int64) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, Bytes(seed, n), 0600); err != nil {
		t.Fatal(err)
	}
	sum, err := Hash(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// Sentinel 是放在测试目录之外的哨兵文件，用于证明越界写入或误删没有发生。
type Sentinel struct {
	Path string
	Hash string
	Size int64
}

// NewSentinel 在指定路径创建哨兵并记录内容与身份。
func NewSentinel(t testing.TB, path string, seed int64) Sentinel {
	t.Helper()
	sum := WriteFile(t, path, seed, 4096)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return Sentinel{Path: path, Hash: sum, Size: info.Size()}
}

// Check 确认哨兵内容和大小未变。任何差异都说明测试越界。
func (s Sentinel) Check() error {
	sum, err := Hash(s.Path)
	if err != nil {
		return fmt.Errorf("哨兵文件丢失或不可读: %w", err)
	}
	info, err := os.Stat(s.Path)
	if err != nil || info.Size() != s.Size || sum != s.Hash {
		return fmt.Errorf("哨兵文件被改动: %s", filepath.Base(s.Path))
	}
	return nil
}

// Verify 确认哨兵未受影响，失败时终止当前测试。
func (s Sentinel) Verify(t testing.TB) {
	t.Helper()
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
}

// Tree 是一次搬移测试的隔离布局：两个独立源目录、一个目标卷、
// 一个数据区，以及位于所有目录之外的哨兵。全部位于 t.TempDir() 内。
type Tree struct {
	Base    string
	SourceA string
	SourceB string
	Target  string
	Data    string
	Outside Sentinel
}

// NewTree 创建隔离布局。目标卷初始为空，可自由建目录。
func NewTree(t testing.TB) Tree {
	t.Helper()
	base := t.TempDir()
	tree := Tree{
		Base:    base,
		SourceA: filepath.Join(base, "源 A"),
		SourceB: filepath.Join(base, "源 B"),
		Target:  filepath.Join(base, "目标卷"),
		Data:    filepath.Join(base, "数据"),
	}
	for _, dir := range []string{tree.SourceA, tree.SourceB, tree.Target, tree.Data} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	tree.Outside = NewSentinel(t, filepath.Join(base, "之外", "哨兵.bin"), 99)
	return tree
}

// VerifyOutside 复核哨兵未受影响。
func (tr Tree) VerifyOutside(t testing.TB) {
	t.Helper()
	tr.Outside.Verify(t)
}

// VideoSample 用 FFmpeg 生成可解码的合成 H.264 样本（无声、24 秒、320x180）。
// 缺少 FFmpeg 时跳过当前测试。只写入调用方指定的临时目录。
func VideoSample(t testing.TB, dir, name string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("缺少 FFmpeg，跳过可解码样本")
	}
	path := filepath.Join(dir, name)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24",
		"-t", "24", "-c:v", "libx264", "-threads", "2", "-pix_fmt", "yuv420p",
		"-g", "48", "-sc_threshold", "0", "-an", path}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("合成视频失败: %v %s", err, out)
	}
	sum, err := Hash(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// FileIdentity 记录用于对账的文件身份（大小与修改时间纳秒）。
// 平台相关的文件 ID 由各端自己的代码补充。
type FileIdentity struct {
	Size    int64
	ModNano int64
}

// IdentityOf 读取当前身份；文件不存在时返回错误。
func IdentityOf(path string) (FileIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileIdentity{}, err
	}
	return FileIdentity{Size: info.Size(), ModNano: info.ModTime().UnixNano()}, nil
}

// Checksum 返回字节内容的 SHA-256 十六进制。
func Checksum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// MustHash 是 Hash 的测试便捷形式。
func MustHash(t testing.TB, path string) string {
	t.Helper()
	sum, err := Hash(path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

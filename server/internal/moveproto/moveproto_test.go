package moveproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"liteplay/server/internal/relay"
)

func testCertificate(t *testing.T) ([]byte, []byte) {
	t.Helper()
	id, err := relay.NewIdentity(net.ParseIP("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	return id.DER, id.Key
}

func marshalBinding(b Binding) ([]byte, error) {
	return json.Marshal(b)
}

func vectorManifest() Manifest {
	return Manifest{
		Protocol: Version,
		BatchID:  "batch-0000000000000001",
		VolumeID: "volume-0000000000000001",
		DirID:    "dir-0000000000000001",
		Files: []ManifestFile{
			{FileID: "file-0000000000000001", Name: "第 1 集.mkv", Size: 1048576, SHA256: strings.Repeat("ab", 32), Order: 0},
			{FileID: "file-0000000000000002", Name: "Episode 2 (1080p).mp4", Size: 2097152, SHA256: strings.Repeat("cd", 32), Order: 1},
		},
	}
}

// 固定测试向量：规范字节与摘要必须跨版本稳定。
func TestCanonicalVector(t *testing.T) {
	m := vectorManifest()
	raw, err := m.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	const wantJSON = `{"protocol":1,"batchId":"batch-0000000000000001","volumeId":"volume-0000000000000001","dirId":"dir-0000000000000001","files":[{"fileId":"file-0000000000000001","name":"第 1 集.mkv","size":1048576,"sha256":"abababababababababababababababababababababababababababababababab","order":0},{"fileId":"file-0000000000000002","name":"Episode 2 (1080p).mp4","size":2097152,"sha256":"cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd","order":1}]}`
	if string(raw) != wantJSON {
		t.Fatalf("规范字节变化:\n%s", raw)
	}
	sum := sha256.Sum256(raw)
	digest, err := m.Digest()
	if err != nil || digest != hex.EncodeToString(sum[:]) {
		t.Fatal("摘要不一致")
	}
	if DigestBytes(raw) != digest {
		t.Fatal("原始字节摘要不一致")
	}
	// 解析往返必须保持字节不变。
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := parsed.CanonicalBytes()
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatal("往返后字节变化")
	}
}

func TestManifestValidation(t *testing.T) {
	base := vectorManifest()
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(m *Manifest){
		func(m *Manifest) { m.Protocol = 2 },
		func(m *Manifest) { m.BatchID = "短" },
		func(m *Manifest) { m.Files = nil },
		func(m *Manifest) { m.Files[1].Order = 5 },
		func(m *Manifest) { m.Files[1].FileID = m.Files[0].FileID },
		func(m *Manifest) { m.Files[1].Name = m.Files[0].Name },
		func(m *Manifest) { m.Files[1].Name = strings.ToUpper(m.Files[0].Name) }, // 大小写冲突
		func(m *Manifest) { m.Files[0].Size = 0 },
		func(m *Manifest) { m.Files[0].Size = -1 },
		func(m *Manifest) { m.Files[0].SHA256 = "xyz" },
		func(m *Manifest) { m.Files[0].Name = "../escape.mkv" },
		func(m *Manifest) { m.Files[0].Name = "a/b.mkv" },
		func(m *Manifest) { m.Files[0].Name = `a\b.mkv` },
		func(m *Manifest) { m.Files[0].Name = "CON.mkv" },
		func(m *Manifest) { m.Files[0].Name = "name." },
		func(m *Manifest) { m.Files[0].Name = "name " },
		func(m *Manifest) { m.Files[0].Name = "a:b.mkv" },
		func(m *Manifest) { m.Files[0].Name = "a\x00b.mkv" },
		func(m *Manifest) { m.Files[0].Name = strings.Repeat("名", 100) }, // >255 字节
	}
	for i, mutate := range bad {
		m := vectorManifest()
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Fatalf("用例 %d 应被拒绝", i)
		}
	}
	// 100 个文件合法，101 个拒绝。
	m := vectorManifest()
	m.Files = nil
	for i := 0; i < MaxBatchFiles; i++ {
		m.Files = append(m.Files, ManifestFile{
			FileID: "file-" + strings.Repeat("0", 15) + string(rune('a'+i%26)) + string(rune('a'+i/26)),
			Name:   "视频 " + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".mkv",
			Size:   1, SHA256: strings.Repeat("00", 32), Order: i,
		})
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	m.Files = append(m.Files, ManifestFile{FileID: "file-extra000000000001", Name: "extra.mkv", Size: 1, SHA256: strings.Repeat("00", 32), Order: MaxBatchFiles})
	if err := m.Validate(); err == nil {
		t.Fatal("超出批上限")
	}
}

func TestParseManifestStrict(t *testing.T) {
	raw, _ := vectorManifest().CanonicalBytes()
	if _, err := ParseManifest(append(raw, []byte(" {}")...)); err == nil {
		t.Fatal("多余内容")
	}
	if _, err := ParseManifest([]byte(`{"protocol":1,"unknown":true}`)); err == nil {
		t.Fatal("未知字段")
	}
	if _, err := ParseManifest(bytes.Repeat([]byte("x"), MaxControlBytes+1)); err == nil {
		t.Fatal("超限")
	}
}

func TestBindingRoundTrip(t *testing.T) {
	// 用自签证书构造合法绑定（仅测试，不用于生产）。
	der, _ := testCertificate(t)
	now := time.Now().UnixMilli()
	b := Binding{
		Protocol: Version, Instance: "home-0000000000000001",
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  "enroll-0000000000000001",
		Secret:      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		Expires:     now + 600000, Alias: "家庭媒体盘 / 剧集",
		Fingerprint: Fingerprint(der),
	}
	raw, err := marshalBinding(b)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseBinding(raw, now)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Alias != b.Alias || parsed.Enrollment != b.Enrollment {
		t.Fatal("字段丢失")
	}
	// 过期拒绝。
	if _, err := ParseBinding(raw, now+600001); err == nil {
		t.Fatal("过期绑定")
	}
	// 指纹不符拒绝。
	bad := b
	bad.Fingerprint = "0000-0000-0000-0000"
	rawBad, _ := marshalBinding(bad)
	if _, err := ParseBinding(rawBad, now); err == nil {
		t.Fatal("错误指纹")
	}
	// 未知字段拒绝。
	if _, err := ParseBinding([]byte(`{"protocol":1,"exec":"rm"}`), now); err == nil {
		t.Fatal("未知字段")
	}
	// 秘密长度不符拒绝。
	badSecret := b
	badSecret.Secret = base64.StdEncoding.EncodeToString([]byte{1, 2, 3})
	rawSecret, _ := marshalBinding(badSecret)
	if _, err := ParseBinding(rawSecret, now); err == nil {
		t.Fatal("短秘密")
	}
}

func TestEnvelope(t *testing.T) {
	e := Fail("req-1", Quota, 5000)
	if e.Code != Quota || e.Message == "" || e.RetryAfterMs != 5000 {
		t.Fatal("失败外壳")
	}
	if strings.Contains(e.Message, "/") {
		t.Fatal("消息泄露路径")
	}
	var v struct {
		A int `json:"a"`
	}
	if err := DecodeStrict([]byte(`{"a":1}`), &v); err != nil || v.A != 1 {
		t.Fatal("严格解码")
	}
	if err := DecodeStrict([]byte(`{"a":1,"b":2}`), &v); err == nil {
		t.Fatal("未知字段")
	}
}

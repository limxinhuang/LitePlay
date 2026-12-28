package movehost

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// ServiceName 是 SCM 服务名。每台机器一个实例。
const ServiceName = "LitePlayMove"

// ServiceDataDir 是服务模式的受控 ProgramData 子目录。
func ServiceDataDir() string {
	base := os.Getenv("ProgramData")
	if base == "" {
		base = `C:\ProgramData`
	}
	return filepath.Join(base, "LitePlay", "move")
}

// OwnerRecord 是安装时登记的唯一获准绑定用户（首版一位）。
type OwnerRecord struct {
	OwnerSID  string `json:"ownerSid"`
	Account   string `json:"account"`
	Installed int64  `json:"installed"`
}

func ownerPath(dataDir string) string { return filepath.Join(dataDir, "owner.json") }

// LoadOwner 读取安装时登记的绑定用户。服务模式据此设置管道 ACL。
func LoadOwner(dataDir string) (*OwnerRecord, error) {
	raw, err := os.ReadFile(ownerPath(dataDir))
	if err != nil {
		return nil, errors.New("服务未由 service-install 初始化（缺少拥有者登记）")
	}
	var rec OwnerRecord
	if json.Unmarshal(raw, &rec) != nil || !validSIDFormat(rec.OwnerSID) {
		return nil, errors.New("拥有者登记损坏，请重新安装服务")
	}
	return &rec, nil
}

// SaveOwner 登记绑定用户（安装时用；测试可注入）。
func SaveOwner(dataDir string, rec OwnerRecord) error {
	if !validSIDFormat(rec.OwnerSID) {
		return errors.New("绑定用户身份不合法")
	}
	raw, _ := json.Marshal(rec)
	return os.WriteFile(ownerPath(dataDir), raw, 0600)
}

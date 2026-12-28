package moveproto

// 以下数据对象在发送端与接收端共享。接收端负责签发与复核，
// 发送端只按原样消费，不得据此推断授权。

// Limits 公布实际资源限制。
type Limits struct {
	MaxBatchFiles int `json:"maxBatchFiles"`
	MaxDirPage    int `json:"maxDirPage"`
	MaxNameBytes  int `json:"maxNameBytes"`
	ChunkBytes    int `json:"chunkBytes"`
	MinChunkBytes int `json:"minChunkBytes"`
}

// Capabilities 是能力响应。CanMove 在删除闸门与保护验证通过前恒为 false。
type Capabilities struct {
	VolumeAlias string   `json:"volumeAlias"`
	VolumeID    string   `json:"volumeId"`
	MountEpoch  string   `json:"mountEpoch"`
	ScopeID     string   `json:"scopeId"`
	RootDirID   string   `json:"rootDirId"`
	FreeBytes   int64    `json:"freeBytes"`
	Writable    bool     `json:"writable"`
	CanCopy     bool     `json:"canCopy"`
	CanMove     bool     `json:"canMove"`
	Limits      Limits   `json:"limits"`
	Formats     []string `json:"formats"`
}

// Crumb 是面包屑中的一级。
type Crumb struct {
	DirID string `json:"dirId"`
	Name  string `json:"name"`
}

// DirEntry 是一个可选子目录。空目录同样返回。
type DirEntry struct {
	DirID string `json:"dirId"`
	Name  string `json:"name"`
}

// DirPage 是目录枚举结果。游标绑定目录版本，刷新后旧游标失效。
type DirPage struct {
	DirID      string     `json:"dirId"`
	ParentID   string     `json:"parentId,omitempty"`
	Breadcrumb []Crumb    `json:"breadcrumb"`
	Entries    []DirEntry `json:"entries"`
	NextCursor string     `json:"nextCursor,omitempty"`
	Epoch      string     `json:"epoch"`
	VolumeID   string     `json:"volumeId"`
}

// Device 是已登记的搬移设备摘要（不含凭据）。
type Device struct {
	ID         string `json:"id"`
	Alias      string `json:"alias"`
	Generation int64  `json:"generation"`
	Scope      string `json:"scope"`
	EnrolledAt int64  `json:"enrolledAt"`
	RevokedAt  int64  `json:"revokedAt,omitempty"`
	LastSeen   int64  `json:"lastSeen"`
}

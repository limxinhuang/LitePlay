package movesource

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// sourceIdentity 是源对象的身份快照：卷序列号、对象 ID、父目录对象 ID
// 与属性、长度、修改时间、链接数、文件属性。路径不是身份——同路径的
// 新对象 ID 不同；同大小同时间的替代物也靠对象 ID 与全哈希识别（D09/D10）。
type sourceIdentity struct {
	Volume      uint64
	Object      [16]byte
	Parent      [16]byte
	ParentAttrs uint32
	Size        int64
	ModTime     int64 // UnixNano
	Nlink       uint32
	Attrs       uint32
}

// String 是规范化编码，用于冻结快照与后续逐项比对。
func (id sourceIdentity) String() string {
	return fmt.Sprintf("v1-%016x-%s-%s-%08x-%d-%d-%d-%08x",
		id.Volume, hex.EncodeToString(id.Object[:]), hex.EncodeToString(id.Parent[:]),
		id.ParentAttrs, id.Size, id.ModTime, id.Nlink, id.Attrs)
}

func parseIdentity(s string) (sourceIdentity, error) {
	var id sourceIdentity
	parts := strings.Split(s, "-")
	if len(parts) != 9 || parts[0] != "v1" {
		return id, errors.New("身份快照格式无效")
	}
	vol, err := strconv.ParseUint(parts[1], 16, 64)
	if err != nil {
		return id, errors.New("身份快照卷标识无效")
	}
	obj, err := hex.DecodeString(parts[2])
	if err != nil || len(obj) != 16 {
		return id, errors.New("身份快照对象 ID 无效")
	}
	parent, err := hex.DecodeString(parts[3])
	if err != nil || len(parent) != 16 {
		return id, errors.New("身份快照父目录无效")
	}
	pattrs, err := strconv.ParseUint(parts[4], 16, 32)
	if err != nil {
		return id, errors.New("身份快照父目录属性无效")
	}
	size, err := strconv.ParseInt(parts[5], 10, 64)
	if err != nil {
		return id, errors.New("身份快照长度无效")
	}
	mtime, err := strconv.ParseInt(parts[6], 10, 64)
	if err != nil {
		return id, errors.New("身份快照时间无效")
	}
	nlink, err := strconv.ParseUint(parts[7], 10, 32)
	if err != nil {
		return id, errors.New("身份快照链接数无效")
	}
	attrs, err := strconv.ParseUint(parts[8], 16, 32)
	if err != nil {
		return id, errors.New("身份快照属性无效")
	}
	id.Volume = vol
	copy(id.Object[:], obj)
	copy(id.Parent[:], parent)
	id.ParentAttrs = uint32(pattrs)
	id.Size = size
	id.ModTime = mtime
	id.Nlink = uint32(nlink)
	id.Attrs = uint32(attrs)
	return id, nil
}

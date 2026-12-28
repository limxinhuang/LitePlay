package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// 从受信任的启动参数解析对应的物理磁盘，管理 API 不接受设备路径或命令。
var diskPattern = regexp.MustCompile(`^(sd[a-z]+|nvme[0-9]+n[0-9]+)$`)

func physicalDisk(uuid string) (string, error) {
	if !uuidPattern.MatchString(uuid) && !shortUUID.MatchString(uuid) {
		return "", os.ErrInvalid
	}
	dev, err := deviceForUUID(uuid)
	if err != nil {
		return "", err
	}
	sys, err := filepath.EvalSymlinks(fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(dev), unix.Minor(dev)))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(sys + "/partition"); err == nil {
		sys = filepath.Dir(sys)
	}
	name := filepath.Base(sys)
	if !diskPattern.MatchString(name) {
		return "", os.ErrInvalid
	}
	var st unix.Stat_t
	if unix.Stat("/dev/"+name, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFBLK ||
		readText(sys+"/dev") != fmt.Sprintf("%d:%d", unix.Major(uint64(st.Rdev)), unix.Minor(uint64(st.Rdev))) {
		return "", os.ErrInvalid
	}
	return "/dev/" + name, nil
}

func parseSMART(b []byte, exit int) smartReport {
	var raw struct {
		Status struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temp struct {
			Current *int `json:"current"`
		} `json:"temperature"`
		Power struct {
			Hours *int64 `json:"hours"`
		} `json:"power_on_time"`
		ATA struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value *int64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
	}
	if exit == 3 {
		return smartReport{Status: "sleep"}
	}
	if strings.Contains(strings.ToLower(string(b)), "permission denied") || strings.Contains(strings.ToLower(string(b)), "operation not permitted") {
		return smartReport{Status: "permission"}
	}
	if json.Unmarshal(b, &raw) != nil {
		return smartReport{Status: "unavailable"}
	}
	out := smartReport{Status: "unknown", Temperature: raw.Temp.Current, Hours: raw.Power.Hours}
	for _, attr := range raw.ATA.Table {
		switch attr.ID {
		case 5:
			out.Reallocated = attr.Raw.Value
		case 197:
			out.Pending = attr.Raw.Value
		}
	}
	switch {
	case exit&8 != 0 || (raw.Status.Passed != nil && !*raw.Status.Passed):
		out.Status = "failed"
	case exit&0xf0 != 0 || (out.Pending != nil && *out.Pending > 0) || (out.Reallocated != nil && *out.Reallocated > 0):
		out.Status = "warning"
	case raw.Status.Passed != nil && exit == 0:
		out.Status = "passed"
	case out.Temperature == nil && out.Hours == nil && out.Pending == nil && out.Reallocated == nil:
		out.Status = "unsupported"
	}
	return out
}

func probeSMART(ctx context.Context, device string) smartReport {
	tool := "/usr/sbin/smartctl"
	if _, err := os.Stat(tool); err != nil {
		tool = "/usr/bin/smartctl"
		if _, err = os.Stat(tool); err != nil {
			return smartReport{Status: "missing"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, "-j", "-n", "standby,3", "-H", "-A", device)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out := boundedOutput{limit: 256 << 10}
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return smartReport{Status: "timeout"}
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return smartReport{Status: "unavailable"}
	}
	return parseSMART(out.Bytes(), cmd.ProcessState.ExitCode())
}

func snapshotPath(uuid string) string { return "/run/liteplay-smart-" + uuid + ".json" }

func readSmart(ctx context.Context, root *os.Root, uuid string) smartReport {
	if uuid == "" {
		return smartReport{Status: "uuid"}
	}
	device, err := physicalDisk(uuid)
	if err != nil {
		return smartReport{Status: "unsupported"}
	}
	report := probeSMART(ctx, device)
	if current, err := physicalDisk(uuid); err != nil || current != device || !(&volumeGuard{expected: uuid}).accept(root) {
		return smartReport{Status: "offline"}
	}
	if report.Status == "permission" || report.Status == "unavailable" || report.Status == "unsupported" {
		name := snapshotPath(uuid)
		if st, err := os.Lstat(name); err == nil && st.Mode().IsRegular() && st.Size() < 2048 && st.Sys().(*syscall.Stat_t).Uid == 0 && st.Mode().Perm()&0022 == 0 {
			var cached smartReport
			b, err := os.ReadFile(name)
			if err == nil && json.Unmarshal(b, &cached) == nil {
				age := time.Since(time.UnixMilli(cached.Snapshot))
				if age >= 0 && age < time.Hour {
					return cached
				}
			}
		}
	}
	return report
}

// 独立的一次性本机命令。只输出数值和状态，不保存 smartctl 原始信息。
func smartSnapshot(uuid string) error {
	if os.Geteuid() != 0 {
		return errors.New("快照需要本机管理员权限，请勿以 root 启动网页服务")
	}
	device, err := physicalDisk(uuid)
	if err != nil {
		return errors.New("未找到指定 UUID 对应的支持设备")
	}
	report := probeSMART(context.Background(), device)
	if current, err := physicalDisk(uuid); err != nil || current != device {
		return errors.New("设备已经变更")
	}
	switch report.Status {
	case "passed", "failed", "warning", "unknown":
	default:
		return fmt.Errorf("未生成 SMART 快照 (%s)", report.Status)
	}
	report.Snapshot = time.Now().UnixMilli()
	failure := errors.New("无法保存 SMART 快照")
	f, err := os.CreateTemp("/run", ".liteplay-smart-")
	if err != nil {
		return failure
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(report)
	if f.Close() != nil || err != nil || os.Chmod(f.Name(), 0644) != nil || os.Rename(f.Name(), snapshotPath(uuid)) != nil {
		return failure
	}
	fmt.Println("已保存 SMART 摘要，一小时内可在管理页读取")
	return nil
}

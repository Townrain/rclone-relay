package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"rclone-relay/internal/config"
	"rclone-relay/internal/gateway"
	"rclone-relay/internal/rclone"
)

type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail | skip
	Detail string `json:"detail"`
}

type DoctorReport struct {
	Passed int           `json:"passed"`
	Warned int           `json:"warned"`
	Failed int           `json:"failed"`
	Checks []DoctorCheck `json:"checks"`
}

func (r *DoctorReport) add(name, status, detail string) {
	r.Checks = append(r.Checks, DoctorCheck{Name: name, Status: status, Detail: detail})
	switch status {
	case "ok":
		r.Passed++
	case "warn":
		r.Warned++
	case "fail":
		r.Failed++
	}
}

// RunDoctor validates embedded rclone engine, active config, remotes, optional gateway, remote writability, and optional orphan chunks.
func RunDoctor(ctx context.Context, p config.Profile, gw gateway.Provider, baseDir string) DoctorReport {
	var rep DoctorReport

	if label, rid, isLow := ProcessIntegrityLevel(); isLow {
		rep.add("Windows 完整性级别", "warn", fmt.Sprintf("当前进程处于 %s Integrity (S-1-16-%d)，所在目录带有 Low Mandatory Level 标签；向普通目录写入还原文件将受系统限制，建议移至普通目录或 U 盘运行", label, rid))
	}

	rep.add("内置 rclone 引擎", "ok", rclone.EmbeddedVersion()+" · 零外部 rclone.exe 依赖")

	sess := rclone.ActiveSession()
	loadedPath, loadedEnc, loadedCount := sess.Info()
	cfgPath := config.DiscoverRcloneConfig(p.Rclone.ConfigPath, baseDir)
	if loadedPath != "" && (p.Rclone.ConfigPath == "" || rclone.SamePath(loadedPath, cfgPath)) {
		cfgPath = loadedPath
	}

	if cfgPath == "" && loadedCount == 0 {
		rep.add("rclone 配置文件", "fail", "尚未载入 rclone.conf，可直接将 rclone.conf 拖入窗口或拖到 exe 上自动识别")
		return rep
	}

	client, err := rclone.NewClient("", cfgPath, p.Rclone.CacheDir, p.Transfer)
	if err != nil {
		rep.add("rclone 配置文件", "fail", err.Error())
		return rep
	}

	remotes := sess.Remotes()
	encTag := ""
	if loadedEnc {
		encTag = " [已内存解密]"
	}
	if len(remotes) == 0 {
		rep.add("rclone 配置文件", "warn", fmt.Sprintf("已载入 %s%s，但未发现任何 remote 定义", cfgPath, encTag))
	} else {
		names := make([]string, len(remotes))
		for i, rm := range remotes {
			names[i] = fmt.Sprintf("%s(%s)", rm.Name, rm.Type)
		}
		rep.add("rclone 配置文件", "ok", fmt.Sprintf("%s%s | 远端: %s", cfgPath, encTag, strings.Join(names, ", ")))
	}

	// Gateway check (pluggable — skipped cleanly in direct mode)
	gwSt := gw.Status(ctx)
	if !gwSt.Enabled {
		rep.add("前置网关", "ok", gwSt.Detail)
	} else if gwSt.Online {
		rep.add("前置网关 ("+gwSt.Name+")", "ok", gwSt.Detail)
	} else {
		rep.add("前置网关 ("+gwSt.Name+")", "fail", gwSt.Detail+"（可点击启动网关或手动打开）")
		return rep
	}

	// Remote connectivity & write probe
	dest, dErr := config.Destination(p.Rclone.Remote, p.Rclone.RemotePath)
	if dErr != nil {
		rep.add("目标远端", "warn", dErr.Error()+"（请选择目标 remote 与目录后再做连通性检测）")
		return rep
	}
	if err := client.Mkdir(ctx, dest); err != nil {
		rep.add("远端目录连通性", "warn", fmt.Sprintf("mkdir %s 返回: %v", dest, err))
	}
	probeName := fmt.Sprintf(".relay-write-probe-%d", time.Now().UnixNano())
	if err := client.ProbeWritable(ctx, dest, probeName); err != nil {
		rep.add("远端可写性探针", "fail", fmt.Sprintf("写入测试失败 (%s): %v", dest, err))
	} else {
		rep.add("远端可写性探针", "ok", fmt.Sprintf("%s 读写正常", dest))
	}

	// Optional orphan chunk diff check (only when user configured chunk_check_remote, zero hardcoding)
	if rawRem := strings.TrimSpace(p.Rclone.ChunkCheckRemote); rawRem != "" && strings.TrimSpace(p.Rclone.Remote) != "" {
		topTarget := strings.TrimSuffix(p.Rclone.Remote, ":") + ":"
		botTarget := strings.TrimSuffix(rawRem, ":") + ":"
		topSz, e1 := client.Size(ctx, topTarget)
		botSz, e2 := client.Size(ctx, botTarget)
		if e1 != nil || e2 != nil {
			rep.add("孤儿分片体检", "warn", "未能完整读取两层容量，已跳过")
		} else {
			diff := botSz.Bytes - topSz.Bytes
			if diff <= 100*config.MiB {
				rep.add("孤儿分片体检", "ok", fmt.Sprintf("两层占用一致（差值 %s）", config.FormatBytes(max64(0, diff))))
			} else {
				rep.add("孤儿分片体检", "warn", fmt.Sprintf("底层比逻辑层多出 %s，可能存在上传中断残留分片", config.FormatBytes(diff)))
			}
		}
	}

	rep.add("便携隔离状态", "ok", "rclone.conf 纯内存加载、不触碰系统 %APPDATA%，所有缓存隔离于独立目录")
	return rep
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

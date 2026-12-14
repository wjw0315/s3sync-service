//
// s3sync-service - Realtime S3 synchronisation tool
// Copyright (c) 2020  Yevgeniy Valeyev
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.
//

package service

import (
	"time"
)

// BackupConfig 配置 restic 快照备份通路（PRD: GitHub issue #9）。
// 备份仓库与同步镜像物理隔离（独立桶）；密码与对象存储凭据仅经
// 环境变量传给 restic 子进程，绝不进 argv（防 ps 与错误日志泄漏）。
// 执行器（BackupManager）由后续切片提供，本结构只承担配置面。
type BackupConfig struct {
	Enabled       bool            `yaml:"enabled"`
	RepoBucket    string          `yaml:"repo_bucket"`   // restic 仓库所在桶，须独立于同步桶
	RepoEndpoint  string          `yaml:"repo_endpoint"` // 对象存储端点（如 OSS https://oss-cn-xx.aliyuncs.com）
	RepoPrefix    string          `yaml:"repo_prefix"`   // 仓库在桶内前缀，默认根
	Password      string          `yaml:"password"`      // restic 仓库密码，仅走环境变量
	Interval      time.Duration   `yaml:"interval"`      // 备份轮周期，默认 24h
	Offset        time.Duration   `yaml:"offset"`        // 调度错峰偏移（复用 nextSlot 绝对网格）
	Retention     RetentionConfig `yaml:"retention"`
	PruneInterval time.Duration   `yaml:"prune_interval"` // prune 周期，默认 168h
	CheckInterval time.Duration   `yaml:"check_interval"` // check 周期，默认 168h
	ResticPath    string          `yaml:"restic_path"`    // restic 二进制，PATH 名或绝对路径，默认 restic
}

// RetentionConfig restic forget 保留策略（--keep-* 系列）。
// 零值字段不传对应 --keep 参数，全零 = 不做 forget 清理。
type RetentionConfig struct {
	KeepDaily   int `yaml:"keep_daily"`
	KeepWeekly  int `yaml:"keep_weekly"`
	KeepMonthly int `yaml:"keep_monthly"`
}

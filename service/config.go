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
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	yaml "gopkg.in/yaml.v3"
)

// Config structure - contains lst of Site options
type Config struct {
	AccessKey         string               `yaml:"access_key"`
	SecretAccessKey   string               `yaml:"secret_access_key"`
	AwsRegion         string               `yaml:"aws_region"`
	LogLevel          string               `yaml:"loglevel"`
	UploadQueueBuffer int                  `yaml:"upload_queue_buffer"`
	UploadWorkers     int                  `yaml:"upload_workers"`
	ChecksumWorkers   int                  `yaml:"checksum_workers"`
	WatchInterval     time.Duration        `yaml:"watch_interval"`
	S3OpsRetries      int                  `yaml:"s3_ops_retries"`
	MemoryWatchdog    MemoryWatchdogConfig `yaml:"memory_watchdog" faker:"-"`
	Sites             []Site               `yaml:",flow"`
}

func (cfg *Config) setDefaults() {
	cfg.MemoryWatchdog.setDefaults()

	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}

	if cfg.UploadWorkers == 0 {
		cfg.UploadWorkers = 10
	}

	if cfg.ChecksumWorkers == 0 {
		// If in k8s then run 2 workers
		// otherwise run 2 workers per core
		if inK8s {
			cfg.ChecksumWorkers = 2
		} else {
			cfg.ChecksumWorkers = runtime.NumCPU() * 2
		}
	}

	if cfg.WatchInterval == 0 {
		cfg.WatchInterval = time.Millisecond * 1000
	}

	if cfg.S3OpsRetries == 0 {
		cfg.S3OpsRetries = 5
	}

	// 站点级默认值与 sync_mode 推导在此归一写回原切片（OWN-5 部署实测修正）：
	// 此前只在 syncSites goroutine 的局部拷贝上归一，全局 config.Sites 的
	// SyncMode 保持 yaml 原值——存量配置（未显式写 sync_mode）下 /info 的
	// PUSH 判定与 /api/sites 的 SYNCMODE 均落空。归一幂等，启动/reload
	// 后续的 site.setDefaults 调用变冗余但无害
	for i := range cfg.Sites {
		(&cfg.Sites[i]).setDefaults(cfg)
	}
}

// DeppCopy the config data
func (cfg *Config) DeepCopy() *Config {
	copy := &Config{
		AccessKey:         cfg.AccessKey,
		SecretAccessKey:   cfg.SecretAccessKey,
		AwsRegion:         cfg.AwsRegion,
		LogLevel:          cfg.LogLevel,
		UploadQueueBuffer: cfg.UploadQueueBuffer,
		UploadWorkers:     cfg.UploadWorkers,
		ChecksumWorkers:   cfg.ChecksumWorkers,
		WatchInterval:     cfg.WatchInterval,
		S3OpsRetries:      cfg.S3OpsRetries,
		MemoryWatchdog:    cfg.MemoryWatchdog,
	}

	for _, site := range cfg.Sites {
		siteCopy := &Site{
			Name:            site.Name,
			LocalPath:       site.LocalPath,
			Bucket:          site.Bucket,
			Endpoint:        site.Endpoint,
			BucketPath:      site.BucketPath,
			BucketRegion:    site.BucketRegion,
			StorageClass:    site.StorageClass,
			AccessKey:       site.AccessKey,
			SecretAccessKey: site.SecretAccessKey,
			RetireDeleted:   site.RetireDeleted,
			WatchInterval:   site.WatchInterval,
			S3OpsRetries:    site.S3OpsRetries,
			SyncMode:        site.SyncMode,
			Pull:            site.Pull,
			Backup:          site.Backup,
			// watchdog 运行态不复制：reload 后观察历史重新开始
			MemoryWatchdog: site.MemoryWatchdog,
			client:         site.client,
		}
		siteCopy.Exclusions = append(siteCopy.Exclusions, site.Exclusions...)
		siteCopy.Inclusions = append(siteCopy.Inclusions, site.Inclusions...)
		siteCopy.Pull.FilterRules = append(siteCopy.Pull.FilterRules, site.Pull.FilterRules...)

		copy.Sites = append(copy.Sites, *siteCopy)
	}

	return copy
}

func (site *Site) setDefaults(cfg *Config) {
	// Remove leading slash from the BucketPath
	site.BucketPath = strings.TrimPrefix(site.BucketPath, "/")
	// Set site name
	if site.Name == "" {
		site.Name = site.Bucket + "/" + site.BucketPath
		site.Name = strings.TrimSuffix(site.Name, "/")
	}
	// Set site AccessKey
	if site.AccessKey == "" {
		site.AccessKey = cfg.AccessKey
	}
	// Set site SecretAccessKey
	if site.SecretAccessKey == "" {
		site.SecretAccessKey = cfg.SecretAccessKey
	}
	// Set site BucketRegion
	if site.BucketRegion == "" {
		site.BucketRegion = cfg.AwsRegion
	}
	// Set default value for StorageClass
	if site.StorageClass == "" {
		site.StorageClass = "STANDARD"
	}
	// Set site WatchInterval
	if site.WatchInterval == 0 {
		site.WatchInterval = cfg.WatchInterval
	}
	// Set site S3OpsRetries
	if site.S3OpsRetries == 0 {
		site.S3OpsRetries = cfg.S3OpsRetries
	}
	// Set site S3OpsRetries
	if len(site.Inclusions) == 0 {
		site.Inclusions = []string{".*"}
	}
	// 反向通路默认值（ADR-0005：30m 间隔、50% 删除护栏、workdir 在家目录状态区）
	if site.Pull.Interval <= 0 {
		site.Pull.Interval = 30 * time.Minute
	}
	if site.Pull.MaxDeletePct <= 0 {
		site.Pull.MaxDeletePct = 50
	}
	// rclone 对 >100 直接报错（bisync 的 max-delete 是百分比），
	// 会让每一轮都失败且永远不同步——这里钳回保护性默认值并告警
	if site.Pull.MaxDeletePct > 100 {
		logger.Warningf("site %s: pull.max_delete_pct=%d 超出 0~100，已按 50 处理（rclone 语义为百分比）", site.Name, site.Pull.MaxDeletePct)
		site.Pull.MaxDeletePct = 50
	}
	// use_server_mod_time 三态归一：未配置(nil)默认激进档（2026-12-12 owner
	// 拍板反转 ADR-0005 保守结论：信 listing 的 LastModified 省每对象 1 次
	// HEAD，~100 倍成本差）。显式 false 不覆盖——保守档让带 mtime 元数据的
	// 对象（本服务上传的）按真实修改时间裁决，规避「上传时刻 > 本地真实
	// 修改时刻」类误判；异构上传无元数据，两档同回落（审查修正）。
	if site.Pull.UseServerModTime == nil {
		v := true
		site.Pull.UseServerModTime = &v
	}
	if site.Pull.Enabled && (site.LocalPath == "" || !filepath.IsAbs(site.LocalPath)) {
		logger.Errorf("site %s: pull.enabled 要求 local_path 为绝对路径，反向通路将每轮失败（当前 %q）", site.Name, site.LocalPath)
	}
	if site.Pull.Workdir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			safeName := strings.ReplaceAll(strings.ReplaceAll(site.Name, "/", "_"), ":", "_")
			site.Pull.Workdir = filepath.Join(home, ".local", "state", "s3sync-service", "bisync", safeName)
		}
	}
	// 备份通路默认值与必填校验（issue #9）：enabled 才归一，缺必填项 fail fast，
	// 不等首轮备份才失败
	if site.Backup.Enabled {
		if site.Backup.Interval <= 0 {
			site.Backup.Interval = 24 * time.Hour
		}
		if site.Backup.PruneInterval <= 0 {
			site.Backup.PruneInterval = 168 * time.Hour
		}
		if site.Backup.CheckInterval <= 0 {
			site.Backup.CheckInterval = 168 * time.Hour
		}
		if site.Backup.ResticPath == "" {
			site.Backup.ResticPath = "restic"
		}
		if site.Backup.RepoBucket == "" || site.Backup.RepoEndpoint == "" || site.Backup.Password == "" {
			configProcessError(fmt.Errorf("site %s: backup.enabled 要求 repo_bucket/repo_endpoint/password 全部配置", site.Name))
		}
		if site.LocalPath == "" || !filepath.IsAbs(site.LocalPath) {
			configProcessError(fmt.Errorf("site %s: backup.enabled 要求 local_path 为绝对路径（当前 %q）", site.Name, site.LocalPath))
		}
	}
	// 站点能力选择（issue #9）：sync_mode 未配置按 pull.enabled 推导（true→bisync、
	// false→push），老配置零迁移；显式 sync_mode 优先，与 pull.enabled 冲突时以显式
	// 字段为准并告警，归一结果写回 Pull.Enabled 供现有调度逻辑直接消费
	switch site.SyncMode {
	case "", "push", "bisync", "none":
	default:
		configProcessError(fmt.Errorf("site %s: sync_mode %q 无效，合法值 none|push|bisync", site.Name, site.SyncMode))
	}
	if site.SyncMode == "" {
		if site.Pull.Enabled {
			site.SyncMode = "bisync"
		} else {
			site.SyncMode = "push"
		}
	} else if site.SyncMode == "bisync" && !site.Pull.Enabled {
		logger.Warningf("site %s: sync_mode=bisync 与 pull.enabled=false 冲突，以显式 sync_mode 为准", site.Name)
		site.Pull.Enabled = true
	} else if site.SyncMode != "bisync" && site.Pull.Enabled {
		logger.Warningf("site %s: sync_mode=%s 与 pull.enabled=true 冲突，以显式 sync_mode 为准", site.Name, site.SyncMode)
		site.Pull.Enabled = false
	}
	if site.SyncMode == "none" && !site.Backup.Enabled {
		logger.Warningf("site %s: sync_mode=none 且未开启备份，站点无任何能力", site.Name)
	}
}

func configProcessError(err error) {
	logger.Error(err)
	osExit(2)
}

func getConfig() (bool, *Config) {
	var (
		emptyConfig *Config
		empty       = true
	)

	if inK8s && configmap != "" {
		cfg := k8sGetCm(clientset, configmap)
		config = readConfigString(cfg)
	} else {
		config = readConfigFile(configpath)
	}

	if config != emptyConfig {
		empty = false
	}

	return empty, config
}

func readConfigFile(configpath string) *Config {
	f, err := os.Open(configpath)
	defer secureFileClose(f)
	if err != nil {
		configProcessError(err)
	}

	decoder := yaml.NewDecoder(f)
	err = decoder.Decode(&config)
	if err != nil {
		configProcessError(err)
	} else {
		config.setDefaults()
	}

	return config
}

func readConfigString(cfgData string) *Config {
	err := yaml.Unmarshal([]byte(cfgData), &config)

	if err != nil {
		configProcessError(err)
	} else {
		config.setDefaults()
	}

	return config
}

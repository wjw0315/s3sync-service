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
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// 手动触发通路（OWN-5）：push/pull/backup 各站点单轮互斥。
// 互斥用 CAS guard（busy 标志），与 /info 的 Running 展示字段无关：
// Running 只是状态展示，check-then-set 不构成互斥。手动轮与定时轮
// 共用同一张 guard 表——先到者跑，后到者让路（手动给 409，定时记
// 日志跳过本槽），保证同一站点同一通路任一时刻至多一轮在跑。

// runGuard 是单轮互斥标志：tryAcquire 成功即拥有本轮，结束必须 release。
type runGuard struct {
	busy atomic.Bool
}

func (g *runGuard) tryAcquire() bool {
	return !g.busy.Swap(true)
}

func (g *runGuard) release() {
	g.busy.Store(false)
}

var (
	pullGuards   sync.Map // site.Name -> *runGuard
	backupGuards sync.Map // site.Name -> *runGuard
	pushGuards   sync.Map // site.Name -> *runGuard
	pushTriggers sync.Map // site.Name -> func() error；syncSites 注册，reload 时按旧配置清理
)

func guardFor(m *sync.Map, name string) *runGuard {
	if v, ok := m.Load(name); ok {
		return v.(*runGuard)
	}
	v, _ := m.LoadOrStore(name, &runGuard{})
	return v.(*runGuard)
}

// 手动轮执行函数：变量而非直调，测试可替换注入，不真跑 rclone/restic。
var (
	manualPullRun   = func(site *Site, ctx context.Context) error { return site.runBisync(ctx) }
	manualBackupRun = func(site *Site, ctx context.Context) (string, error) { return site.runBackupCycle(ctx) }
)

// triggerTimeout 手动轮预算，与定时轮同口径：interval-1m，不足则 5m。
func triggerTimeout(interval time.Duration) time.Duration {
	timeout := interval - time.Minute
	if timeout < 5*time.Minute {
		timeout = 5 * time.Minute
	}
	return timeout
}

// PushStatus 暴露手动推送轮状态（实时上传本身事件驱动，不计轮）
type PushStatus struct {
	sync.Mutex
	Running      bool
	LastRun      string
	LastDuration string
	LastError    string
}

// PushStatusSnapshot 是持锁拷贝出的只读快照
type PushStatusSnapshot struct {
	Running      bool
	LastRun      string
	LastDuration string
	LastError    string
}

func (s *PushStatus) snapshot() PushStatusSnapshot {
	s.Lock()
	defer s.Unlock()
	return PushStatusSnapshot{
		Running:      s.Running,
		LastRun:      s.LastRun,
		LastDuration: s.LastDuration,
		LastError:    s.LastError,
	}
}

var pushStatuses sync.Map // site.Name -> *PushStatus

func GetPushStatus(siteName string) *PushStatus {
	if v, ok := pushStatuses.Load(siteName); ok {
		return v.(*PushStatus)
	}
	v, _ := pushStatuses.LoadOrStore(siteName, &PushStatus{})
	return v.(*PushStatus)
}

// RegisterPushTrigger 注册「手动推送一轮扫描上传」闭包，syncSites 启动站点时调用；
// 闭包捕获站点拷贝与启动期通道（reload 不换通道），reload 后旧注册由 ClearPushTriggers 清理。
func RegisterPushTrigger(name string, fn func() error) {
	pushTriggers.Store(name, fn)
}

// ClearPushTriggers 按旧配置清理注册表（stopWorkers 调用）
func ClearPushTriggers(cfg *Config) {
	for _, site := range cfg.Sites {
		pushTriggers.Delete(site.Name)
	}
}

// TryStartManualPush 手动触发一轮扫描上传。返回 false 表示推送轮已在跑（409）。
func TryStartManualPush(site *Site) bool {
	g := guardFor(&pushGuards, site.Name)
	if !g.tryAcquire() {
		return false
	}
	fn, ok := pushTriggers.Load(site.Name)
	if !ok {
		g.release()
		return false
	}
	go func() {
		defer g.release()
		status := GetPushStatus(site.Name)
		started := time.Now()
		status.Lock()
		status.Running = true
		status.LastRun = started.Format(time.RFC3339)
		status.Unlock()
		err := fn.(func() error)()
		status.Lock()
		status.Running = false
		status.LastDuration = time.Since(started).Round(time.Second).String()
		if err != nil {
			status.LastError = err.Error()
			logger.Errorf("site %s: 手动推送轮失败: %v", site.Name, err)
		} else {
			status.LastError = ""
			logger.Infof("site %s: 手动推送轮完成, 耗时 %s", site.Name, status.LastDuration)
		}
		status.Unlock()
	}()
	return true
}

// TryStartManualPull 手动触发一轮双向调和。返回 false 表示已有调和轮在跑（409，含定时轮）。
func TryStartManualPull(site *Site) bool {
	g := guardFor(&pullGuards, site.Name)
	if !g.tryAcquire() {
		return false
	}
	go func() {
		defer g.release()
		status := GetPullStatus(site.Name)
		ctx, cancel := context.WithTimeout(context.Background(), triggerTimeout(site.Pull.Interval))
		defer cancel()
		started := time.Now()
		status.Lock()
		status.Running = true
		status.LastRun = started.Format(time.RFC3339)
		status.Unlock()
		err := manualPullRun(site, ctx)
		status.Lock()
		status.Running = false
		status.LastDuration = time.Since(started).Round(time.Second).String()
		if err != nil {
			status.LastError = err.Error()
			logger.Errorf("site %s: 手动调和轮失败: %v", site.Name, err)
		} else {
			status.LastError = ""
			logger.Infof("site %s: 手动调和轮完成, 耗时 %s", site.Name, status.LastDuration)
		}
		status.Unlock()
	}()
	return true
}

// TryStartManualBackup 手动触发一轮备份（快照 + 按保留策略清理）。
// 返回 false 表示已有备份轮在跑（409，含定时轮）。
func TryStartManualBackup(site *Site) bool {
	g := guardFor(&backupGuards, site.Name)
	if !g.tryAcquire() {
		return false
	}
	go func() {
		defer g.release()
		status := GetBackupStatus(site.Name)
		ctx, cancel := context.WithTimeout(context.Background(), triggerTimeout(site.Backup.Interval))
		defer cancel()
		started := time.Now()
		status.Lock()
		status.Running = true
		status.LastRun = started.Format(time.RFC3339)
		status.Unlock()
		sid, err := manualBackupRun(site, ctx)
		status.Lock()
		status.Running = false
		status.LastDuration = time.Since(started).Round(time.Second).String()
		if err != nil {
			status.LastError = err.Error()
			logger.Errorf("site %s: 手动备份轮失败: %v", site.Name, err)
		} else {
			status.LastError = ""
			status.LastSnapshotID = sid
			status.LastSuccess = started.Format(time.RFC3339)
			site.markBackupSuccess()
			logger.Infof("site %s: 手动备份轮完成 snapshot=%s, 耗时 %s", site.Name, sid, status.LastDuration)
		}
		status.Unlock()
	}()
	return true
}

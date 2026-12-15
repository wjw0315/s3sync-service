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
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// 启动矩阵表驱动（issue #9 PRD 决策 3）：sync_mode × backup → 四通路布尔。
// 纯函数测试，零 goroutine 参与。
func TestEffectiveCapabilities(t *testing.T) {
	tests := []struct {
		name       string
		cfgData    string
		wantWatch  bool
		wantWalk   bool
		wantPull   bool
		wantBackup bool
	}{
		{"push", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
`, true, true, false, false},
		{"push+backup 叠加", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  backup:
    enabled: true
    repo_bucket: repo-bucket
    repo_endpoint: https://oss.example.com
    password: pw
`, true, true, false, true},
		{"bisync（pull.enabled 推导）", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  pull:
    enabled: true
`, true, true, true, false},
		{"none", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: none
`, false, false, false, false},
		{"none+backup 纯备份站点", `
sites:
- local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: none
  backup:
    enabled: true
    repo_bucket: repo-bucket
    repo_endpoint: https://oss.example.com
    password: pw
`, false, false, false, true},
	}
	for _, tt := range tests {
		config := readConfigString(tt.cfgData)
		site := &config.Sites[0]
		site.setDefaults(config)
		caps := effectiveCapabilities(*site)
		if caps.watch != tt.wantWatch || caps.initialWalk != tt.wantWalk ||
			caps.pull != tt.wantPull || caps.backup != tt.wantBackup {
			t.Errorf("%s: got %+v, want watch=%v walk=%v pull=%v backup=%v",
				tt.name, caps, tt.wantWatch, tt.wantWalk, tt.wantPull, tt.wantBackup)
		}
	}
}

// none 站点没有 watcher 消费 siteStopperChan，syncSites 必须起收尾
// goroutine 顶替，否则 stopWorkers 发停止信号时 SIGTERM 关机挂死。
func TestSyncSitesNoneModeShutdown(t *testing.T) {
	config := readConfigString(`
sites:
- name: none-site
  local_path: /some/local/path
  bucket: test-s3sync-service
  sync_mode: none
`)
	siteStopperChan := make(chan bool)
	// none 模式不触网：S3 session / initial walk / pull 调度全部跳过，
	// nil channel 不会被发送
	syncSites(config, nil, nil, siteStopperChan)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	siteStopperChan <- true

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("none 站点未消费停止信号，shutdown 挂死")
	}
}

func TestIsInK8s(t *testing.T) {
	var (
		err   error
		tests = []struct {
			name string
			want bool
		}{
			{"inK8s", true},
			{"notInK8s", false},
		}
	)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			switch tt.name {
			case "inK8s":
				err = os.Setenv("KUBERNETES_SERVICE_HOST", "127.0.0.1")
				if err != nil {
					t.Fatal(err)
				}
			case "notInK8s":
				err = os.Unsetenv("KUBERNETES_SERVICE_HOST")
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := isInK8s(); got != tt.want {
				t.Errorf("isInK8s() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCmValidate(t *testing.T) {
	tests := []struct {
		cm     string
		result bool
	}{
		{"configmap-name", false},
		{"namespace/configmap-name", true},
	}
	for _, tt := range tests {
		t.Run(tt.cm, func(t *testing.T) {
			if err := cmValidate(tt.cm); errors.Is(err, nil) != tt.result {
				fmt.Print(errors.Is(err, nil))
				t.Errorf("cmValidate unexpectedly failed with %s", err)
			}
		})
	}
}

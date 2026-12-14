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
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bxcodec/faker/v3"
)

func TestInfoHandler(t *testing.T) {
	// generate fake config
	err := faker.FakeData(&config)
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest("GET", "/info", nil)
	if err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(infoHandler)

	handler.ServeHTTP(rr, req)

	if status := rr.Code; status != http.StatusOK {
		t.Error(
			"handler returned wrong status code: got", status,
			"epected", http.StatusOK)
	}

	expected, err := json.Marshal(InfoResponse{
		version,
		startupTime,
		status,
		len(config.Sites),
		config.UploadWorkers,
		config.ChecksumWorkers,
		config.LogLevel,
		nil, // PULL：测试配置未启用反向通路
		nil, // BACKUP：测试配置未启用备份
	})
	if err != nil {
		t.Error(err.Error())
	}

	if rr.Body.String() != string(expected) {
		t.Error(
			"handler returned unexpected body: got", rr.Body.String(),
			"expected", string(expected),
		)
	}
}

func TestReloadHandler(t *testing.T) {
	req, err := http.NewRequest("GET", "/reload", nil)
	if err != nil {
		t.Fatal(err)
	}

	dummyChan := make(chan bool, 1)
	defer close(dummyChan)

	reloadHandler := ReloadHandler{Chan: dummyChan}
	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(reloadHandler.handler)

	handler.ServeHTTP(rr, req)

	if status := rr.Code; status != http.StatusOK {
		t.Error(
			"handler returned wrong status code: got", status,
			"epected", http.StatusOK)
	}

	expected, err := json.Marshal(ReloadResponse{
		version,
		startupTime,
		status,
	})
	if err != nil {
		t.Error(err.Error())
	}

	if rr.Body.String() != string(expected) {
		t.Error(
			"handler returned unexpected body: got", rr.Body.String(),
			"expected", string(expected),
		)
	}
}

// freeLocalPort 取一个临时空闲端口：固定 9350 会与本机常驻的
// s3sync-service 实例（LaunchAgent）抢端口，绑定失败走 logger.Fatal 直接杀死测试进程
func freeLocalPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestPrometheusExporter(t *testing.T) {
	port := freeLocalPort(t)
	go prometheusExporter(port, "/metrics")

	// 就绪即测：轮询代替固定 sleep
	var resp *http.Response
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", port))
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Error(
			"server returned unexpected status: got", resp.Status,
			"expected 200",
		)
	}
}

func TestHttpServerr(t *testing.T) {
	tstReloaderChan := make(chan bool)
	port := freeLocalPort(t)

	go httpServer(port, tstReloaderChan)

	// 就绪即测：轮询代替固定 sleep
	var resp *http.Response
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/info", port))
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Error(
			"server returned unexpected status: got", resp.Status,
			"expected 200",
		)
	}
}

// /info 暴露备份通路状态（issue #9 切片④）：Backup.Enabled 站点进 BACKUP 块
func TestInfoHandlerBackupBlock(t *testing.T) {
	origSites := config.Sites
	t.Cleanup(func() { config.Sites = origSites })

	site := newBackupTestSite("restic")
	site.Backup.Enabled = true
	config.Sites = []Site{*site}

	status := GetBackupStatus(site.Name)
	backupStatuses.Delete(site.Name)
	t.Cleanup(func() { backupStatuses.Delete(site.Name) })
	status = GetBackupStatus(site.Name)
	status.Lock()
	status.LastSnapshotID = "deadbeef1234"
	status.LastError = "boom"
	status.Unlock()

	req, err := http.NewRequest("GET", "/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	http.HandlerFunc(infoHandler).ServeHTTP(rr, req)

	body := rr.Body.String()
	for _, want := range []string{"BACKUP", "backup-site", "deadbeef1234", "boom", "last_snapshot_id"} {
		if !strings.Contains(body, want) {
			t.Errorf("/info 响应缺少 %s: %s", want, body)
		}
	}
}

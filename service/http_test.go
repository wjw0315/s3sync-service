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
	"io"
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
		nil, // PUSH：测试配置未启用实时上传通路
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

func TestPprofHandler(t *testing.T) {
	ts := httptest.NewServer(pprofHandler())
	defer ts.Close()

	for _, path := range []string{"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/cmdline", "/debug/pprof/symbol"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err.Error())
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("pprof mux %s: got %d, want 200", path, resp.StatusCode)
		}
	}

	// 安全属性（端到端）：net/http/pprof 的 init 会把 handler 注册进
	// DefaultServeMux，曾因此随 http-port/metrics-port 的全接口监听漏到公网。
	// 三个 server 必须各用各的 mux，DefaultServeMux 无人监听——
	// 验法：对 httpServer 实际监听的端口请求 /debug/pprof 必须 404。
	pprofLeakPort := freeLocalPort(t)
	go httpServer(pprofLeakPort, make(chan bool))
	deadline := time.Now().Add(5 * time.Second)
	var leakResp *http.Response
	var err error
	for time.Now().Before(deadline) {
		leakResp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/debug/pprof/", pprofLeakPort))
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err.Error())
	}
	leakResp.Body.Close()
	if leakResp.StatusCode != http.StatusNotFound {
		t.Errorf("httpServer must not serve /debug/pprof/: got %d, want 404", leakResp.StatusCode)
	}
}

// TestConsoleHandler 控制台页面（OWN-5 切片②）：
// 根路径返回嵌入 HTML；/api/sites 等路由不受 GET /{$} 模式影响
func TestConsoleHandler(t *testing.T) {
	// config 是包级指针，单独跑本测试时为 nil：填最小配置（一个 push 站点）
	origConfig := config
	config = &Config{Sites: []Site{{Name: "console-test", SyncMode: "push"}}}
	defer func() { config = origConfig }()

	reloadChan := make(chan bool, 1)
	close(reloadChan) // 已关闭：将来若有 handler 误用会立刻暴露，drainer 无需泄漏 goroutine
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handlerWrapper(infoHandler))
	mux.HandleFunc("/info", handlerWrapper(infoHandler))
	mux.HandleFunc("GET /{$}", handlerWrapper(consoleHandler))
	mux.HandleFunc("GET /api/sites", handlerWrapper(sitesHandler))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / returned %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	bodyStr := string(body)
	for _, marker := range []string{"s3sync 控制台", "/api/sites", "nav-version"} {
		if !strings.Contains(bodyStr, marker) {
			t.Errorf("console page missing marker %q", marker)
		}
	}

	// 路由互不干扰：/api/sites 仍是 JSON 视图
	apiResp, err := http.Get(srv.URL + "/api/sites")
	if err != nil {
		t.Fatal(err)
	}
	defer apiResp.Body.Close()
	if ct := apiResp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("/api/sites Content-Type = %q, want application/json", ct)
	}
	var sites SitesResponse
	if err := json.NewDecoder(apiResp.Body).Decode(&sites); err != nil {
		t.Fatalf("/api/sites body not valid SitesResponse JSON: %v", err)
	}
}

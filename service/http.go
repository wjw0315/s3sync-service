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
	"net/http"
	"strconv"
	"time"

	pprof "net/http/pprof"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// InfoResponse defines info response data
type InfoResponse struct {
	VERSION         string
	STARTUPTIME     time.Time
	STATUS          string
	SITES           int
	UPLOADWORKERS   int
	CHECKSUMWORKERS int
	LOGLEVEL        string
	PUSH            map[string]PushStatusSnapshot
	PULL            map[string]PullStatusSnapshot
	BACKUP          map[string]BackupStatusSnapshot
}

// SiteView 是站点配置的脱敏视图（OWN-5）：只含页面展示字段，
// 绝不含 access_key / secret_access_key / backup.password。
type SiteView struct {
	NAME          string
	SYNCMODE      string
	BUCKET        string
	BUCKETPATH    string
	LOCALPATH     string
	RETIREDELETED bool
	RETENTION     *RetentionConfig
	PUSH          *PushStatusSnapshot
	PULL          *PullStatusSnapshot
	BACKUP        *BackupStatusSnapshot
}

// SitesResponse defines the sanitized sites view response
type SitesResponse struct {
	VERSION string
	SITES   []SiteView
}

// ReloadResponse defines info response data
type ReloadResponse struct {
	VERSION     string
	STARTUPTIME time.Time
	STATUS      string
}

// ReloadHandler defines reload handler
type ReloadHandler struct {
	Chan chan<- bool
}

// Reload handler method
func (rh *ReloadHandler) handler(res http.ResponseWriter, req *http.Request) {
	var err error
	var js []byte

	info := ReloadResponse{
		version,
		startupTime,
		status,
	}

	js, err = json.Marshal(info)
	if err != nil {
		http.Error(res, err.Error(), http.StatusInternalServerError)
	}

	// Check if forced reload requested
	_, force := req.URL.Query()["force"]

	rh.Chan <- force

	res.WriteHeader(http.StatusOK)
	_, err = res.Write(js)
	if err != nil {
		logger.Errorln(err)
	}
}

// HTTP handler wrapper function
func handlerWrapper(fn http.HandlerFunc) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/healthz" {
			logger.Infof("%s - \"%s %s %s\" %s", req.RemoteAddr, req.Method,
				req.URL.Path, req.Proto, strconv.FormatInt(req.ContentLength, 10))
		}

		res.Header().Set("Server", "s3sync-service"+"/"+version)
		res.Header().Set("Content-Type", "application/json")

		fn(res, req)
	}
}

// Prometheus exporter http server
func prometheusExporter(metricsPort int, metricsPath string) {
	logger.Infof("starting prometheus exporter on port %d and path %s", metricsPort, metricsPath)
	// Own mux, not DefaultServeMux: net/http/pprof's init registers its
	// handlers there, and that mux must never be reachable from the network.
	mux := http.NewServeMux()
	mux.Handle(metricsPath, promhttp.Handler())
	logger.Fatalln(http.ListenAndServe(fmt.Sprintf(":%d", metricsPort), mux))
}

// pprofHandler builds the mux used by the pprof server. It deliberately uses
// its own ServeMux instead of http.DefaultServeMux: the http-port and
// metrics-port servers listen on all interfaces via DefaultServeMux, so a
// blanked import of net/http/pprof would expose /debug/pprof there too.
func pprofHandler() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// pprof http server, loopback only
func pprofServer(pprofPort int) {
	logger.Infof("starting pprof server on 127.0.0.1:%d", pprofPort)
	logger.Fatalln(http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", pprofPort), pprofHandler()))
}

// API http server
func httpServer(httpPort int, reloaderChan chan<- bool) {
	logger.Infof("starting http server on port %d", httpPort)
	reloadHandler := ReloadHandler{Chan: reloaderChan}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handlerWrapper(infoHandler))
	mux.HandleFunc("/info", handlerWrapper(infoHandler))
	mux.HandleFunc("/reload", handlerWrapper(reloadHandler.handler))
	mux.HandleFunc("GET /{$}", handlerWrapper(consoleHandler))
	mux.HandleFunc("GET /api/sites", handlerWrapper(sitesHandler))
	mux.HandleFunc("POST /api/sites/{name}/push", handlerWrapper(manualPushHandler))
	mux.HandleFunc("POST /api/sites/{name}/pull", handlerWrapper(manualPullHandler))
	mux.HandleFunc("POST /api/sites/{name}/backup", handlerWrapper(manualBackupHandler))
	logger.Fatalln(http.ListenAndServe(fmt.Sprintf(":%d", httpPort), mux))
}

// Info resource handler
func infoHandler(res http.ResponseWriter, req *http.Request) {
	var err error
	var js []byte

	// 持锁快照后再序列化：调度 goroutine 会并发写这些字段
	pushes := make(map[string]PushStatusSnapshot)
	pulls := make(map[string]PullStatusSnapshot)
	for _, site := range config.Sites {
		if site.SyncMode == "push" || site.SyncMode == "bisync" {
			pushes[site.Name] = GetPushStatus(site.Name).snapshot()
		}
		if site.Pull.Enabled {
			pulls[site.Name] = GetPullStatus(site.Name).snapshot()
		}
	}
	if len(pushes) == 0 {
		pushes = nil
	}
	if len(pulls) == 0 {
		pulls = nil
	}

	// restic 备份通路状态（issue #9 切片④）
	backups := make(map[string]BackupStatusSnapshot)
	for _, site := range config.Sites {
		if site.Backup.Enabled {
			backups[site.Name] = GetBackupStatus(site.Name).snapshot()
		}
	}
	if len(backups) == 0 {
		backups = nil
	}

	info := InfoResponse{
		version,
		startupTime,
		status,
		len(config.Sites),
		config.UploadWorkers,
		config.ChecksumWorkers,
		config.LogLevel,
		pushes,
		pulls,
		backups,
	}

	js, err = json.Marshal(info)
	if err != nil {
		http.Error(res, err.Error(), http.StatusInternalServerError)
	}

	res.WriteHeader(http.StatusOK)
	_, err = res.Write(js)
	if err != nil {
		logger.Errorln(err)
	}
}

// findSite 按名称查站点，返回切片元素指针（reload 换 config 后旧指针随手动轮自然结束）
func findSite(name string) *Site {
	for i := range config.Sites {
		if config.Sites[i].Name == name {
			return &config.Sites[i]
		}
	}
	return nil
}

// sitesHandler 站点脱敏配置视图（OWN-5）：页面展示字段 + 各通路状态，
// 密钥类字段（access_key/secret_access_key/backup.password）永不出现在响应里
func sitesHandler(res http.ResponseWriter, req *http.Request) {
	sites := make([]SiteView, 0, len(config.Sites))
	for i := range config.Sites {
		site := &config.Sites[i]
		view := SiteView{
			NAME:          site.Name,
			SYNCMODE:      site.SyncMode,
			BUCKET:        site.Bucket,
			BUCKETPATH:    site.BucketPath,
			LOCALPATH:     site.LocalPath,
			RETIREDELETED: site.RetireDeleted,
		}
		if site.Backup.Enabled {
			retention := site.Backup.Retention
			view.RETENTION = &retention
			backup := GetBackupStatus(site.Name).snapshot()
			view.BACKUP = &backup
		}
		if site.SyncMode == "push" || site.SyncMode == "bisync" {
			push := GetPushStatus(site.Name).snapshot()
			view.PUSH = &push
		}
		if site.Pull.Enabled {
			pull := GetPullStatus(site.Name).snapshot()
			view.PULL = &pull
		}
		sites = append(sites, view)
	}
	out, err := json.Marshal(SitesResponse{VERSION: version, SITES: sites})
	if err != nil {
		http.Error(res, err.Error(), http.StatusInternalServerError)
		return
	}
	res.WriteHeader(http.StatusOK)
	if _, err := res.Write(out); err != nil {
		logger.Errorln(err)
	}
}

// writeTriggerResult 统一手动触发响应：202 受理 / 409 已有轮在跑
func writeTriggerResult(res http.ResponseWriter, ok bool, conflictMsg string) {
	if !ok {
		out, _ := json.Marshal(map[string]string{"error": conflictMsg})
		res.WriteHeader(http.StatusConflict)
		_, _ = res.Write(out)
		return
	}
	out, _ := json.Marshal(map[string]string{"status": "triggered"})
	res.WriteHeader(http.StatusAccepted)
	if _, err := res.Write(out); err != nil {
		logger.Errorln(err)
	}
}

// requireTriggerHeader CSRF 防护（OWN-5）：触发类 POST 必须带自定义头
// X-Requested-With。跨站 simple request 不能携带自定义头（携带即触发
// CORS preflight，被浏览器拦截），控制台页面同源 fetch 显式带上该头。
// 非浏览器客户端（curl 等）加 -H 同样可用。
func requireTriggerHeader(res http.ResponseWriter, req *http.Request) bool {
	if req.Header.Get("X-Requested-With") == "" {
		http.Error(res, "missing X-Requested-With header", http.StatusForbidden)
		return false
	}
	return true
}

// manualPushHandler 手动触发一轮扫描上传（复用实时上传通路）
func manualPushHandler(res http.ResponseWriter, req *http.Request) {
	if !requireTriggerHeader(res, req) {
		return
	}
	site := findSite(req.PathValue("name"))
	if site == nil || (site.SyncMode != "push" && site.SyncMode != "bisync") {
		http.Error(res, "site not found or push not available", http.StatusNotFound)
		return
	}
	writeTriggerResult(res, TryStartManualPush(site), "推送已在进行中，本次未触发")
}

// manualPullHandler 手动触发一轮双向调和（与定时轮互斥）
func manualPullHandler(res http.ResponseWriter, req *http.Request) {
	if !requireTriggerHeader(res, req) {
		return
	}
	site := findSite(req.PathValue("name"))
	if site == nil || !site.Pull.Enabled {
		http.Error(res, "site not found or pull not available", http.StatusNotFound)
		return
	}
	writeTriggerResult(res, TryStartManualPull(site), "调和已在进行中，本次未触发")
}

// manualBackupHandler 手动触发一轮备份（与定时轮互斥）
func manualBackupHandler(res http.ResponseWriter, req *http.Request) {
	if !requireTriggerHeader(res, req) {
		return
	}
	site := findSite(req.PathValue("name"))
	if site == nil || !site.Backup.Enabled {
		http.Error(res, "site not found or backup not available", http.StatusNotFound)
		return
	}
	writeTriggerResult(res, TryStartManualBackup(site), "备份已在进行中，本次未触发")
}

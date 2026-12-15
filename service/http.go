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
	PULL            map[string]PullStatusSnapshot
	BACKUP          map[string]BackupStatusSnapshot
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
	logger.Fatalln(http.ListenAndServe(fmt.Sprintf(":%d", httpPort), mux))
}

// Info resource handler
func infoHandler(res http.ResponseWriter, req *http.Request) {
	var err error
	var js []byte

	// 持锁快照后再序列化：调度 goroutine 会并发写这些字段
	pulls := make(map[string]PullStatusSnapshot)
	for _, site := range config.Sites {
		if site.Pull.Enabled {
			pulls[site.Name] = GetPullStatus(site.Name).snapshot()
		}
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

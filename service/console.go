//
// s3sync-service - Realtime S3 synchronisation tool
// Copyright (c) 2020  Yevgeniy Valeyev
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License, as published by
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
	_ "embed"
	"net/http"
)

// consoleIndexHTML 是控制台单页（OWN-5 切片②），编译期嵌入，二进制单文件自带页面
//
//go:embed console/index.html
var consoleIndexHTML string

// consoleHandler 控制台页面：GET / 返回嵌入的 HTML。
// handlerWrapper 先设了 application/json，这里覆盖为 text/html
func consoleHandler(res http.ResponseWriter, req *http.Request) {
	res.Header().Set("Content-Type", "text/html; charset=utf-8")
	res.WriteHeader(http.StatusOK)
	if _, err := res.Write([]byte(consoleIndexHTML)); err != nil {
		logger.Errorln(err)
	}
}

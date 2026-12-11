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
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type exclusionsTest struct {
	path       string
	exclusions []string
	inclusions []string
	expected   bool
}

type checksumComparisonTest struct {
	filename string
	checksum string
	site     Site
	expected string
}

func TestIsExcluded(t *testing.T) {
	var exclusionsTestData = []exclusionsTest{
		{"/etc/init.d", []string{"etc", "init.d"}, []string{".*"}, true},
		{"/some/file.txt", []string{".*"}, []string{"txt"}, true},
		{"/some/file.txt", []string{}, []string{".*"}, false},
		{"/var/log/messages", []string{}, []string{".*"}, false},
		{"", []string{"etc"}, []string{".*"}, false},
	}

	for _, testSet := range exclusionsTestData {
		result := IsExcluded(testSet.path, testSet.exclusions, testSet.inclusions)
		if result != testSet.expected {
			t.Error(
				"For path", testSet.path,
				"with exclusions", testSet.exclusions,
				"with inclusions", testSet.inclusions,
				"expected", testSet.expected,
				"got", result,
			)
		}
	}
}

func TestCompareChecksum(t *testing.T) {
	var checksumTestData = []checksumComparisonTest{
		{"../test_data/test.file", "18deb71f004bfe392e9e7b84ea67a7a3", Site{}, ""},
		{"../test_data/test.file", "123", Site{}, "../test_data/test.file"},
		{"../test_data/test.file", "", Site{}, "../test_data/test.file"},
		{"../test_data/nonexistent.file", "123", Site{}, ""},
		{"", "", Site{}, ""},
	}

	for _, testSet := range checksumTestData {
		result := CompareChecksum(testSet.filename, testSet.checksum, &testSet.site)
		if result != testSet.expected {
			t.Error(
				"For file", testSet.filename,
				"with checksum", testSet.checksum,
				"expected", testSet.expected,
				"got", result,
			)
		}
	}
}

// ossMultipartETag 按独立实现计算 OSS 分片上传 ETag：
// 各 5MiB 分片 MD5 → 大写 hex 串拼接 → 整体 MD5 → 大写 hex + "-<parts>"
func ossMultipartETag(t *testing.T, data []byte) string {
	t.Helper()
	partSize := int64(5 * 1024 * 1024)
	var hexConcat strings.Builder
	parts := 0
	for start := int64(0); start < int64(len(data)); start += partSize {
		end := start + partSize
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		sum := md5.Sum(data[start:end])
		hexConcat.WriteString(strings.ToUpper(hex.EncodeToString(sum[:])))
		parts++
	}
	total := md5.Sum([]byte(hexConcat.String()))
	return strings.ToUpper(hex.EncodeToString(total[:])) + "-" + strconv.Itoa(parts)
}

func writeTempFile(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "testdata.bin")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// 钉死补丁后的分片 ETag 数学：>16MiB 文件按 OSS 大写 hex 拼接规则匹配
func TestCompareChecksumMultipartOSSETag(t *testing.T) {
	data := make([]byte, 17*1024*1024+123)
	for i := range data {
		data[i] = byte(i * 31)
	}
	file := writeTempFile(t, data)
	expected := ossMultipartETag(t, data)

	if result := CompareChecksum(file, expected, &Site{}); result != "" {
		t.Errorf("大写 multipart ETag 应匹配, got %q (expected %s)", result, expected)
	}
	if result := CompareChecksum(file, strings.ToLower(expected), &Site{}); result != "" {
		t.Errorf("小写 ETag 也应匹配（EqualFold）, got %q", result)
	}
	tampered := strings.Replace(expected, "-", "deadbeef-", 1)
	if result := CompareChecksum(file, tampered, &Site{}); result == "" {
		t.Errorf("篡改 ETag 应判不匹配, got match (%s)", tampered)
	}
}

// 钉死 <16MiB 单 PUT 文件：整文件单分片、无 -N 后缀、任意大小写匹配
func TestCompareChecksumSubThresholdSinglePart(t *testing.T) {
	data := make([]byte, 6*1024*1024+7)
	for i := range data {
		data[i] = byte(i * 7)
	}
	file := writeTempFile(t, data)
	sum := md5.Sum(data)
	expected := hex.EncodeToString(sum[:])

	if result := CompareChecksum(file, strings.ToUpper(expected), &Site{}); result != "" {
		t.Errorf("单 PUT 大写 ETag 应匹配, got %q (expected %s)", result, expected)
	}
	if result := CompareChecksum(file, expected, &Site{}); result != "" {
		t.Errorf("单 PUT 小写 ETag 应匹配, got %q", result)
	}
}

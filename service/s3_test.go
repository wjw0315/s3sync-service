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
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bxcodec/faker/v3"
	"github.com/ncw/swift/v2"
)

type generateS3KeyTest struct {
	bucketPath string
	localPath  string
	filePath   string
	expected   string
}

type getObjectSizeTest struct {
	bucket   string
	expected int64
}

func (s *Site) SeBucket(bucket string) {
	s.Bucket = bucket
}

func FakeConfig() (Config, error) {
	a := Config{}
	err := faker.FakeData(&a)
	if err != nil {
		return a, err
	}
	return a, nil
}

func TestGetS3Session(t *testing.T) {
	for x := 0; x < 10; x++ {
		config, err := FakeConfig()
		if err == nil {
			for _, site := range config.Sites {
				site.getS3Session()
				responseType := reflect.TypeOf(site.client).String()
				if responseType != "*s3.Client" {
					t.Error("Expected type *s3.Client, got", responseType)
				}
			}
		} else {
			t.Error(err)
		}
	}
}

func TestGenerateS3Key(t *testing.T) {
	var generateS3KeyTestData = []generateS3KeyTest{
		{"", "./", "./test_data/test.file", "test_data/test.file"},
		{"foo", "./", "./test_data/test.file", "foo/test_data/test.file"},
	}

	for _, testSet := range generateS3KeyTestData {
		result := generateS3Key(testSet.bucketPath, testSet.localPath, testSet.filePath)
		if result != testSet.expected {
			t.Error(
				"bucketPath:", testSet.bucketPath,
				"root:", testSet.localPath,
				"path:", testSet.filePath,
				"expected", testSet.expected,
				"got", result,
			)
		}
	}
}

func TestGetObjectSize(t *testing.T) {
	var site Site
	var getObjectSizeTestData = []getObjectSizeTest{
		{"fake-s3-bucket", 0},
	}

	for _, testSet := range getObjectSizeTestData {
		site.SeBucket(testSet.bucket)
		site.BucketRegion = "us-east-1"
		site.getS3Session()
		size := site.getObjectSize("some-key")
		if size != testSet.expected {
			t.Error(
				"Expected", testSet.expected,
				"got", size,
			)
		}
	}
}

func TestMtimeMetadata(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "meta.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	m := mtimeMetadata(file)
	if m == nil {
		t.Fatal("mtimeMetadata 应返回非 nil map")
	}
	// 回归：必须与 rclone s3 后端对齐——键 "mtime"，值 swift 定点秒。
	// 曾用 epoch 纳秒，rclone 解析溢出后静默回退 LastModified，防乒乓机制失效。
	want := swift.TimeToFloatString(fi.ModTime())
	if m["mtime"] != want {
		t.Errorf("mtime 元数据错误: want %q, got %q", want, m["mtime"])
	}
	if _, ok := m["Mtime"]; ok {
		t.Error("不应使用大写键 Mtime（rclone metaMtime 为小写 mtime）")
	}
	// 能被 rclone 的解析器往返还原
	got, err := swift.FloatStringToTime(m["mtime"])
	if err != nil {
		t.Fatalf("rclone 侧解析失败: %v", err)
	}
	if !got.Equal(fi.ModTime().Truncate(time.Millisecond)) && !got.Equal(fi.ModTime()) {
		t.Errorf("往返还原时间不一致: want %v, got %v", fi.ModTime(), got)
	}

	if m := mtimeMetadata(filepath.Join(dir, "nonexistent")); m != nil {
		t.Errorf("文件不存在时应返回 nil, got %v", m)
	}
}

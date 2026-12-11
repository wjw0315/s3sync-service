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
		// OSS returns the ETag in upper case, AWS S3 in lower case: both must match
		{"../test_data/test.file", "18DEB71F004BFE392E9E7B84EA67A7A3", Site{}, ""},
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

// TestCompareChecksumETagAlgorithm checks the ETag calculation against the way the
// uploader creates the objects: single PUT below the multipart threshold (ETag = md5 of
// the whole file), parts above it (ETag = md5 over the md5 of every part, OSS concatenates
// the upper case hex md5, AWS S3 the raw md5 bytes)
func TestCompareChecksumETagAlgorithm(t *testing.T) {
	content := make([]byte, 20*1024*1024)
	for i := range content {
		content[i] = byte((i*7 + i/251) % 256)
	}

	single := content[:8*1024*1024]
	multi := content

	// ETag of a single PUT: md5 of the whole file
	singleETag := md5Of(single)
	// ETags of a multipart upload: md5 over the md5 of every 5MB part
	partETags := func(data []byte) (string, string) {
		var ossSums, s3Sums []byte
		parts := 0
		for start := 0; start < len(data); start += uploadPartSize {
			end := start + uploadPartSize
			if end > len(data) {
				end = len(data)
			}
			sum := md5.Sum(data[start:end])
			ossSums = append(ossSums, []byte(strings.ToUpper(hex.EncodeToString(sum[:])))...)
			s3Sums = append(s3Sums, sum[:]...)
			parts++
		}
		return md5Of(ossSums) + "-" + strconv.Itoa(parts), md5Of(s3Sums) + "-" + strconv.Itoa(parts)
	}
	singleOSS, singleS3 := partETags(single)
	multiOSS, multiS3 := partETags(multi)

	dir := t.TempDir()
	singleFile := dir + "/single.bin"
	multiFile := dir + "/multi.bin"
	if err := os.WriteFile(singleFile, single, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(multiFile, multi, 0644); err != nil {
		t.Fatal(err)
	}

	site := Site{}
	cases := []struct {
		filename string
		checksum string
		expected string
	}{
		// below the multipart threshold the object is uploaded as a single PUT
		{singleFile, singleETag, ""},
		{singleFile, strings.ToUpper(singleETag), ""},
		// above it the ETag is calculated over the parts
		{multiFile, multiOSS, ""},
		{multiFile, strings.ToUpper(multiOSS), ""},
		{multiFile, multiS3, ""},
		// a multipart ETag must not match a single PUT and the other way round
		{singleFile, singleOSS, singleFile},
		{singleFile, singleS3, singleFile},
		{multiFile, singleETag, multiFile},
	}

	for _, testSet := range cases {
		result := CompareChecksum(testSet.filename, testSet.checksum, &site)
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

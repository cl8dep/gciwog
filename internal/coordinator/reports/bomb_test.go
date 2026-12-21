package reports_test

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	. "gciwog/internal/coordinator/reports"
)

// bomb streams prefix then endless 'a' as gzip, flushing per chunk; sent counts the plain bytes fed to the compressor.
func bomb(prefix string, sent *atomic.Int64) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		zw := gzip.NewWriter(pw)
		chunk := bytes.Repeat([]byte("a"), 64<<10)
		zw.Write([]byte(prefix))
		for {
			if _, err := zw.Write(chunk); err != nil {
				return
			}
			sent.Add(int64(len(chunk)))
			if err := zw.Flush(); err != nil {
				return
			}
		}
	}()
	return pr
}

func TestGzipBombIsBounded(t *testing.T) {
	const cap = 1 << 20
	defer SetMaxDecompressed(cap)()
	xml := `<testsuites><testsuite name="s"><testcase name="n"><failure message="m">`
	cov := `<coverage><packages><package><classes><class filename="`
	jac := `<report name="`
	js := `{"vulnerabilities":[{"name":"`
	cases := []struct{ typ, prefix string }{
		{"junit", xml}, {"cobertura", cov}, {"jacoco", jac},
		{"terraform", `{"a":"`}, {"browser_performance", `[{"subject":"`}, {"performance", `[{"subject":"`},
		{"sast", js}, {"dast", js}, {"secret_detection", js}, {"container_scanning", js}, {"dependency_scanning", js},
		{"cyclonedx", `{"components":[{"name":"`},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			var sent atomic.Int64
			src := bomb(c.prefix, &sent)
			defer src.Close()
			_, err := For(c.typ).Parse(src)
			if err == nil || !strings.Contains(err.Error(), "report too large") {
				t.Fatalf("err = %v, want report too large", err)
			}
			if n := sent.Load(); n > 4*cap {
				t.Errorf("fed %d bytes, want near %d", n, cap)
			}
		})
	}
}

func TestGzipMultiMemberIsBounded(t *testing.T) {
	defer SetMaxDecompressed(1 << 10)()
	var b bytes.Buffer
	for _, part := range []string{`{"a":"` + strings.Repeat("a", 600), strings.Repeat("a", 600), `"}`} {
		zw := gzip.NewWriter(&b)
		zw.Write([]byte(part))
		zw.Close()
	}
	if _, err := For("terraform").Parse(&b); err == nil || !strings.Contains(err.Error(), "report too large") {
		t.Fatalf("err = %v", err)
	}
}

func TestSmallGzipUnderCap(t *testing.T) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	zw.Write([]byte(`{"a":1}`))
	zw.Close()
	if _, err := For("terraform").Parse(&b); err != nil {
		t.Fatal(err)
	}
}

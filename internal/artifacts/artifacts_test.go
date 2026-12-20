package artifacts

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
)

func TestStores(t *testing.T) {
	ctx := context.Background()
	mem := s3mem.New()
	if err := mem.CreateBucket("bkt"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gofakes3.New(mem).Server())
	defer ts.Close()
	s3, err := NewS3(S3Config{Endpoint: ts.URL, Region: "us-east-1", Bucket: "bkt", Prefix: "ci/", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, st := range map[string]Store{"disk": Disk{Dir: t.TempDir()}, "s3": s3} {
		t.Run(name, func(t *testing.T) {
			for _, bad := range []string{"../x", "a/b", "", "/etc/passwd", ".", ".."} {
				if _, err := st.Put(ctx, 7, bad, strings.NewReader("x")); err == nil {
					t.Errorf("Put accepted %q", bad)
				}
				if _, _, err := st.Open(ctx, 7, bad); err == nil || errors.Is(err, fs.ErrNotExist) {
					t.Errorf("Open(%q) = %v, want a type error", bad, err)
				}
				if err := st.Delete(7, bad); err == nil {
					t.Errorf("Delete accepted %q", bad)
				}
			}
			if _, _, err := st.Open(ctx, 7, "archive"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("Open missing = %v, want ErrNotExist", err)
			}
			if n, err := st.Put(ctx, 7, "archive", strings.NewReader("hello")); err != nil || n != 5 {
				t.Fatalf("Put = %d, %v", n, err)
			}
			if _, err := st.Put(ctx, 7, "junit", strings.NewReader("x")); err != nil {
				t.Fatal(err)
			}
			if _, err := st.Put(ctx, 7, "archive", strings.NewReader("hello world")); err != nil {
				t.Fatal(err)
			}
			r, size, err := st.Open(ctx, 7, "archive")
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r)
			r.Close()
			if string(b) != "hello world" || size != 11 {
				t.Errorf("Open = %q, %d", b, size)
			}
			if err := st.Delete(7, "junit"); err != nil {
				t.Fatal(err)
			}
			if err := st.Delete(7, "junit"); err != nil {
				t.Errorf("Delete twice = %v", err)
			}
			if err := st.DeleteJob(7); err != nil {
				t.Fatal(err)
			}
			if _, _, err := st.Open(ctx, 7, "archive"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Open after DeleteJob = %v", err)
			}
		})
	}
	if _, err := NewS3(S3Config{Endpoint: ts.URL, Bucket: "missing", AccessKey: "k", SecretKey: "s", PathStyle: true}); err == nil {
		t.Error("a missing bucket should fail at startup")
	}
}

func TestNewS3BucketCheck(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		ok     bool
	}{
		{"AccessDenied", 403, true},
		{"SignatureDoesNotMatch", 403, false},
		{"InvalidAccessKeyId", 403, false},
		{"InvalidToken", 400, false},
		{"ExpiredToken", 400, false},
		{"RequestTimeTooSkewed", 403, false},
		{"NoSuchBucket", 404, false},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, `<?xml version="1.0"?><Error><Code>`+tc.code+`</Code><Message>m</Message></Error>`)
		}))
		_, err := NewS3(S3Config{Endpoint: ts.URL, Region: "us-east-1", Bucket: "bkt", AccessKey: "k", SecretKey: "topsecret", PathStyle: true})
		ts.Close()
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.code, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: error leaks the secret: %v", tc.code, err)
		}
	}
}

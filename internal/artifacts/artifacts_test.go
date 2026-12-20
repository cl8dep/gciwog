package artifacts

import (
	"errors"
	"io"
	"io/fs"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
)

func TestStores(t *testing.T) {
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
			if _, _, err := st.Open(7, "archive"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("Open missing = %v, want ErrNotExist", err)
			}
			if n, err := st.Put(7, "archive", strings.NewReader("hello")); err != nil || n != 5 {
				t.Fatalf("Put = %d, %v", n, err)
			}
			if _, err := st.Put(7, "junit", strings.NewReader("x")); err != nil {
				t.Fatal(err)
			}
			if _, err := st.Put(7, "archive", strings.NewReader("hello world")); err != nil {
				t.Fatal(err)
			}
			r, size, err := st.Open(7, "archive")
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r)
			r.Close()
			if string(b) != "hello world" || size != 11 {
				t.Errorf("Open = %q, %d", b, size)
			}
			types, err := st.List(7)
			slices.Sort(types)
			if err != nil || !slices.Equal(types, []string{"archive", "junit"}) {
				t.Errorf("List = %v, %v", types, err)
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
			if types, _ := st.List(7); len(types) != 0 {
				t.Errorf("List after DeleteJob = %v", types)
			}
		})
	}
	if _, err := NewS3(S3Config{Endpoint: ts.URL, Bucket: "missing", AccessKey: "k", SecretKey: "s", PathStyle: true}); err == nil {
		t.Error("a missing bucket should fail at startup")
	}
}

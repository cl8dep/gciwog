package artifacts

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
)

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

func TestS3RangesAndAbortedUpload(t *testing.T) {
	ctx := context.Background()
	mem := s3mem.New()
	mem.CreateBucket("bkt")
	ts := httptest.NewServer(gofakes3.New(mem).Server())
	defer ts.Close()
	st, err := NewS3(S3Config{Endpoint: ts.URL, Bucket: "bkt", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}

	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	w, _ := zw.Create("a.txt")
	io.WriteString(w, "hello")
	zw.Close()
	if _, err := st.Put(ctx, 1, "archive", bytes.NewReader(zipped.Bytes())); err != nil {
		t.Fatal(err)
	}
	r, size, err := st.Open(ctx, 1, "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rs := r.(io.ReadSeeker)
	rs.Seek(10, io.SeekStart)
	buf := make([]byte, 5)
	if _, err := io.ReadFull(rs, buf); err != nil || !bytes.Equal(buf, zipped.Bytes()[10:15]) {
		t.Errorf("ranged read = %q, %v", buf, err)
	}
	if end, _ := rs.Seek(-3, io.SeekEnd); end != size-3 {
		t.Errorf("SeekEnd = %d, want %d", end, size-3)
	}
	if b, _ := io.ReadAll(rs); !bytes.Equal(b, zipped.Bytes()[size-3:]) {
		t.Errorf("tail = %q", b)
	}
	zr, err := zip.NewReader(readerAt{rs}, size)
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != "hello" {
		t.Errorf("zip entry = %q", b)
	}

	// A reader that fails after one full part aborts the multipart upload and leaves nothing behind.
	boom := errors.New("boom")
	body := io.MultiReader(io.LimitReader(zeros{}, 40<<20), errReader{boom})
	if _, err := st.Put(ctx, 2, "big", body); err == nil {
		t.Fatal("Put should fail")
	}
	if _, _, err := st.Open(ctx, 2, "big"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("aborted upload left an object: %v", err)
	}
	resp, err := http.Get(ts.URL + "/bkt?uploads")
	if err != nil {
		t.Fatal(err)
	}
	xml, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(xml), "<UploadId>") {
		t.Errorf("incomplete multipart upload remains: %s", xml)
	}
}

// readerAt adapts a seeker for zip, one reader at a time.
type readerAt struct{ rs io.ReadSeeker }

func (r readerAt) ReadAt(p []byte, off int64) (int, error) {
	r.rs.Seek(off, io.SeekStart)
	return io.ReadFull(r.rs, p)
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// TestS3LargeObject round-trips a multipart-sized object against a real server: GCIWOG_TEST_S3_ENDPOINT with a minioadmin key and a test-bucket bucket.
func TestS3LargeObject(t *testing.T) {
	ep := os.Getenv("GCIWOG_TEST_S3_ENDPOINT")
	if ep == "" {
		t.Skip("GCIWOG_TEST_S3_ENDPOINT not set")
	}
	ctx := context.Background()
	st, err := NewS3(S3Config{Endpoint: ep, Bucket: "test-bucket", Prefix: "large", AccessKey: "minioadmin", SecretKey: "minioadmin", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.DeleteJob(9)
	data := make([]byte, 90<<20)
	rand.Read(data)
	if n, err := st.Put(ctx, 9, "archive", bytes.NewReader(data)); err != nil || n != int64(len(data)) {
		t.Fatalf("Put = %d, %v", n, err)
	}
	r, size, err := st.Open(ctx, 9, "archive")
	if err != nil || size != int64(len(data)) {
		t.Fatalf("Open = %d, %v", size, err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back differs: %d bytes, %v", len(got), err)
	}
	r.(io.Seeker).Seek(50<<20, io.SeekStart)
	buf := make([]byte, 1000)
	if _, err := io.ReadFull(r, buf); err != nil || !bytes.Equal(buf, data[50<<20:50<<20+1000]) {
		t.Errorf("ranged read differs: %v", err)
	}
	if _, err := st.Put(ctx, 9, "big", io.MultiReader(io.LimitReader(zeros{}, 40<<20), errReader{errors.New("boom")})); err == nil {
		t.Error("failing reader should abort")
	}
	if _, _, err := st.Open(ctx, 9, "big"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("aborted upload left an object: %v", err)
	}
}

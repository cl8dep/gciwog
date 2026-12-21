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
	"sync/atomic"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"gopkg.in/yaml.v3"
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

// countingS3 serves an in-process S3 and counts the object bytes and GETs it sends.
func countingS3(t *testing.T) (url string, bytesOut, gets *atomic.Int64) {
	mem := s3mem.New()
	mem.CreateBucket("bkt")
	fake := gofakes3.New(mem).Server()
	bytesOut, gets = new(atomic.Int64), new(atomic.Int64)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m := r.Header.Get("If-Match"); m != "" && r.Method == http.MethodGet { // gofakes3 ignores If-Match, so enforce it here
			rec := httptest.NewRecorder()
			head := r.Clone(r.Context())
			head.Method = http.MethodHead
			fake.ServeHTTP(rec, head)
			if rec.Header().Get("ETag") != m {
				w.WriteHeader(http.StatusPreconditionFailed)
				io.WriteString(w, `<?xml version="1.0"?><Error><Code>PreconditionFailed</Code><Message>changed</Message></Error>`)
				return
			}
		}
		if r.Method == http.MethodGet && strings.Count(r.URL.Path, "/") > 1 {
			gets.Add(1)
			w = &countWriter{ResponseWriter: w, n: bytesOut}
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL, bytesOut, gets
}

type countWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.ResponseWriter.Write(p)
}

func TestS3ZipReadFetchesLittle(t *testing.T) {
	url, sent, _ := countingS3(t)
	st, err := NewS3(S3Config{Endpoint: url, Bucket: "bkt", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	w, _ := zw.Create("a.txt")
	io.WriteString(w, "hello")
	big, _ := zw.CreateHeader(&zip.FileHeader{Name: "big.bin", Method: zip.Store})
	junk := make([]byte, 8<<20)
	rand.Read(junk)
	big.Write(junk)
	zw.Close()
	if _, err := st.Put(context.Background(), 1, "archive", bytes.NewReader(zipped.Bytes())); err != nil {
		t.Fatal(err)
	}
	sent.Store(0)
	r, size, err := st.Open(context.Background(), 1, "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	zr, err := zip.NewReader(r.(io.ReaderAt), size)
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); string(b) != "hello" {
		t.Errorf("entry = %q", b)
	}
	if n := sent.Load(); n > size/10 {
		t.Errorf("reading one small entry transferred %d of %d bytes", n, size)
	}
}

func TestS3ServeContentCostsOneGet(t *testing.T) {
	url, _, gets := countingS3(t)
	st, err := NewS3(S3Config{Endpoint: url, Bucket: "bkt", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("ab"), 300<<10) // 600 KiB, more than one read-ahead window
	st.Put(context.Background(), 1, "archive", bytes.NewReader(data))
	gets.Store(0)
	r, _, err := st.Open(context.Background(), 1, "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// What http.ServeContent does for a file without an extension: sniff 512 bytes, rewind, copy everything.
	head := make([]byte, 512)
	io.ReadFull(r, head)
	r.(io.Seeker).Seek(0, io.SeekStart)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back differs: %d bytes, %v", len(got), err)
	}
	if n := gets.Load(); n > 2 {
		t.Errorf("sniff and copy used %d GETs, want at most 2", n)
	}
	// A small forward seek skips on the open stream instead of reopening it.
	gets.Store(0)
	r.(io.Seeker).Seek(0, io.SeekStart)
	io.CopyN(io.Discard, r, 70<<10) // into the stream
	r.(io.Seeker).Seek(10<<10, io.SeekCurrent)
	if _, err := io.ReadFull(r, head); err != nil || !bytes.Equal(head, data[80<<10:80<<10+512]) {
		t.Errorf("read after a forward seek: %v", err)
	}
	if n := gets.Load(); n > 1 {
		t.Errorf("forward seek used %d GETs, want 1 (the stream was open)", n)
	}
}

func TestNewS3RejectedCredentialsMessage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `<?xml version="1.0"?><Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match</Message><RequestId>R1</RequestId></Error>`)
	}))
	defer ts.Close()
	_, err := NewS3(S3Config{Endpoint: ts.URL, Bucket: "bkt", AccessKey: "k", SecretKey: "topsecret", PathStyle: true})
	want := "s3 credentials rejected (SignatureDoesNotMatch): The request signature we calculated does not match"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func s3Block(t *testing.T, doc string) *yaml.Node {
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &n); err != nil {
		t.Fatal(err)
	}
	return n.Content[0]
}

func TestS3ConfigFromEnvAndBlock(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "envkey")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "envsecret")
	t.Setenv("ARTIFACTS_S3_PATH_STYLE", "true")
	cfg, err := s3ConfigFrom(s3Block(t, "bucket: b\n"))
	if err != nil || cfg.AccessKey != "" || cfg.SecretKey != "" || !cfg.PathStyle {
		t.Errorf("no YAML keys: %+v, %v (keys must stay empty so the SDK chain reads the environment)", cfg, err)
	}
	cfg, _ = s3ConfigFrom(s3Block(t, "bucket: b\naccess_key: k\nsecret_key: s\npath_style: false\n"))
	if cfg.AccessKey != "k" || cfg.SecretKey != "s" || cfg.PathStyle {
		t.Errorf("YAML values: %+v (path_style: false must override the environment)", cfg)
	}
}

func TestS3SessionTokenFromEnvironment(t *testing.T) {
	tokens := make(chan string, 8)
	mem := s3mem.New()
	mem.CreateBucket("bkt")
	fake := gofakes3.New(mem)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case tokens <- r.Header.Get("X-Amz-Security-Token"):
		default:
		}
		fake.Server().ServeHTTP(w, r)
	}))
	defer ts.Close()
	t.Setenv("AWS_ACCESS_KEY_ID", "envkey")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "envsecret")
	t.Setenv("AWS_SESSION_TOKEN", "sess-token")
	if _, err := New("s3", "", map[string]yaml.Node{"s3": *s3Block(t, "endpoint: "+ts.URL+"\nbucket: bkt\npath_style: true\n")}); err != nil {
		t.Fatal(err)
	}
	if got := <-tokens; got != "sess-token" {
		t.Errorf("security token sent = %q, want the AWS_SESSION_TOKEN value", got)
	}
	if _, err := New("s3", "", map[string]yaml.Node{"s3": *s3Block(t, "endpoint: "+ts.URL+"\nbucket: bkt\npath_style: true\naccess_key: k\nsecret_key: s\n")}); err != nil {
		t.Fatal(err)
	}
	if got := <-tokens; got != "" {
		t.Errorf("static keys sent a session token: %q", got)
	}
}

func TestDiskTakesNoBlock(t *testing.T) {
	if _, err := New("disk", t.TempDir(), map[string]yaml.Node{"disk": *s3Block(t, "dir: /x\n")}); err == nil {
		t.Error("a disk block must be rejected")
	}
}

func TestS3ReplacedObjectIsAnErrorNotMixedBytes(t *testing.T) {
	url, _, _ := countingS3(t)
	st, err := NewS3(S3Config{Endpoint: url, Bucket: "bkt", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st.Put(ctx, 1, "archive", bytes.NewReader(bytes.Repeat([]byte("a"), 1<<20)))
	r, _, err := st.Open(ctx, 1, "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	st.Put(ctx, 1, "archive", bytes.NewReader(bytes.Repeat([]byte("b"), 1<<20)))
	if n, err := r.(io.ReaderAt).ReadAt(make([]byte, 10), 100); err == nil {
		t.Errorf("ReadAt after the object was replaced returned %d bytes and no error", n)
	}
	if _, err := io.ReadAll(r); err == nil {
		t.Error("Read after the object was replaced should fail")
	}
}

func TestS3SeekRejectsUnknownWhence(t *testing.T) {
	url, _, _ := countingS3(t)
	st, _ := NewS3(S3Config{Endpoint: url, Bucket: "bkt", AccessKey: "k", SecretKey: "s", PathStyle: true})
	st.Put(context.Background(), 1, "archive", strings.NewReader("abc"))
	r, _, err := st.Open(context.Background(), 1, "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.(io.Seeker).Seek(0, 7); err == nil {
		t.Error("Seek with whence 7 should fail")
	}
}

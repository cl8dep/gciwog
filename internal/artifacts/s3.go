package artifacts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"gopkg.in/yaml.v3"
)

// S3Config selects an S3-compatible bucket (AWS S3, Cloudflare R2, Garage, SeaweedFS).
type S3Config struct {
	Endpoint  string // host[:port] or URL; empty means AWS
	Region    string
	Bucket    string
	Prefix    string
	AccessKey string // empty uses the SDK default chain: AWS_* variables incl. AWS_SESSION_TOKEN, profile, instance role
	SecretKey string
	PathStyle bool // most self-hosted services need it
}

// S3 keeps objects as <prefix>/<job id>/<type>.
type S3 struct {
	c      *s3.Client
	up     *manager.Uploader
	bucket string
	prefix string
}

// metaTimeout bounds the calls that move no object data.
const metaTimeout = 30 * time.Second

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

func apiMessage(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorMessage()
	}
	return err.Error()
}

// NewS3 connects and checks that the bucket is reachable, so a bad setup fails at startup.
func NewS3(cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("s3 bucket must not be empty")
	}
	endpoint := cfg.Endpoint
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	if endpoint != "" {
		if u, err := url.Parse(endpoint); err != nil || u.Host == "" {
			return nil, fmt.Errorf("s3 endpoint %q is not a valid URL", cfg.Endpoint)
		}
	}
	region := cfg.Region
	if region == "" && endpoint != "" {
		region = "us-east-1"
	}
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(region)}
	if cfg.AccessKey != "" || cfg.SecretKey != "" {
		if cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, fmt.Errorf("s3 access_key and secret_key go together")
		}
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")))
	}
	acfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	c := s3.NewFromConfig(acfg, func(o *s3.Options) {
		o.UsePathStyle = cfg.PathStyle
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			// Recent SDK defaults add checksum trailers that R2, Garage and older S3 servers reject.
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
	prefix := strings.Trim(cfg.Prefix, "/")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// A listing, unlike HEAD, returns the S3 error code, which tells a bad key from a missing permission.
	_, err = c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &cfg.Bucket, Prefix: &prefix, MaxKeys: aws.Int32(1)})
	switch code := apiCode(err); {
	case err == nil:
	case code == "AccessDenied":
		// Valid credentials limited to object operations; the first real call reports a wrong bucket.
		slog.Warn(fmt.Sprintf("s3 bucket %q check skipped: the key may not list the bucket", cfg.Bucket))
	case code == "NoSuchBucket":
		return nil, fmt.Errorf("s3 bucket %q does not exist", cfg.Bucket)
	case code == "SignatureDoesNotMatch" || code == "InvalidAccessKeyId" || code == "InvalidToken" || code == "ExpiredToken":
		return nil, fmt.Errorf("s3 credentials rejected (%s): %s", code, apiMessage(err))
	case code != "":
		return nil, fmt.Errorf("s3 bucket %q is not reachable (%s): %s", cfg.Bucket, code, apiMessage(err))
	default:
		return nil, fmt.Errorf("s3 bucket %q is not reachable: %w", cfg.Bucket, err)
	}
	// Parts of 16 MiB with two in flight bound the memory of one upload.
	up := manager.NewUploader(c, func(u *manager.Uploader) { u.PartSize, u.Concurrency = 16<<20, 2 })
	return &S3{c: c, up: up, bucket: cfg.Bucket, prefix: prefix}, nil
}

func (s *S3) jobPrefix(job int64) string {
	return path.Join(s.prefix, strconv.FormatInt(job, 10)) + "/"
}

func (s *S3) key(job int64, typ string) string { return s.jobPrefix(job) + typ }

type countingReader struct {
	r   io.Reader
	n   int64
	err error // the reader's own failure, kept so callers see it unwrapped
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if err != nil && err != io.EOF {
		c.err = err
	}
	return n, err
}

// uploads caps concurrent Puts: each buffers up to 2 parts of 16 MiB, so memory stays under about 128 MiB.
var uploads = make(chan struct{}, 4)

// Put streams r; if r fails, the multipart upload is aborted and nothing is stored.
func (s *S3) Put(ctx context.Context, job int64, typ string, r io.Reader) (int64, error) {
	if err := checkType(typ); err != nil {
		return 0, err
	}
	select {
	case uploads <- struct{}{}:
		defer func() { <-uploads }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	cr := &countingReader{r: r}
	_, err := s.up.Upload(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: aws.String(s.key(job, typ)), Body: cr})
	if err != nil && cr.err != nil {
		err = cr.err
	}
	return cr.n, err
}

func (s *S3) Open(ctx context.Context, job int64, typ string) (io.ReadCloser, int64, error) {
	if err := checkType(typ); err != nil {
		return nil, 0, err
	}
	key := s.key(job, typ)
	mctx, cancel := context.WithTimeout(ctx, metaTimeout)
	defer cancel()
	h, err := s.c.HeadObject(mctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		if c := apiCode(err); c == "NotFound" || c == "NoSuchKey" {
			return nil, 0, fs.ErrNotExist
		}
		return nil, 0, err
	}
	return &object{ctx: ctx, s: s, key: key, etag: h.ETag, size: aws.ToInt64(h.ContentLength)}, aws.ToInt64(h.ContentLength), nil
}

// readAhead is the window fetched for a read that no earlier fetch covers.
const readAhead = 64 << 10

// object reads an S3 object as an io.ReadSeeker and io.ReaderAt using ranged GETs.
// Reads fetch a bounded window first, so the sniff-then-rewind of http.ServeContent costs one GET;
// a read that runs past the window continues as one open-ended stream.
type object struct {
	ctx  context.Context
	s    *S3
	key  string
	etag *string // every GET must match the version whose size was read
	size int64
	pos  int64

	win    []byte // window behind Read and Seek
	winOff int64
	body   io.ReadCloser // open-ended stream positioned at bodyPos
	cancel context.CancelFunc
	bodyAt int64

	mu    sync.Mutex // ReadAt may be called concurrently
	raBuf []byte
	raOff int64
}

func (o *object) get(ctx context.Context, from, to int64) (io.ReadCloser, error) {
	rng := "bytes=" + strconv.FormatInt(from, 10) + "-"
	if to >= 0 {
		rng += strconv.FormatInt(to, 10)
	}
	out, err := o.s.c.GetObject(ctx, &s3.GetObjectInput{Bucket: &o.s.bucket, Key: &o.key, Range: &rng, IfMatch: o.etag})
	if err != nil {
		if apiCode(err) == "PreconditionFailed" {
			return nil, errors.New("artifact was replaced while it was being read")
		}
		return nil, err
	}
	return out.Body, nil
}

// fetchTimeout bounds one bounded ranged GET; open-ended streams follow the caller's context.
const fetchTimeout = 2 * time.Minute

func (o *object) fetch(off int64, n int) ([]byte, error) {
	end := min(off+int64(n), o.size) - 1
	ctx, cancel := context.WithTimeout(o.ctx, fetchTimeout)
	defer cancel()
	body, err := o.get(ctx, off, end)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

func (o *object) Read(p []byte) (int, error) {
	if o.pos >= o.size {
		return 0, io.EOF
	}
	if o.pos >= o.winOff && o.pos < o.winOff+int64(len(o.win)) {
		n := copy(p, o.win[o.pos-o.winOff:])
		o.pos += int64(n)
		return n, nil
	}
	if o.body != nil && o.pos > o.bodyAt && o.pos-o.bodyAt <= readAhead { // a small forward gap: skip it
		n, _ := io.CopyN(io.Discard, o.body, o.pos-o.bodyAt)
		o.bodyAt += n
	}
	if o.body != nil && o.pos != o.bodyAt {
		o.closeBody()
	}
	if o.body == nil {
		if o.pos != o.winOff+int64(len(o.win)) || len(o.win) == 0 {
			w, err := o.fetch(o.pos, readAhead)
			if err != nil {
				return 0, err
			}
			if len(w) == 0 {
				return 0, io.ErrUnexpectedEOF
			}
			o.win, o.winOff = w, o.pos
			return o.Read(p)
		}
		// Reading on from the end of the window: stream the rest.
		ctx, cancel := context.WithCancel(o.ctx)
		body, err := o.get(ctx, o.pos, -1)
		if err != nil {
			cancel()
			return 0, err
		}
		o.body, o.cancel, o.bodyAt = body, cancel, o.pos
	}
	n, err := o.body.Read(p)
	o.pos += int64(n)
	o.bodyAt += int64(n)
	return n, err
}

func (o *object) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += o.pos
	case io.SeekEnd:
		off += o.size
	case io.SeekStart:
	default:
		return 0, errors.New("invalid whence")
	}
	if off < 0 {
		return 0, errors.New("negative seek position")
	}
	o.pos = off
	return off, nil
}

func (o *object) ReadAt(p []byte, off int64) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if off >= o.size {
		return 0, io.EOF
	}
	want := min(int64(len(p)), o.size-off)
	if off < o.raOff || off+want > o.raOff+int64(len(o.raBuf)) {
		b, err := o.fetch(off, max(len(p), readAhead))
		if err != nil {
			return 0, err
		}
		o.raBuf, o.raOff = b, off
	}
	n := copy(p, o.raBuf[off-o.raOff:])
	if int64(n) < int64(len(p)) {
		return n, io.EOF
	}
	return n, nil
}

func (o *object) closeBody() {
	if o.body != nil {
		o.cancel() // drops the connection instead of draining it
		o.body.Close()
		o.body, o.cancel = nil, nil
	}
}

func (o *object) Close() error { o.closeBody(); return nil }

func (s *S3) Delete(job int64, typ string) error {
	if err := checkType(typ); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), metaTimeout)
	defer cancel()
	_, err := s.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: aws.String(s.key(job, typ))})
	return err
}

func (s *S3) DeleteJob(job int64) error {
	prefix := s.jobPrefix(job)
	pages := s3.NewListObjectsV2Paginator(s.c, &s3.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &prefix})
	for pages.HasMorePages() {
		ctx, cancel := context.WithTimeout(context.Background(), metaTimeout)
		page, err := pages.NextPage(ctx)
		cancel()
		if err != nil {
			return err
		}
		for _, o := range page.Contents {
			ctx, cancel := context.WithTimeout(context.Background(), metaTimeout)
			_, err := s.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: o.Key})
			cancel()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// s3ConfigFrom decodes the artifacts.s3 block and fills the gaps from the environment.
// Keys left out of the YAML stay empty, so the SDK's default chain (AWS_*, profile, instance role) supplies credentials.
func s3ConfigFrom(block *yaml.Node) (S3Config, error) {
	var c struct {
		Endpoint  string `yaml:"endpoint"`
		Region    string `yaml:"region"`
		Bucket    string `yaml:"bucket"`
		Prefix    string `yaml:"prefix"`
		AccessKey string `yaml:"access_key"`
		SecretKey string `yaml:"secret_key"`
		PathStyle *bool  `yaml:"path_style"`
	}
	if err := DecodeStrict(block, &c); err != nil {
		return S3Config{}, fmt.Errorf("artifacts.s3: %w", err)
	}
	first := func(val, env string) string {
		if val != "" {
			return val
		}
		return os.Getenv(env)
	}
	pathStyle, _ := strconv.ParseBool(os.Getenv("ARTIFACTS_S3_PATH_STYLE"))
	if c.PathStyle != nil {
		pathStyle = *c.PathStyle
	}
	return S3Config{
		Endpoint: first(c.Endpoint, "ARTIFACTS_S3_ENDPOINT"), Region: first(c.Region, "AWS_REGION"),
		Bucket: first(c.Bucket, "ARTIFACTS_S3_BUCKET"), Prefix: first(c.Prefix, "ARTIFACTS_S3_PREFIX"),
		AccessKey: c.AccessKey, SecretKey: c.SecretKey, PathStyle: pathStyle,
	}, nil
}

func init() {
	Register("s3", func(_ string, block *yaml.Node) (Store, error) {
		cfg, err := s3ConfigFrom(block)
		if err != nil {
			return nil, err
		}
		return NewS3(cfg)
	})
}

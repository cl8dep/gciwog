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
	AccessKey string // empty falls back to the standard AWS environment variables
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
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// Put streams r; if r fails, the multipart upload is aborted and nothing is stored.
func (s *S3) Put(ctx context.Context, job int64, typ string, r io.Reader) (int64, error) {
	if err := checkType(typ); err != nil {
		return 0, err
	}
	cr := &countingReader{r: r}
	_, err := s.up.Upload(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: aws.String(s.key(job, typ)), Body: cr})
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
	return &object{ctx: ctx, s: s, key: key, size: aws.ToInt64(h.ContentLength)}, aws.ToInt64(h.ContentLength), nil
}

// object reads an S3 object as an io.ReadSeeker: each Read after a Seek starts one ranged GET.
type object struct {
	ctx  context.Context
	s    *S3
	key  string
	size int64
	pos  int64
	body io.ReadCloser
}

func (o *object) Read(p []byte) (int, error) {
	if o.pos >= o.size {
		return 0, io.EOF
	}
	if o.body == nil {
		out, err := o.s.c.GetObject(o.ctx, &s3.GetObjectInput{Bucket: &o.s.bucket, Key: &o.key, Range: aws.String("bytes=" + strconv.FormatInt(o.pos, 10) + "-")})
		if err != nil {
			return 0, err
		}
		o.body = out.Body
	}
	n, err := o.body.Read(p)
	o.pos += int64(n)
	return n, err
}

func (o *object) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += o.pos
	case io.SeekEnd:
		off += o.size
	}
	if off < 0 {
		return 0, errors.New("negative seek position")
	}
	if off != o.pos {
		o.closeBody()
		o.pos = off
	}
	return off, nil
}

func (o *object) closeBody() {
	if o.body != nil {
		o.body.Close()
		o.body = nil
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

func init() {
	Register("s3", func(_ string, block *yaml.Node) (Store, error) {
		var c struct {
			Endpoint  string `yaml:"endpoint"`
			Region    string `yaml:"region"`
			Bucket    string `yaml:"bucket"`
			Prefix    string `yaml:"prefix"`
			AccessKey string `yaml:"access_key"`
			SecretKey string `yaml:"secret_key"`
			PathStyle bool   `yaml:"path_style"`
		}
		if err := DecodeStrict(block, &c); err != nil {
			return nil, fmt.Errorf("artifacts.s3: %w", err)
		}
		first := func(val, env string) string {
			if val != "" {
				return val
			}
			return os.Getenv(env)
		}
		pathStyle, _ := strconv.ParseBool(os.Getenv("ARTIFACTS_S3_PATH_STYLE"))
		return NewS3(S3Config{
			Endpoint: first(c.Endpoint, "ARTIFACTS_S3_ENDPOINT"), Region: first(c.Region, "AWS_REGION"),
			Bucket: first(c.Bucket, "ARTIFACTS_S3_BUCKET"), Prefix: first(c.Prefix, "ARTIFACTS_S3_PREFIX"),
			AccessKey: first(c.AccessKey, "AWS_ACCESS_KEY_ID"), SecretKey: first(c.SecretKey, "AWS_SECRET_ACCESS_KEY"),
			PathStyle: c.PathStyle || pathStyle,
		})
	})
}

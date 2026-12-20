package artifacts

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config selects an S3-compatible bucket (AWS S3, MinIO, Cloudflare R2).
type S3Config struct {
	Endpoint  string // host[:port] or URL; empty means AWS
	Region    string
	Bucket    string
	Prefix    string
	AccessKey string // empty falls back to the standard AWS environment variables
	SecretKey string
	PathStyle bool // MinIO and most self-hosted services need it
}

// S3 keeps objects as <prefix>/<job id>/<type>.
type S3 struct {
	c      *minio.Client
	bucket string
	prefix string
}

// NewS3 connects and checks that the bucket is reachable, so a bad setup fails at startup.
func NewS3(cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("s3 bucket must not be empty")
	}
	host, secure := "s3.amazonaws.com", true
	if e := cfg.Endpoint; e != "" {
		if strings.Contains(e, "://") {
			u, err := url.Parse(e)
			if err != nil || u.Host == "" {
				return nil, fmt.Errorf("s3 endpoint %q is not a valid URL", e)
			}
			host, secure = u.Host, u.Scheme == "https"
		} else {
			host, secure = e, true
		}
	}
	creds := credentials.NewEnvAWS()
	if cfg.AccessKey != "" || cfg.SecretKey != "" {
		if cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, fmt.Errorf("s3 access_key and secret_key go together")
		}
		creds = credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	c, err := minio.New(host, &minio.Options{Creds: creds, Secure: secure, Region: cfg.Region, BucketLookup: lookup})
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ok, err := c.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("s3 bucket %q is not reachable: %w", cfg.Bucket, err)
	}
	if !ok {
		return nil, fmt.Errorf("s3 bucket %q does not exist", cfg.Bucket)
	}
	return &S3{c: c, bucket: cfg.Bucket, prefix: strings.Trim(cfg.Prefix, "/")}, nil
}

func (s *S3) jobPrefix(job int64) string {
	return path.Join(s.prefix, strconv.FormatInt(job, 10)) + "/"
}

func (s *S3) key(job int64, typ string) string { return s.jobPrefix(job) + typ }

func (s *S3) Put(job int64, typ string, r io.Reader) (int64, error) {
	// Unknown length: minio-go streams multipart parts of PartSize bytes.
	info, err := s.c.PutObject(context.Background(), s.bucket, s.key(job, typ), r, -1, minio.PutObjectOptions{PartSize: 16 << 20})
	return info.Size, err
}

func (s *S3) Open(job int64, typ string) (io.ReadCloser, int64, error) {
	o, err := s.c.GetObject(context.Background(), s.bucket, s.key(job, typ), minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, err
	}
	st, err := o.Stat() // the request happens here, so a missing key surfaces now
	if err != nil {
		o.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, 0, fs.ErrNotExist
		}
		return nil, 0, err
	}
	return o, st.Size, nil // *minio.Object is an io.ReadSeeker, so ranges work
}

func (s *S3) List(job int64) ([]string, error) {
	var types []string
	for o := range s.c.ListObjects(context.Background(), s.bucket, minio.ListObjectsOptions{Prefix: s.jobPrefix(job)}) {
		if o.Err != nil {
			return nil, o.Err
		}
		types = append(types, strings.TrimPrefix(o.Key, s.jobPrefix(job)))
	}
	return types, nil
}

func (s *S3) Delete(job int64, typ string) error {
	return s.c.RemoveObject(context.Background(), s.bucket, s.key(job, typ), minio.RemoveObjectOptions{})
}

func (s *S3) DeleteJob(job int64) error {
	types, err := s.List(job)
	if err != nil {
		return err
	}
	for _, t := range types {
		if err := s.Delete(job, t); err != nil {
			return err
		}
	}
	return nil
}

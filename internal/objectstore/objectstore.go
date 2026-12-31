// Package objectstore reads and writes S3-compatible stores. The backups themselves are made
// by the engine's own tools; Isotope tests a store, marks what must be kept, and looks up what
// can be restored.
package objectstore

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

const (
	timeout = 10 * time.Second
	// maxRead bounds what is read of one object. Isotope reads only small ones.
	maxRead = 1 << 20
)

// ErrNotFound means there is no such object.
var ErrNotFound = errors.New("no such object")

// Keys give access to a store. They format as nothing, so that they cannot reach a log.
type Keys struct{ AccessKeyID, SecretAccessKey string }

// String hides the keys.
func (Keys) String() string { return "(keys)" }

// GoString hides the keys.
func (Keys) GoString() string { return "(keys)" }

// Object is one object in a store.
type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

// Store is one bucket. Its errors are written for people and hold no key.
type Store interface {
	Put(ctx context.Context, key string, content []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	// Delete succeeds when there is no such object.
	Delete(ctx context.Context, key string) error
	// List returns every object below a prefix, in the order of the keys.
	List(ctx context.Context, prefix string) ([]Object, error)
	// Folders returns the names directly below a prefix that have something below them.
	Folders(ctx context.Context, prefix string) ([]string, error)
}

// Opener makes the client of a store. Tests use another one than Open.
type Opener func(v1alpha1.ObjectStoreSpec, Keys) Store

type bucket struct {
	client   *s3.Client
	name, at string
}

// Open returns the store. It does not connect yet.
func Open(spec v1alpha1.ObjectStoreSpec, keys Keys) Store {
	options := s3.Options{
		Region:           cmp.Or(spec.Region, "us-east-1"),
		Credentials:      credentials.NewStaticCredentialsProvider(keys.AccessKeyID, keys.SecretAccessKey, ""),
		HTTPClient:       &http.Client{Timeout: timeout},
		RetryMaxAttempts: 2,
		// Not every compatible store knows the newer checksums.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	at := "AWS S3"
	if spec.EndpointURL != "" {
		options.BaseEndpoint, options.UsePathStyle, at = aws.String(spec.EndpointURL), true, spec.EndpointURL
	}
	return &bucket{client: s3.New(options), name: spec.Bucket, at: at}
}

// explain turns an error of the library into one for people. What the store itself wrote is
// left out, because it can repeat a key.
func (b *bucket) explain(doing string, err error) error {
	if err == nil {
		return nil
	}
	var api smithy.APIError
	if !errors.As(err, &api) {
		return fmt.Errorf("%s does not answer; check the address, and that this cluster can reach it", b.at)
	}
	switch api.ErrorCode() {
	case "NoSuchKey", "NotFound":
		return ErrNotFound
	case "NoSuchBucket":
		return fmt.Errorf("%s has no bucket %q", b.at, b.name)
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "AuthorizationHeaderMalformed":
		return fmt.Errorf("%s does not accept these keys (%s)", b.at, api.ErrorCode())
	case "AccessDenied", "Forbidden":
		return fmt.Errorf("these keys may not %s in the bucket %q", doing, b.name)
	}
	return fmt.Errorf("%s failed to %s in the bucket %q (%s)", b.at, doing, b.name, api.ErrorCode())
}

func (b *bucket) Put(ctx context.Context, key string, content []byte) error {
	_, err := b.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &b.name, Key: &key, Body: bytes.NewReader(content)})
	return b.explain("write", err)
}

func (b *bucket) Get(ctx context.Context, key string) ([]byte, error) {
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: &key})
	if err != nil {
		return nil, b.explain("read", err)
	}
	defer func() { _ = out.Body.Close() }()
	content, err := io.ReadAll(io.LimitReader(out.Body, maxRead))
	return content, b.explain("read", err)
}

func (b *bucket) Delete(ctx context.Context, key string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.name, Key: &key})
	if err := b.explain("delete", err); !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

func (b *bucket) list(ctx context.Context, prefix, delimiter string, each func(types.CommonPrefix), object func(types.Object)) error {
	input := &s3.ListObjectsV2Input{Bucket: &b.name, Prefix: &prefix}
	if delimiter != "" {
		input.Delimiter = &delimiter
	}
	for pages := s3.NewListObjectsV2Paginator(b.client, input); pages.HasMorePages(); {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return b.explain("list", err)
		}
		for _, p := range page.CommonPrefixes {
			each(p)
		}
		for _, o := range page.Contents {
			object(o)
		}
	}
	return nil
}

func (b *bucket) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	err := b.list(ctx, prefix, "", nil, func(o types.Object) {
		out = append(out, Object{Key: aws.ToString(o.Key), Size: aws.ToInt64(o.Size), Modified: aws.ToTime(o.LastModified)})
	})
	return out, err
}

func (b *bucket) Folders(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	err := b.list(ctx, prefix, "/", func(p types.CommonPrefix) {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(aws.ToString(p.Prefix), prefix), "/"))
	}, func(types.Object) {})
	return out, err
}

// Path joins the parts of a key, leaving out empty ones.
func Path(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = strings.Trim(p, "/"); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "/")
}

// Test lists, writes, reads and deletes one small object, which is all that backups need.
func Test(ctx context.Context, store Store, spec v1alpha1.ObjectStoreSpec) error {
	ctx, cancel := context.WithTimeout(ctx, 3*timeout)
	defer cancel()
	// A name of its own: two tests at a time must not delete each other's object.
	key, content := Path(spec.Prefix, "isotope-connection-test-"+rand.Text()), []byte("Isotope tests this object store with this object.\n")
	// Some stores make a bucket that is not there when something is written to it. None does when it
	// is listed, so a mistake in the name is found here.
	if _, err := store.List(ctx, key); err != nil {
		return err
	}
	if err := store.Put(ctx, key, content); err != nil {
		return err
	}
	read, err := store.Get(ctx, key)
	if err != nil {
		return err
	}
	if !bytes.Equal(read, content) {
		return errors.New("the store returned something else than was written to it")
	}
	if listed, err := store.List(ctx, key); err != nil {
		return err
	} else if len(listed) == 0 {
		return errors.New("the store does not list what was written to it")
	}
	return store.Delete(ctx, key)
}

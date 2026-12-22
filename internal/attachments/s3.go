package attachments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// emptyPayloadSHA256 is the SHA-256 of an empty body.
	emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// s3ResponseHeaderTimeout bounds waiting for response headers; the body
	// transfer is bounded by the request context (or the caller's stream).
	s3ResponseHeaderTimeout = 60 * time.Second
)

// Store is the narrow object-store surface the service needs. Tests provide
// an in-memory implementation; production uses S3Store.
type Store interface {
	Put(ctx context.Context, bucket, key string, body io.Reader, size int64, sha256Hex, contentType string) error
	Open(ctx context.Context, bucket, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, bucket, key string) error
}

// S3Store talks to an S3-compatible endpoint (RustFS/MinIO/AWS) with AWS
// Signature Version 4 and path-style requests. It is deliberately small: only
// the three object operations the attachment service uses.
type S3Store struct {
	endpoint  *url.URL
	region    string
	accessKey string
	secretKey string
	client    *http.Client
	now       func() time.Time
}

// S3Options configures S3Store.
type S3Options struct {
	Endpoint  string
	Region    string
	AccessKey string
	SecretKey string
	// HTTPClient overrides the HTTP client (tests).
	HTTPClient *http.Client
	// Now overrides the clock (tests).
	Now func() time.Time
}

// NewS3Store validates the endpoint and builds a signing client.
func NewS3Store(o S3Options) (*S3Store, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(o.Endpoint), "/")
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("attachments: invalid S3 endpoint")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("attachments: S3 endpoint must be http or https")
	}
	region := strings.TrimSpace(o.Region)
	if region == "" {
		region = "us-east-1"
	}
	client := o.HTTPClient
	if client == nil {
		// An http.Client.Timeout also cancels reading the response body, which
		// would truncate a slow streamed download of a large attachment. Only
		// the response headers are bounded here; callers' contexts bound the
		// body transfer.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ResponseHeaderTimeout = s3ResponseHeaderTimeout
		client = &http.Client{Transport: transport}
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &S3Store{
		endpoint:  parsed,
		region:    region,
		accessKey: o.AccessKey,
		secretKey: o.SecretKey,
		client:    client,
		now:       now,
	}, nil
}

// objectURL builds the path-style URL for bucket/key. The endpoint path (if
// any) is preserved as a prefix; RawPath carries the AWS percent-encoding so
// the wire path and the SigV4 canonical URI are byte-identical.
func (s *S3Store) objectURL(bucket, key string, query url.Values) *url.URL {
	prefix := strings.Trim(s.endpoint.Path, "/")
	segments := make([]string, 0, 4)
	if prefix != "" {
		segments = append(segments, awsEscapePath(prefix))
	}
	segments = append(segments, awsEscape(bucket))
	if key != "" {
		segments = append(segments, awsEscapePath(key))
	}
	rawPath := "/" + strings.Join(segments, "/")
	decoded := "/" + strings.Join(append(append([]string{}, prefixComponents(prefix)...), bucket), "/")
	if key != "" {
		decoded += "/" + key
	}
	out := &url.URL{
		Scheme:   s.endpoint.Scheme,
		Host:     s.endpoint.Host,
		Path:     decoded,
		RawPath:  rawPath,
		RawQuery: canonicalQuery(query),
	}
	if out.RawPath == "" || out.EscapedPath() != rawPath {
		// Fall back to the decoded path when RawPath is not a valid encoding of
		// Path; Go will then encode it consistently for the wire.
		out.Path = decoded
		out.RawPath = ""
	}
	return out
}

func prefixComponents(prefix string) []string {
	if prefix == "" {
		return nil
	}
	return strings.Split(prefix, "/")
}

// Put uploads one object with a signed request. body must yield exactly size
// bytes whose SHA-256 is sha256Hex.
func (s *S3Store) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, sha256Hex, contentType string) error {
	if strings.TrimSpace(bucket) == "" || strings.TrimSpace(key) == "" {
		return fmt.Errorf("attachments: bucket and key are required")
	}
	if sha256Hex == "" {
		sha256Hex = emptyPayloadSHA256
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(bucket, key, nil).String(), body)
	if err != nil {
		return fmt.Errorf("attachments: build put request: %w", err)
	}
	if size >= 0 {
		if size == 0 {
			// A zero-length body must not become chunked Transfer-Encoding;
			// S3-compatible stores expect an explicit empty payload.
			req.Body = http.NoBody
			req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
		}
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	s.sign(req, sha256Hex, s.now().UTC())
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("attachments: put object: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("attachments: put object failed: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Open streams one object.
func (s *S3Store) Open(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(bucket, key, nil).String(), nil)
	if err != nil {
		return nil, fmt.Errorf("attachments: build get request: %w", err)
	}
	s.sign(req, emptyPayloadSHA256, s.now().UTC())
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("attachments: get object: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("attachments: get object failed: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp.Body, nil
}

// Delete removes one object. A missing object is not an error.
func (s *S3Store) Delete(ctx context.Context, bucket, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(bucket, key, nil).String(), nil)
	if err != nil {
		return fmt.Errorf("attachments: build delete request: %w", err)
	}
	s.sign(req, emptyPayloadSHA256, s.now().UTC())
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("attachments: delete object: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("attachments: delete object failed: HTTP %d", resp.StatusCode)
	}
	return nil
}

// sign adds AWS Signature Version 4 headers to req.
func (s *S3Store) sign(req *http.Request, payloadHash string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	host := req.URL.Host
	canonicalHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalizeURLQuery(req.URL.Query())
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := dateStamp + "/" + s.region + "/s3/aws4_request"
	hashedCanonical := sha256Hex([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hashedCanonical,
	}, "\n")

	signingKey := hmacSHA256([]byte("AWS4"+s.secretKey), dateStamp)
	signingKey = hmacSHA256(signingKey, s.region)
	signingKey = hmacSHA256(signingKey, "s3")
	signingKey = hmacSHA256(signingKey, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, scope, signedHeaders, signature))
}

// canonicalizeURLQuery renders query parameters in sorted canonical form.
func canonicalizeURLQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vals := q[k]
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// canonicalQuery is used when building the request URL itself.
func canonicalQuery(q url.Values) string {
	return canonicalizeURLQuery(q)
}

// awsEscape URI-encodes one path/query component with the RFC 3986 rules SigV4
// requires (unreserved characters stay literal, space is %20, everything else
// percent-encoded uppercase).
func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteString(fmt.Sprintf("%%%02X", c))
	}
	return b.String()
}

// awsEscapePath escapes each "/"-separated segment of a relative path but keeps
// the separators. The leading separator is the caller's responsibility.
func awsEscapePath(p string) string {
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return ""
	}
	segs := strings.Split(p, "/")
	out := make([]string, len(segs))
	for i, seg := range segs {
		out[i] = awsEscape(seg)
	}
	return strings.Join(out, "/")
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(data))
	return h.Sum(nil)
}

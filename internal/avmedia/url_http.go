package avmedia

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"anykvm/internal/tlsconfig"
)

// Route media resources, redirects and HLS subresources through the same TLS
// policy as other clients. Native FFmpeg TLS backends cannot all enforce it.
type mediaHTTPClient struct {
	context   context.Context
	client    *http.Client
	transport *http.Transport
}

func newMediaHTTPClient(ctx context.Context) *mediaHTTPClient {
	transport := tlsconfig.HTTPTransport()
	transport.ResponseHeaderTimeout = 10 * time.Second
	transport.MaxResponseHeaderBytes = 32 << 10
	return &mediaHTTPClient{context: ctx, transport: transport, client: &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many media redirects")
		}
		return validateMediaURL(req.URL.String())
	}}}
}

type mediaHTTPStream struct {
	owner          *mediaHTTPClient
	url            string
	body           io.ReadCloser
	position, size int64
}

func (c *mediaHTTPClient) open(url string) (*mediaHTTPStream, error) {
	s := &mediaHTTPStream{owner: c, url: url, size: -1}
	if err := s.reopen(0); err != nil {
		return nil, err
	}
	return s, nil
}
func (s *mediaHTTPStream) reopen(position int64) error {
	if err := validateMediaURL(s.url); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(s.owner.context, "GET", s.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if position > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", position))
	}
	response, err := s.owner.client.Do(req)
	if err != nil {
		return err
	}
	valid := false
	defer func() {
		if !valid {
			response.Body.Close()
		}
	}()
	size := int64(-1)
	switch response.StatusCode {
	case http.StatusOK:
		if position != 0 {
			return fmt.Errorf("media server did not honor byte range")
		}
		size = response.ContentLength
	case http.StatusPartialContent:
		var start, end int64
		contentRange := response.Header.Get("Content-Range")
		span, total, ok := strings.Cut(strings.TrimPrefix(contentRange, "bytes "), "/")
		if !strings.HasPrefix(contentRange, "bytes ") || !ok {
			return fmt.Errorf("invalid media content range")
		}
		if n, _ := fmt.Sscanf(span, "%d-%d", &start, &end); n != 2 || start != position || end < start {
			return fmt.Errorf("invalid media range offset")
		}
		if total != "*" {
			size, err = strconv.ParseInt(total, 10, 64)
			if err != nil || size <= end {
				return fmt.Errorf("invalid media resource size")
			}
		}
	default:
		return fmt.Errorf("media HTTP status %d", response.StatusCode)
	}
	if s.body != nil {
		s.body.Close()
	}
	s.body = response.Body
	s.position = position
	if size >= 0 {
		s.size = size
	}
	valid = true
	return nil
}
func (s *mediaHTTPStream) Read(p []byte) (int, error) {
	n, err := s.body.Read(p)
	s.position += int64(n)
	return n, err
}
func (s *mediaHTTPStream) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += s.position
	case io.SeekEnd:
		if s.size < 0 {
			return 0, fmt.Errorf("unknown media size")
		}
		offset += s.size
	default:
		return 0, fmt.Errorf("invalid media seek")
	}
	if offset < 0 || s.size >= 0 && offset > s.size {
		return 0, fmt.Errorf("media seek out of range")
	}
	if offset == s.position {
		return offset, nil
	}
	if s.size >= 0 && offset == s.size {
		s.body.Close()
		s.body = io.NopCloser(strings.NewReader(""))
		s.position = offset
		return offset, nil
	}
	if err := s.reopen(offset); err != nil {
		return 0, err
	}
	return offset, nil
}
func (s *mediaHTTPStream) Close() error { return s.body.Close() }

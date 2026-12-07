package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type Client struct {
	origin string
	http   *http.Client
}

func New(endpoint string, ca, cert, key []byte) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil ||
		u.Scheme != "https" ||
		u.Hostname() == "" ||
		u.User != nil ||
		(u.Path != "" && u.Path != "/") ||
		u.RawPath != "" ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		u.Fragment != "" {
		return nil, errors.New("expected an HTTPS API origin")
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid TLS trust bundle")
	}

	config := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}

	if len(cert) != 0 || len(key) != 0 {
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return nil, errors.New("invalid component TLS key pair")
		}

		config.Certificates = []tls.Certificate{pair}
	}

	return &Client{
		origin: "https://" + u.Host,
		http: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				TLSClientConfig:     config,
				DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
				ForceAttemptHTTP2:   true,
				IdleConnTimeout:     30 * time.Second,
				MaxIdleConnsPerHost: 4,
			},
		}}, nil
}

func NewFromFiles(endpoint, caFile, certFile, keyFile string) (*Client, error) {
	if caFile == "" || certFile == "" || keyFile == "" {
		return nil, errors.New("API CA and component certificate/key files are required")
	}

	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}

	crt, err := os.ReadFile(certFile)
	if err != nil {
		return nil, err
	}

	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}

	if len(crt) == 0 || len(key) == 0 {
		return nil, errors.New("component certificate/key file is empty")
	}

	return New(endpoint, ca, crt, key)
}

func (c *Client) Endpoint() string { return c.origin }
func (c *Client) Close()           { c.http.CloseIdleConnections() }

type StatusError struct {
	Code    int
	Reason  metav1.StatusReason
	Message string
}

func (e *StatusError) Error() string { return fmt.Sprintf("HTTP %d %s", e.Code, e.Reason) }

func IsStatus(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}

func (c *Client) Do(ctx context.Context, method, path string, input, output any) error {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return errors.New("invalid API path")
	}

	var body io.Reader

	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}

		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, body)
	if err != nil {
		return err
	}

	req.Header.Set("Accept", "application/json")

	if input != nil {
		contentType := "application/json"
		if method == http.MethodPatch {
			contentType = "application/merge-patch+json"
		}

		req.Header.Set("Content-Type", contentType)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var status metav1.Status

		_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&status)
		return &StatusError{Code: res.StatusCode, Reason: status.Reason, Message: status.Message}
	}

	const maxResponse = 8 << 20

	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}

	if len(data) > maxResponse {
		return errors.New("API response too large")
	}

	if output != nil {
		return json.Unmarshal(data, output)
	}

	return nil
}

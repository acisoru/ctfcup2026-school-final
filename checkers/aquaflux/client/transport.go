package client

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
	"regexp"
	"time"
)

var (
	ErrCorrupt  = errors.New("stored flag unavailable or incorrect")
	ErrMumble   = errors.New("invalid service response")
	ErrDown     = errors.New("service unavailable")
	ErrInternal = errors.New("checker error")
)

type failure struct {
	category error
	detail   string
}

func (e *failure) Error() string { return e.detail }
func (e *failure) Unwrap() error { return e.category }

func fail(category error, detail string) error {
	return &failure{category, detail}
}

func Diagnostic(err error) string {
	if safe, ok := errors.AsType[*failure](err); ok {
		return safe.detail
	}
	return ""
}

type statusDetails struct {
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

type apiError struct {
	code     int
	notFound statusDetails
}

func (e apiError) Error() string {
	return fmt.Sprintf("API returned HTTP %d", e.code)
}

func hasStatus(err error, code int) bool {
	var status apiError
	return errors.As(err, &status) && status.code == code
}

func objectNotFound(err error, group, resource, name string) bool {
	var status apiError
	return errors.As(err, &status) &&
		status.code == http.StatusNotFound &&
		status.notFound == (statusDetails{
			Group: group,
			Kind:  resource,
			Name:  name,
		})
}

func transient(err error) bool {
	var status apiError
	return errors.Is(err, ErrDown) ||
		(errors.As(err, &status) &&
			(status.code == http.StatusRequestTimeout ||
				status.code == http.StatusTooManyRequests ||
				status.code >= 500))
}

func operationError(step string, err error) error {
	switch {
	case transient(err):
		return fail(ErrDown, step+": service unavailable")

	case errors.Is(err, ErrInternal):
		return fail(ErrInternal, step+": could not prepare request")

	default:
		if status, ok := errors.AsType[apiError](err); ok {
			return fail(ErrMumble, step+": "+status.Error())
		}
		return fail(ErrMumble, step+": malformed response")
	}
}

type Config struct {
	Roots              *x509.CertPool
	InsecureSkipVerify bool
	PollInterval       time.Duration
	PollTimeout        time.Duration
}

type Client struct {
	endpoint string
	config   Config
	http     *http.Client
}

func New(endpoint string, config Config) (*Client, error) {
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
		return nil, fail(ErrInternal, "expected an HTTPS API origin")
	}

	if config.PollInterval <= 0 {
		config.PollInterval = 150 * time.Millisecond
	}
	if config.PollTimeout <= 0 {
		config.PollTimeout = 15 * time.Second
	}
	if config.Roots != nil {
		config.Roots = config.Roots.Clone()
	}

	return newClient(u.Scheme+"://"+u.Host, config, nil), nil
}

func newClient(origin string, config Config, certs []tls.Certificate) *Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &Client{
		endpoint: origin,
		config:   config,
		http: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext:       dialer.DialContext,
				ForceAttemptHTTP2: true,
				IdleConnTimeout:   30 * time.Second,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS12,
					RootCAs:            config.Roots,
					InsecureSkipVerify: config.InsecureSkipVerify,
					Certificates:       certs,
				},
			},
		},
	}
}

func (c *Client) Close() {
	c.http.CloseIdleConnections()
}

func (c *Client) WithCredentials(creds Credentials) (*Client, error) {
	pair, ok := credentialPair(creds)
	if !ok {
		return nil, fail(ErrCorrupt, "invalid stored client credential")
	}
	return newClient(c.endpoint, c.config, []tls.Certificate{pair}), nil
}

func credentialPair(creds Credentials) (tls.Certificate, bool) {
	pair, err := tls.X509KeyPair([]byte(creds.Certificate), []byte(creds.PrivateKey))
	if err != nil {
		return tls.Certificate{}, false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	now := time.Now()
	if err != nil ||
		now.Before(leaf.NotBefore) ||
		now.After(leaf.NotAfter) ||
		leaf.Subject.CommonName != creds.Username ||
		len(leaf.Subject.Organization) != 0 ||
		leaf.IsCA ||
		len(leaf.ExtKeyUsage) != 1 ||
		leaf.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth ||
		len(leaf.UnknownExtKeyUsage) != 0 {
		return tls.Certificate{}, false
	}
	return pair, true
}

func (c *Client) do(ctx context.Context, method, path, contentType string, input, output any) error {
	var reader io.Reader
	if input != nil {
		body, err := json.Marshal(input)
		if err != nil {
			return ErrInternal
		}
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, reader)
	if err != nil {
		return ErrInternal
	}
	if input != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")

	res, err := c.http.Do(req)
	if err != nil {
		return ErrDown
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		apiErr := apiError{code: res.StatusCode}
		if res.StatusCode == http.StatusNotFound {
			details, err := readNotFoundDetails(res.Body)
			if err != nil {
				return ErrDown
			}
			apiErr.notFound = details
		}
		return apiErr
	}

	if output == nil {
		return nil
	}

	const maxResponse = 4 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return ErrDown
	}

	if len(data) > maxResponse || json.Unmarshal(data, output) != nil {
		return ErrMumble
	}
	return nil
}

func readNotFoundDetails(body io.Reader) (statusDetails, error) {
	const maxStatusResponse = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, maxStatusResponse+1))
	if err != nil {
		return statusDetails{}, err
	}
	if len(data) > maxStatusResponse {
		return statusDetails{}, nil
	}

	var status struct {
		APIVersion string        `json:"apiVersion"`
		Kind       string        `json:"kind"`
		Status     string        `json:"status"`
		Reason     string        `json:"reason"`
		Code       int           `json:"code"`
		Details    statusDetails `json:"details"`
	}

	if json.Unmarshal(data, &status) != nil ||
		status.Kind != "Status" ||
		(status.APIVersion != "v1" && status.APIVersion != "meta.k8s.io/v1") ||
		status.Status != "Failure" ||
		status.Reason != "NotFound" ||
		status.Code != http.StatusNotFound {
		return statusDetails{}, nil
	}
	return status.Details, nil
}

func collection(version, namespace, resource string) string {
	return "/apis/" + version + "/namespaces/" + namespace + "/" + resource
}

var dnsSubdomain = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

func validName(s string) bool {
	return len(s) <= 253 && dnsSubdomain.MatchString(s)
}

func (c *Client) poll(ctx context.Context, step string, attempt func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, c.config.PollTimeout)
	defer cancel()

	for ctx.Err() == nil {
		done, err := attempt(ctx)
		if err != nil {
			return err
		}
		if done && ctx.Err() == nil {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(c.config.PollInterval):
		}
	}
	return fail(ErrDown, step+": readiness deadline exceeded")
}

func readObject[S, T any](ctx context.Context, c *Client, path, version, kind string, ref ObjectReference, out *Object[S, T]) error {
	*out = Object[S, T]{}
	if err := c.do(ctx, http.MethodGet, path, "", nil, out); err != nil {
		return err
	}
	if !matches(*out, version, kind, ref) {
		return ErrMumble
	}
	return nil
}

func matches[S, T any](obj Object[S, T], version, kind string, ref ObjectReference) bool {
	return obj.APIVersion == version &&
		obj.Kind == kind &&
		obj.Metadata.Namespace == ref.Namespace &&
		obj.Metadata.Name == ref.Name
}

func newObject[S, T any](kind, ns, name string, spec S) Object[S, T] {
	return Object[S, T]{
		APIVersion: V1,
		Kind:       kind,
		Metadata: Metadata{
			Name:      name,
			Namespace: ns,
		},
		Spec: spec,
	}
}

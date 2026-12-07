package lab

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func NewClient(origin, caFile, tokenFile string) (client.Client, error) {
	if tokenFile == "" {
		return nil, errors.New("service account token file is required")
	}

	return newClient(origin, caFile, "", tokenFile)
}

// NewTokenClient keeps a tenant's service account token in memory.
func NewTokenClient(origin, caFile, token string) (client.Client, error) {
	if token == "" {
		return nil, errors.New("service account token is required")
	}

	return newClient(origin, caFile, token, "")
}

func newClient(origin, caFile, token, tokenFile string) (client.Client, error) {
	u, err := url.Parse(origin)
	if err != nil ||
		u.Scheme != "https" ||
		u.Hostname() == "" ||
		u.User != nil ||
		(u.Path != "" && u.Path != "/") ||
		u.RawPath != "" ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		u.Fragment != "" ||
		caFile == "" {
		return nil, errors.New("expected HTTPS API origin, CA and service account token file")
	}

	config := &rest.Config{
		Host:            origin,
		TLSClientConfig: rest.TLSClientConfig{CAFile: caFile},
		BearerToken:     token,
		BearerTokenFile: tokenFile,
		Timeout:         4 * time.Second,
		QPS:             20,
		Burst:           30,
	}

	httpClient, err := rest.HTTPClientFor(config)
	if err != nil {
		return nil, errors.New("invalid API client configuration")
	}

	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	// Every API client also supports watches so controllers can react to
	// resource changes instead of relying only on periodic scans.
	return client.NewWithWatch(
		config,
		client.Options{
			Scheme:     scheme,
			Mapper:     mapper(),
			HTTPClient: httpClient,
		},
	)
}

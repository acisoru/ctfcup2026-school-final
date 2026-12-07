package client

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSelfSignedServingCertificate(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()

	for _, skipVerify := range []bool{false, true} {
		c, err := New(server.URL, Config{InsecureSkipVerify: skipVerify})
		if err != nil {
			t.Fatal(err)
		}
		err = c.do(context.Background(), http.MethodGet, "/", "", nil, nil)
		c.Close()
		if skipVerify && err != nil {
			t.Fatalf("CTF transport rejected a self-signed serving certificate: %v", err)
		}
		if !skipVerify && err == nil {
			t.Fatal("default library transport accepted an untrusted serving certificate")
		}
	}
}

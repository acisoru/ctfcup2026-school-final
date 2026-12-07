package identity

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

const (
	signerFile     = "signer.pem"
	ClientLifetime = 30 * time.Hour
	maxSignerFile  = 16 << 10
)

type Authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func Initialize(dir string) (*Authority, error) {
	dir = filepath.Clean(dir)
	if err := os.Mkdir(dir, 0700); errors.Is(err, os.ErrExist) {
		return Load(dir)
	} else if err != nil {
		return nil, err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Aquaflux player client CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.AddDate(5, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}

	file, err := os.CreateTemp(dir, ".signer-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())

	err = pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err == nil {
		err = pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	}

	if err == nil {
		err = file.Sync()
	}

	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}

	if err = os.Rename(file.Name(), filepath.Join(dir, signerFile)); err != nil {
		return nil, err
	}

	for _, path := range []string{dir, filepath.Dir(dir)} {
		d, err := os.Open(path)
		if err != nil {
			return nil, err
		}

		if err := errors.Join(d.Sync(), d.Close()); err != nil {
			return nil, err
		}
	}

	return Load(dir)
}

func Load(dir string) (*Authority, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("signer directory: %w", err)
	}

	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("signer requires a private directory")
	}

	path := filepath.Join(dir, signerFile)

	info, err = os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("signer file: %w", err)
	}

	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("signer requires a private regular file")
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errors.New("signer file changed during load")
	}

	data, err := io.ReadAll(io.LimitReader(file, maxSignerFile+1))
	if err != nil {
		return nil, err
	}

	return ParseAuthority(data)
}

// ParseAuthority validates a persisted player signer without opening a path.
// Host initialization uses this after reading through a confined directory.
func ParseAuthority(data []byte) (*Authority, error) {
	if len(data) > maxSignerFile || bytes.Count(data, []byte("-----BEGIN ")) != 2 ||
		!bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, errors.New("invalid signer file")
	}

	certPEM, rest := pem.Decode(data)

	keyPEM, rest := pem.Decode(rest)
	if certPEM == nil ||
		certPEM.Type != "CERTIFICATE" ||
		len(certPEM.Headers) != 0 ||
		keyPEM == nil ||
		keyPEM.Type != "PRIVATE KEY" ||
		len(keyPEM.Headers) != 0 ||
		len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid signer PEM")
	}

	cert, err := x509.ParseCertificate(certPEM.Bytes)
	if err != nil ||
		!cert.IsCA ||
		!cert.BasicConstraintsValid ||
		cert.KeyUsage != x509.KeyUsageCertSign ||
		time.Now().Before(cert.NotBefore) ||
		!time.Now().Before(cert.NotAfter) ||
		!bytes.Equal(cert.RawIssuer, cert.RawSubject) ||
		cert.CheckSignatureFrom(cert) != nil {
		return nil, errors.New("invalid signer certificate")
	}

	parsed, err := x509.ParsePKCS8PrivateKey(keyPEM.Bytes)

	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() || !key.PublicKey.Equal(cert.PublicKey) {
		return nil, errors.New("invalid or mismatched signer key")
	}

	return &Authority{cert: cert, key: key}, nil
}

func (a *Authority) CertificatePEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
}

func (a *Authority) IssueClient(
	ctx context.Context,
	csrPEM string,
	registrationUID types.UID,
) (*Identity, error) {
	id := DeriveIdentity(registrationUID)
	if id.Username == "" {
		return nil, errors.New("invalid registration UID")
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	csr, err := ParseCSR(csrPEM)
	if err != nil {
		return nil, err
	}

	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}

	now := time.Now()

	expiry := now.Add(ClientLifetime)
	if now.Before(a.cert.NotBefore) || expiry.After(a.cert.NotAfter) {
		return nil, errors.New("signer cannot cover client certificate lifetime")
	}

	leaf := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: id.Username},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              expiry,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	der, err := x509.CreateCertificate(rand.Reader, leaf, a.cert, csr.PublicKey, a.key)
	if err != nil {
		return nil, err
	}

	id.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return &id, nil
}

func serialNumber() (*big.Int, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}

	return n.Add(n, big.NewInt(1)), nil
}

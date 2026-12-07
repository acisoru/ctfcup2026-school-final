package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
)

const (
	MaxCSRPEM = 8 << 10
	maxCSRDER = 6 << 10
)

var ErrInvalidCSR = errors.New("invalid or unsupported PKCS#10 request")

func ParseCSR(input string) (*x509.CertificateRequest, error) {
	if len(input) == 0 || len(input) > MaxCSRPEM {
		return nil, ErrInvalidCSR
	}

	input = strings.TrimSpace(input)
	if !strings.HasPrefix(input, "-----BEGIN CERTIFICATE REQUEST-----") ||
		strings.Count(input, "-----BEGIN ") != 1 {
		return nil, ErrInvalidCSR
	}

	block, rest := pem.Decode([]byte(input))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(block.Headers) != 0 ||
		len(rest) != 0 || len(block.Bytes) > maxCSRDER {
		return nil, ErrInvalidCSR
	}

	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, ErrInvalidCSR
	}

	switch key := csr.PublicKey.(type) {
	case *rsa.PublicKey:
		if key.N.BitLen() < 3072 {
			return nil, ErrInvalidCSR
		}
	case *ecdsa.PublicKey:
		if key.Curve != elliptic.P256() && key.Curve != elliptic.P384() {
			return nil, ErrInvalidCSR
		}
	default:
		return nil, ErrInvalidCSR
	}

	if err := csr.CheckSignature(); err != nil {
		return nil, ErrInvalidCSR
	}

	return csr, nil
}

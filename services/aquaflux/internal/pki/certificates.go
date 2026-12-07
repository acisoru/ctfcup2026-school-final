package pki

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"time"
)

type keyPair struct {
	cert *x509.Certificate
	key  crypto.Signer
	pem  []byte
}

type certificate struct {
	name, authority string
	subject         pkix.Name
	usage           []x509.ExtKeyUsage
	dns             []string
	ips             []net.IP
}

func certificates(container bool, hostname string) []certificate {
	server, component := "server", "component"
	if container {
		server, component = "client", "client"
	}

	serving, client := []x509.ExtKeyUsage{
		x509.ExtKeyUsageServerAuth,
	}, []x509.ExtKeyUsage{
		x509.ExtKeyUsageClientAuth,
	}
	both := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
	loopback := []net.IP{net.ParseIP("127.0.0.1")}

	apiDNS, apiIPs := []string{"localhost"}, slices.Clone(loopback)
	if ip := net.ParseIP(hostname); ip != nil {
		apiIPs = append(apiIPs, ip)
	} else {
		apiDNS = append(apiDNS, hostname)
	}

	etcdServing := serving

	etcdAuthority := server
	if container {
		etcdServing, etcdAuthority = both, "etcd"
	}

	result := []certificate{
		{
			name:      "etcd-server",
			authority: etcdAuthority,
			usage:     etcdServing,
			dns:       []string{"localhost"},
			ips:       loopback,
		},
		{name: "etcd-client", authority: "etcd", usage: client},
		{name: "apiserver", authority: server, usage: serving, dns: apiDNS, ips: apiIPs},
		{
			name:      "bootstrap",
			authority: component,
			usage:     client,
			subject:   pkix.Name{CommonName: "bootstrap", Organization: []string{"system:masters"}},
		},
		{
			name:      "enrollment",
			authority: component,
			usage:     client,
			subject:   pkix.Name{CommonName: "aquaflux-enrollment"},
		},
		{name: "admission", authority: server, usage: serving, ips: loopback},
		{name: "conversion", authority: server, usage: serving, ips: loopback},
		{name: "enrollment-webhook", authority: server, usage: serving, ips: loopback},
		{
			name:      "controller",
			authority: component,
			usage:     client,
			subject: pkix.Name{
				CommonName:   "system:kube-controller-manager",
				Organization: []string{"system:authenticated"},
			},
		},
	}
	if !container {
		result = append(
			result,
			certificate{
				name:      "etcd-peer",
				authority: "etcd",
				usage:     both,
				dns:       []string{"localhost"},
				ips:       loopback,
			},
			certificate{
				name:      "controller-server",
				authority: server,
				usage:     serving,
				dns:       []string{"localhost"},
				ips:       loopback,
			},
		)
	}

	for i := range result {
		if result[i].subject.CommonName == "" {
			result[i].subject.CommonName = result[i].name
		}
	}

	return result
}

func parsePair(certPEM, keyPEM []byte) (*keyPair, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, errors.New("invalid or mismatched certificate and private key")
	}

	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}

	key, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, errors.New("unsupported private key")
	}

	return &keyPair{
		cert,
		key,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}),
	}, nil
}

func serialNumber() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

func createPair(
	template *x509.Certificate,
	authority *keyPair,
	bits int,
) (*keyPair, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, nil, err
	}

	template.SerialNumber, err = serialNumber()
	if err != nil {
		return nil, nil, err
	}

	parent, signer := template, crypto.Signer(key)
	if authority != nil {
		parent, signer = authority.cert, authority.key
	}

	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		return nil, nil, err
	}

	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	pair, err := parsePair(certPEM, keyPEM)
	return pair, keyPEM, err
}

func validCertificate(pair *keyPair, spec certificate, authority *keyPair, now time.Time) bool {
	if pair.cert.Subject.String() != spec.subject.String() {
		return false
	}

	roots := x509.NewCertPool()
	roots.AddCert(authority.cert)

	for _, usage := range spec.usage {
		if _, err := pair.cert.Verify(
			x509.VerifyOptions{
				Roots:       roots,
				CurrentTime: now,
				KeyUsages:   []x509.ExtKeyUsage{usage},
			},
		); err != nil {
			return false
		}
	}

	for _, hostname := range spec.dns {
		if pair.cert.VerifyHostname(hostname) != nil {
			return false
		}
	}

	for _, ip := range spec.ips {
		if pair.cert.VerifyHostname(ip.String()) != nil {
			return false
		}
	}

	return true
}

func validAuthority(pair *keyPair, now time.Time) error {
	c := pair.cert
	if !c.IsCA || !c.BasicConstraintsValid || c.KeyUsage&x509.KeyUsageCertSign == 0 ||
		c.CheckSignatureFrom(c) != nil {
		return errors.New("invalid self-signed authority")
	}

	if now.Before(c.NotBefore) || !now.Before(c.NotAfter) {
		return fmt.Errorf("authority is outside its validity period")
	}

	return nil
}

package pki

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

type Config struct {
	Dir, StateDir, Endpoint string
	Container               bool
	Root, Service, Issuer   Owner
}

type initializer struct {
	Config
	now time.Time
}

func Initialize(config Config) error {
	u, err := url.Parse(config.Endpoint)
	if err != nil ||
		u.Scheme != "https" ||
		u.Hostname() == "" ||
		u.User != nil ||
		(u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		u.Fragment != "" {
		return errors.New("endpoint must be an HTTPS origin")
	}

	if !filepath.IsAbs(config.Dir) || !filepath.IsAbs(config.StateDir) {
		return errors.New("PKI and state directories must be absolute paths")
	}

	i := initializer{Config: config, now: time.Now()}

	directoryOwner, directoryMode := Owner{config.Root.UID, config.Service.GID}, os.FileMode(0o751)
	if config.Container {
		directoryOwner, directoryMode = config.Service, 0o750
	}

	if err := ensureDirectory(config.Dir, directoryMode, directoryOwner); err != nil {
		return err
	}

	server, component := "server", "component"

	names := []string{"etcd", server, component}
	if config.Container {
		server, component, names = "client", "client", []string{"etcd", "client"}
	}

	authorities := map[string]*keyPair{}

	for _, name := range names {
		pair, err := i.ensurePair(name+"-ca", nil, nil)
		if err != nil {
			return fmt.Errorf("%s authority: %w", name, err)
		}

		authorities[name] = pair
	}

	for _, spec := range certificates(config.Container, u.Hostname()) {
		if _, err := i.ensurePair(spec.name, &spec, authorities[spec.authority]); err != nil {
			return fmt.Errorf("%s certificate: %w", spec.name, err)
		}
	}

	if err := i.serviceAccountKey(); err != nil {
		return fmt.Errorf("service-account signing key: %w", err)
	}

	playerCA, err := i.playerSigner()
	if err != nil {
		return fmt.Errorf("player signer: %w", err)
	}

	bundle := append(append([]byte{}, authorities[component].pem...), playerCA...)
	if err := writeFile(
		filepath.Join(config.Dir, "client-ca.crt"),
		bundle,
		0o644,
		i.publicOwner(),
	); err != nil {
		return err
	}

	return i.kubeconfig(server)
}

func (i initializer) publicOwner() Owner {
	if i.Container {
		return i.Service
	}

	return i.Root
}

func (i initializer) keyPermissions(name string) (os.FileMode, Owner) {
	if i.Container {
		if strings.HasSuffix(name, "-ca") {
			return 0o640, Owner{i.Root.UID, i.Service.GID}
		}

		return 0o640, i.Service
	}

	if strings.HasSuffix(name, "-ca") {
		return 0o600, i.Root
	}

	if name == "bootstrap" {
		return 0o640, Owner{i.Root.UID, i.Issuer.GID}
	}

	return 0o640, Owner{i.Root.UID, i.Service.GID}
}

func (i initializer) ensurePair(
	name string,
	spec *certificate,
	authority *keyPair,
) (*keyPair, error) {
	certPath, keyPath := filepath.Join(i.Dir, name+".crt"), filepath.Join(i.Dir, name+".key")

	certPEM, haveCert, err := readFile(certPath)
	if err != nil {
		return nil, err
	}

	keyPEM, haveKey, err := readFile(keyPath)
	if err != nil {
		return nil, err
	}

	pair, parseErr := parsePair(certPEM, keyPEM)

	valid := parseErr == nil
	if spec == nil && (haveCert || haveKey) {
		if parseErr != nil {
			return nil, errors.New(
				"existing CA pair is incomplete or mismatched; restore its certificate and key",
			)
		}

		if err := validAuthority(pair, i.now); err != nil {
			return nil, err
		}
	} else if spec != nil {
		valid = valid && validCertificate(pair, *spec, authority, i.now)
	}

	mode, owner := i.keyPermissions(name)
	if !valid {
		template := &x509.Certificate{
			NotBefore:             i.now.Add(-time.Minute),
			NotAfter:              i.now.Add(3650 * 24 * time.Hour),
			Subject:               pkix.Name{CommonName: "aquaflux-" + name},
			IsCA:                  true,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		}

		bits := 3072
		if spec != nil {
			bits = 2048
			template.Subject, template.IsCA = spec.subject, false
			template.NotAfter = i.now.Add(825 * 24 * time.Hour)
			template.KeyUsage = x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
			template.ExtKeyUsage, template.DNSNames, template.IPAddresses = spec.usage, spec.dns, spec.ips
		}

		pair, keyPEM, err = createPair(template, authority, bits)
		if err != nil {
			return nil, err
		}

		if err := writeFile(keyPath, keyPEM, mode, owner); err != nil {
			return nil, err
		}

		if err := writeFile(certPath, pair.pem, 0o644, i.publicOwner()); err != nil {
			return nil, err
		}
	} else {
		if err := setPermissions(keyPath, mode, owner); err != nil {
			return nil, err
		}

		if err := setPermissions(certPath, 0o644, i.publicOwner()); err != nil {
			return nil, err
		}
	}

	return pair, nil
}

func (i initializer) serviceAccountKey() error {
	path := filepath.Join(i.Dir, "service-account.key")

	data, exists, err := readFile(path)
	if err != nil {
		return err
	}

	var key crypto.Signer

	if exists {
		block, _ := pem.Decode(data)
		if block == nil {
			return errors.New("invalid private key PEM")
		}

		var parsed any

		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		}

		var ok bool

		key, ok = parsed.(crypto.Signer)
		if err != nil || !ok {
			return errors.New("invalid signing key")
		}
	} else {
		if _, publicExists, err := readFile(
			filepath.Join(i.Dir, "service-account.pub"),
		); err != nil {
			return err
		} else if publicExists {
			return errors.New("private key is missing while its public key exists")
		}

		key, err = rsa.GenerateKey(rand.Reader, 3072)
		if err != nil {
			return err
		}

		encoded, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}

		data = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	}

	mode, owner := i.keyPermissions("service-account")
	if err := writeFile(path, data, mode, owner); err != nil {
		return err
	}

	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return err
	}

	return writeFile(
		filepath.Join(i.Dir, "service-account.pub"),
		pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}),
		0o644,
		i.publicOwner(),
	)
}

func (i initializer) playerSigner() ([]byte, error) {
	if _, err := os.Lstat(i.StateDir); errors.Is(err, os.ErrNotExist) {
		if err := ensureDirectory(i.StateDir, 0o750, i.Service); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	stateRoot, err := os.OpenRoot(i.StateDir)
	if err != nil {
		return nil, err
	}
	defer stateRoot.Close()

	if err := stateRoot.Mkdir("pki", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}

	parent, err := stateRoot.OpenRoot("pki")
	if err != nil {
		return nil, err
	}
	defer parent.Close()

	parentDirectory, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer parentDirectory.Close()

	if err := parentDirectory.Chown(i.Service.UID, i.Service.GID); err != nil {
		return nil, err
	}

	if err := parentDirectory.Chmod(0o700); err != nil {
		return nil, err
	}

	if err := parent.Mkdir("player-signer", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}

	root, err := parent.OpenRoot("player-signer")
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.OpenFile("signer.pem", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		staging, createErr := os.MkdirTemp("", "aquaflux-signer-*")
		if createErr != nil {
			return nil, createErr
		}
		defer os.RemoveAll(staging)

		if _, err := identity.Initialize(filepath.Join(staging, "signer")); err != nil {
			return nil, err
		}

		data, _, readErr := readFile(filepath.Join(staging, "signer/signer.pem"))
		if readErr != nil {
			return nil, readErr
		}

		name := ".signer-" + rand.Text()

		out, createErr := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if createErr != nil {
			return nil, createErr
		}
		defer root.Remove(name)
		defer out.Close()

		if _, err := out.Write(data); err != nil {
			return nil, err
		}

		if err := out.Sync(); err != nil {
			return nil, err
		}

		if err := out.Close(); err != nil {
			return nil, err
		}

		if err := root.Rename(name, "signer.pem"); err != nil {
			return nil, err
		}

		f, err = root.OpenFile("signer.pem", os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	}

	if err != nil {
		return nil, err
	}

	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 ||
		info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("player signer must be a private regular file with one link")
	}

	data, err := io.ReadAll(io.LimitReader(f, 16<<10+1))
	if err != nil {
		return nil, err
	}

	signer, err := identity.ParseAuthority(data)
	if err != nil {
		return nil, err
	}

	if err := f.Chown(i.Service.UID, i.Service.GID); err != nil {
		return nil, err
	}

	if err := f.Chmod(0o600); err != nil {
		return nil, err
	}

	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()

	if err := directory.Chown(i.Service.UID, i.Service.GID); err != nil {
		return nil, err
	}

	if err := directory.Chmod(0o700); err != nil {
		return nil, err
	}

	return signer.CertificatePEM(), nil
}

func (i initializer) kubeconfig(server string) error {
	encoded := func(name string) (string, error) {
		data, _, err := readFile(filepath.Join(i.Dir, name))
		return base64.StdEncoding.EncodeToString(data), err
	}
	values := make([]string, 3)

	for index, name := range []string{server + "-ca.crt", "controller.crt", "controller.key"} {
		value, err := encoded(name)
		if err != nil {
			return err
		}

		values[index] = value
	}

	config := kube.Manifest{
		"apiVersion":      "v1",
		"kind":            "Config",
		"current-context": "aquaflux",
		"clusters": []any{
			kube.Manifest{
				"name": "aquaflux",
				"cluster": kube.Manifest{
					"server":                     "https://127.0.0.1:6443",
					"certificate-authority-data": values[0],
				},
			},
		},
		"users": []any{
			kube.Manifest{
				"name": "system:kube-controller-manager",
				"user": kube.Manifest{
					"client-certificate-data": values[1],
					"client-key-data":         values[2],
				},
			},
		},
		"contexts": []any{
			kube.Manifest{
				"name": "aquaflux",
				"context": kube.Manifest{
					"cluster": "aquaflux",
					"user":    "system:kube-controller-manager",
				},
			},
		},
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}

	path := filepath.Join(i.Dir, "controller.kubeconfig")

	current, _, err := readFile(path)
	if err != nil {
		return err
	}

	var old, desired any
	if json.Unmarshal(current, &old) == nil && json.Unmarshal(data, &desired) == nil &&
		reflect.DeepEqual(old, desired) {
		data = current
	}

	owner := Owner{i.Root.UID, i.Service.GID}
	if i.Container {
		owner = i.Service
	}

	return writeFile(path, data, 0o640, owner)
}

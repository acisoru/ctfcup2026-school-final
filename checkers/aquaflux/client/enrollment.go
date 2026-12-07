package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"net/http"
	"strings"
)

func randomHex() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validToken(token string) bool {
	if len(token) != 32 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil && token == strings.ToLower(token)
}

func (c *Client) Enroll(ctx context.Context) (Credentials, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Credentials{}, fail(ErrInternal, "could not generate enrollment key")
	}

	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return Credentials{}, fail(ErrInternal, "could not generate enrollment CSR")
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Credentials{}, fail(ErrInternal, "could not encode enrollment key")
	}

	privatePEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	csr := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
	name := "registration-" + randomHex()

	request := newObject[RegistrationSpec, RegistrationStatus]("Registration", EnrollmentNamespace, name, RegistrationSpec{CSR: csr})
	path := collection(V1, EnrollmentNamespace, "registrations")
	objectPath := path + "/" + name
	ref := ObjectReference{EnrollmentNamespace, name}

	var creds Credentials
	var uid string
	create := true
	err = c.poll(ctx, "enrollment", func(ctx context.Context) (bool, error) {
		var reg Registration
		var err, postForbidden error

		if create {
			create = false
			err = c.do(ctx, http.MethodPost, path, "application/json", request, &reg)
			if transient(err) || hasStatus(err, http.StatusConflict) {
				return false, nil
			}

			if hasStatus(err, http.StatusForbidden) {
				postForbidden = err
				err = readObject(ctx, c, objectPath, V1, "Registration", ref, &reg)
				if ctx.Err() != nil {
					return false, nil
				}
			}
		} else {
			err = readObject(ctx, c, objectPath, V1, "Registration", ref, &reg)
			if hasStatus(err, http.StatusNotFound) {
				create = uid == ""
				return false, nil
			}
			if transient(err) {
				return false, nil
			}
		}

		validIdentity := err == nil &&
			matches(reg, V1, "Registration", ref) &&
			reg.Spec.CSR == csr &&
			validToken(strings.ReplaceAll(reg.Metadata.UID, "-", "")) &&
			(uid == "" || reg.Metadata.UID == uid)

		if !validIdentity && postForbidden != nil {
			return false, operationError("enrollment", postForbidden)
		}
		if err != nil {
			return false, operationError("enrollment", err)
		}
		if !validIdentity {
			return false, fail(ErrMumble, "registration identity or stored CSR changed")
		}

		uid = reg.Metadata.UID
		if reg.Status == nil {
			return false, nil
		}

		for _, condition := range reg.Status.Conditions {
			if condition.Type != "Ready" || condition.Status != "True" {
				continue
			}

			suffix := strings.ReplaceAll(uid, "-", "")
			username, namespace := "operator-"+suffix, "tenant-"+suffix
			if reg.Status.OperatorRef != username || reg.Status.Namespace != namespace {
				return false, fail(ErrMumble, "unexpected enrolled tenant identity")
			}

			creds = Credentials{Username: username, Namespace: namespace, PrivateKey: privatePEM, Certificate: reg.Status.Certificate}
			if _, ok := credentialPair(creds); !ok {
				return false, fail(ErrMumble, "issued client certificate does not match enrollment")
			}
			return true, nil
		}
		return false, nil
	})

	if err != nil {
		return Credentials{}, err
	}
	return creds, nil
}

package bootstrap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/conversion"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

const (
	registrations = "/apis/water.aquaflux.ctf/v1/namespaces/" + enrollment.Namespace + "/registrations"
	webhookAPI    = "/apis/admissionregistration.k8s.io/v1/validatingwebhookconfigurations"
)

func Prepare(
	ctx context.Context,
	api *kube.Client,
	crdDir, rbacDir string,
	registrationLimit int,
	conversionEndpoint string,
	conversionCA ...[]byte,
) error {
	if registrationLimit < 1 || registrationLimit > 1000000 {
		return errors.New("registration limit must be between 1 and 1000000")
	}

	if err := InstallCRDs(ctx, api, crdDir); err != nil {
		return err
	}

	if len(conversionCA) > 1 {
		return errors.New("expected at most one conversion CA bundle")
	}

	if len(conversionCA) == 1 {
		if err := ReconcileReportConversionTrust(
			ctx,
			api,
			conversionEndpoint+conversion.Path,
			conversionCA[0],
		); err != nil {
			return fmt.Errorf("reconcile report conversion trust: %w", err)
		}
	}

	if err := installWriterBindingGuard(ctx, api); err != nil {
		return fmt.Errorf("profile writer binding guard: %w", err)
	}

	if err := installRBAC(ctx, api, rbacDir); err != nil {
		return err
	}

	if err := installQuota(ctx, api, registrationLimit); err != nil {
		return fmt.Errorf("registration quota not ready: %w", err)
	}

	if err := installTelemetry(ctx, api); err != nil {
		return err
	}

	return checkReportRoutes(ctx, api)
}

func checkReportRoutes(ctx context.Context, api *kube.Client) error {
	for _, version := range []string{"v1", "v1beta1"} {
		path := "/apis/water.aquaflux.ctf/" + version + "/namespaces/" + enrollment.PublicNamespace + "/labreports?limit=1"
		if err := api.Do(ctx, http.MethodGet, path, nil, nil); err != nil {
			return fmt.Errorf("LabReport %s route: %w", version, err)
		}
	}

	return nil
}

func ActivateEnrollment(ctx context.Context, api *kube.Client, webhookURL string, ca []byte) error {
	u, err := url.Parse(webhookURL)
	if err != nil ||
		u.Scheme != "https" ||
		u.Hostname() != "127.0.0.1" ||
		u.Port() == "" ||
		u.Path != enrollment.AdmissionPath ||
		u.RawPath != "" ||
		u.RawQuery != "" ||
		u.ForceQuery ||
		u.Fragment != "" ||
		u.User != nil {
		return errors.New("expected loopback HTTPS enrollment webhook URL")
	}

	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		return errors.New("invalid webhook listen address")
	}

	if err := checkReportRoutes(ctx, api); err != nil {
		return err
	}

	if quota, err := readQuota(ctx, api); err != nil || !quota.ready() {
		return errors.Join(errors.New("registration quota not ready"), err)
	}

	if err := checkRegistrationRole(ctx, api); err != nil {
		return err
	}

	health, err := kube.New("https://"+u.Host, ca, nil, nil)
	if err != nil {
		return err
	}
	defer health.Close()

	if err := health.Do(ctx, http.MethodGet, "/readyz", nil, nil); err != nil {
		return fmt.Errorf("enrollment serving TLS not ready: %w", err)
	}

	if err := checkQuotaEnforcement(ctx, api); err != nil {
		return fmt.Errorf("registration quota enforcement: %w", err)
	}

	const name = "aquaflux-registration"

	obj := kube.Manifest{
		"apiVersion": "admissionregistration.k8s.io/v1",
		"kind":       "ValidatingWebhookConfiguration",
		"metadata": kube.Manifest{
			"name": name,
		},
		"webhooks": []any{kube.Manifest{
			"name":                    "registrations.water.aquaflux.ctf",
			"admissionReviewVersions": []any{"v1"},
			"clientConfig": kube.Manifest{
				"url":      webhookURL,
				"caBundle": base64.StdEncoding.EncodeToString(ca),
			},
			"failurePolicy":     "Fail",
			"matchPolicy":       "Exact",
			"sideEffects":       "None",
			"timeoutSeconds":    float64(3),
			"namespaceSelector": kube.Manifest{},
			"objectSelector":    kube.Manifest{},
			"rules": []any{kube.Manifest{
				"operations":  []any{"CREATE", "UPDATE"},
				"apiGroups":   []any{"water.aquaflux.ctf"},
				"apiVersions": []any{"v1"},
				"resources":   []any{"registrations"},
				"scope":       "Namespaced",
			}},
		}},
	}

	if err := ensureManifest(ctx, api, webhookAPI, name, obj); err != nil {
		return err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return err
	}

	csr := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))

	const bindingName = "aquaflux-anonymous-registration"

	binding := kube.Manifest{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "RoleBinding",
		"metadata": kube.Manifest{
			"name":      bindingName,
			"namespace": enrollment.Namespace,
		},
		"roleRef": kube.Manifest{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "Role",
			"name":     "aquaflux-registration-client",
		},
		"subjects": []any{kube.Manifest{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "User",
			"name":     "system:anonymous",
		}},
	}

	if err := wait(ctx, func(ctx context.Context) (bool, error) {
		probe := kube.Manifest{
			"apiVersion": "water.aquaflux.ctf/v1",
			"kind":       "Registration",
			"metadata": kube.Manifest{
				"namespace": enrollment.Namespace,
				"name":      "bootstrap-probe-" + strings.ToLower(rand.Text()),
			},
			"spec": kube.Manifest{"csr": "not a signed PKCS#10 request"},
		}

		path := registrations + "?dryRun=All"
		if err := api.Do(
			ctx,
			http.MethodPost,
			path,
			probe,
			nil,
		); !kube.IsStatus(
			err,
			http.StatusUnprocessableEntity,
		) {
			if kube.IsStatus(err, http.StatusForbidden) ||
				kube.IsStatus(err, http.StatusUnauthorized) {
				return false, err
			}

			return false, nil
		}

		probe["spec"] = kube.Manifest{"csr": csr}

		if err := api.Do(ctx, http.MethodPost, path, probe, nil); err != nil {
			if kube.IsStatus(err, http.StatusInternalServerError) {
				return false, nil
			}

			if kube.IsStatus(err, http.StatusForbidden) {
				if quota, readErr := readQuota(ctx, api); readErr == nil && quota.full() {
					return true, checkManifest(ctx, api, registrationRoles, bindingName, binding)
				}
			}

			return false, err
		}

		return true, nil
	}); err != nil {
		return fmt.Errorf("registration admission not ready: %w", err)
	}

	return ensureManifest(ctx, api, registrationRoles, bindingName, binding)
}

func checkRegistrationRole(ctx context.Context, api *kube.Client) error {
	const name = "aquaflux-registration-client"

	role := kube.Manifest{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "Role",
		"metadata": kube.Manifest{
			"name":      name,
			"namespace": enrollment.Namespace,
		},
		"rules": []any{kube.Manifest{
			"apiGroups": []any{"water.aquaflux.ctf"},
			"resources": []any{"registrations"},
			"verbs":     []any{"create", "get"},
		}},
	}

	return checkManifest(ctx, api, rbacAPI+"/namespaces/"+enrollment.Namespace+"/roles", name, role)
}

func wait(ctx context.Context, probe func(context.Context) (bool, error)) error {
	return waitFor(ctx, 30*time.Second, probe)
}

func waitFor(
	ctx context.Context,
	timeout time.Duration,
	probe func(context.Context) (bool, error),
) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	for {
		done, err := probe(ctx)
		if err != nil {
			return err
		}

		if done {
			return nil
		}

		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

package bootstrap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/conversion"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/policy"
)

const (
	admissionName = "aquaflux-resources"
	mutatingAPI   = "/apis/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations"
)

func localOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}

	host, port, err := net.SplitHostPort(u.Host)
	n, numberErr := strconv.ParseUint(port, 10, 16)
	return err == nil && numberErr == nil && n != 0 && host == "127.0.0.1"
}

func ActivateAdmission(
	ctx context.Context,
	api *kube.Client,
	origin string,
	ca []byte,
	conversionOrigin string,
	conversionCA []byte,
) error {
	if !localOrigin(origin) {
		return errors.New("expected loopback HTTPS admission origin")
	}

	health, err := kube.New(origin, ca, nil, nil)
	if err != nil {
		return err
	}

	defer health.Close()

	if err := health.Do(ctx, http.MethodGet, "/readyz", nil, nil); err != nil {
		return errors.New("resource webhook serving TLS not ready")
	}

	if err := checkConversion(ctx, conversionOrigin, conversionCA); err != nil {
		return err
	}

	rule := func(versions, operations, resources []any) kube.Manifest {
		return kube.Manifest{
			"apiGroups":   []any{water.GroupVersion.Group},
			"apiVersions": versions,
			"operations":  operations,
			"resources":   resources,
			"scope":       "Namespaced",
		}
	}

	both := []any{"v1", "v1beta1"}
	v1 := []any{"v1"}
	writes := []any{"CREATE", "UPDATE"}
	updates := []any{"UPDATE"}
	config := func(kind, prefix, path string, rules ...any) kube.Manifest {
		webhook := kube.Manifest{
			"name":                    prefix + ".water.aquaflux.ctf",
			"admissionReviewVersions": []any{"v1"},
			"clientConfig": kube.Manifest{
				"url":      origin + path,
				"caBundle": base64.StdEncoding.EncodeToString(ca),
			},
			"failurePolicy":     "Fail",
			"matchPolicy":       "Exact",
			"sideEffects":       "None",
			"timeoutSeconds":    float64(3),
			"namespaceSelector": kube.Manifest{},
			"objectSelector":    kube.Manifest{},
			"rules":             rules,
		}

		if kind == "MutatingWebhookConfiguration" {
			webhook["reinvocationPolicy"] = "Never"
		}

		return kube.Manifest{
			"apiVersion": "admissionregistration.k8s.io/v1",
			"kind":       kind,
			"metadata":   kube.Manifest{"name": admissionName},
			"webhooks":   []any{webhook},
		}
	}

	validate := config(
		"ValidatingWebhookConfiguration",
		"validate-resources",
		lab.ValidatePath,
		rule(both, writes, []any{"labreports"}),
		rule(both, updates, []any{"labreports/status"}),
		rule(v1, writes, []any{"watersamples", "accessprofiles", "reportexports"}),
		rule(
			v1,
			updates,
			[]any{"watersamples/status", "accessprofiles/status", "reportexports/status"},
		),
	)

	const probeName = "aquaflux-writer-admission-probe"

	nativeRule := func(resource, scope string) kube.Manifest {
		return kube.Manifest{
			"apiGroups":   []any{"rbac.authorization.k8s.io"},
			"apiVersions": v1,
			"operations":  []any{"CREATE", "UPDATE", "DELETE"},
			"resources":   []any{resource}, "scope": scope}
	}

	guard := config("ValidatingWebhookConfiguration", "validate-profile-rbac", lab.ValidatePath,
		nativeRule("clusterroles", "Cluster"),
		nativeRule("rolebindings", "Namespaced"),
	)["webhooks"].([]any)[0].(kube.Manifest)

	guard["matchConditions"] = []any{kube.Manifest{
		"name": "policy-writer",
		"expression": fmt.Sprintf(
			"request.userInfo.username.startsWith('system:serviceaccount:') && request.userInfo.username.endsWith(':%s') || (request.operation == 'CREATE' && object != null && has(object.metadata.name) && object.metadata.name == '%s')",
			identity.PolicyAccount,
			probeName,
		),
	}}

	cleanupRule := func(group, resource, scope string) kube.Manifest {
		return kube.Manifest{
			"apiGroups":   []any{group},
			"apiVersions": v1,
			"operations":  []any{"DELETE"},
			"resources":   []any{resource},
			"scope":       scope,
		}
	}

	cleanup := config("ValidatingWebhookConfiguration", "validate-policy-cleanup", lab.ValidatePath,
		cleanupRule("", "namespaces", "Cluster"),
		cleanupRule(water.GroupVersion.Group, "accessprofiles", "Namespaced"),
		cleanupRule("rbac.authorization.k8s.io", "clusterroles", "Cluster"),
		cleanupRule("rbac.authorization.k8s.io", "rolebindings", "Namespaced"),
	)["webhooks"].([]any)[0].(kube.Manifest)

	cleanup["matchConditions"] = []any{kube.Manifest{
		"name": "policy-cleanup",
		"expression": "request.userInfo.username == '" + identity.PolicyCleanupUser + "' || " +
			"(has(request.name) && request.dryRun && request.resource.resource == 'clusterroles' && request.name == '" + lab.CleanupProbe + "')"}}

	validate["webhooks"] = append(validate["webhooks"].([]any), guard, cleanup)
	mutate := config("MutatingWebhookConfiguration", "mutate-resources", lab.MutatePath,
		rule(both, writes, []any{"labreports"}),
		rule(both, updates, []any{"labreports/status"}),
		rule(v1, []any{"CREATE"}, []any{"reportexports"}))

	if err := ensureManifest(ctx, api, webhookAPI, admissionName, validate); err != nil {
		return fmt.Errorf("install validating admission: %w", err)
	}

	if err := ensureManifest(ctx, api, mutatingAPI, admissionName, mutate); err != nil {
		return fmt.Errorf("install mutating admission: %w", err)
	}

	if err := installConversion(
		ctx,
		api,
		conversionOrigin+conversion.Path,
		conversionCA,
	); err != nil {
		return fmt.Errorf("install report conversion: %w", err)
	}

	if err := wait(ctx, func(ctx context.Context) (bool, error) {
		nativeProbe := kube.Manifest{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "ClusterRole",
			"metadata":   kube.Manifest{"name": probeName},
		}

		var guardStatus *kube.StatusError

		err := api.Do(ctx, http.MethodPost, rbacAPI+"/clusterroles?dryRun=All", nativeProbe, nil)
		if !errors.As(err, &guardStatus) ||
			guardStatus.Code != http.StatusForbidden ||
			!strings.Contains(guardStatus.Message, policy.OutsideRBACScope) {
			return false, nil
		}

		err = api.Do(
			ctx,
			http.MethodDelete,
			rbacAPI+"/clusterroles/"+lab.CleanupProbe+"?dryRun=All",
			nil,
			nil,
		)
		if !errors.As(err, &guardStatus) ||
			guardStatus.Code != http.StatusForbidden ||
			!strings.Contains(guardStatus.Message, lab.CleanupDenied) {
			return false, nil
		}

		prefix := "/apis/" + water.GroupVersion.String() + "/namespaces/" + enrollment.PublicNamespace + "/"
		probe := func(kind string, spec kube.Manifest) kube.Manifest {
			return kube.Manifest{
				"apiVersion": water.GroupVersion.String(),
				"kind":       kind,
				"metadata": kube.Manifest{
					"namespace":    enrollment.PublicNamespace,
					"generateName": "aquaflux-probe-",
				},
				"spec": spec,
			}
		}
		report := probe("LabReport", kube.Manifest{
			"sampleRef":    "aquaflux-bootstrap-missing-sample",
			"privateNotes": "",
			"submitted":    true,
		})

		var status *kube.StatusError

		err = api.Do(ctx, http.MethodPost, prefix+"labreports?dryRun=All", report, nil)
		if !errors.As(err, &status) || status.Code != http.StatusNotFound ||
			!strings.Contains(status.Message, lab.MissingSample) {
			return false, nil
		}

		status = nil
		profile := probe("AccessProfile", kube.Manifest{
			"rules": []any{kube.Manifest{
				"apiGroups": []string{water.GroupVersion.Group},
				"resources": []string{"labreports"},
				"verbs":     []string{"get"},
			}},
			"subjects": []any{kube.Manifest{
				"kind":     "User",
				"apiGroup": "rbac.authorization.k8s.io",
				"name":     "operator-00000000000000000000000000000000",
			}},
		})

		err = api.Do(ctx, http.MethodPost, prefix+"accessprofiles?dryRun=All", profile, nil)
		if !errors.As(err, &status) ||
			status.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(status.Message, policy.InvalidDestination) {
			return false, nil
		}

		export := probe("ReportExport", kube.Manifest{
			"sourceRef": kube.Manifest{
				"namespace": enrollment.PublicNamespace,
				"name":      "aquaflux-probe",
			},
			"retryKey":            "bootstrap-probe",
			"includeMeasurements": false,
			"creator":             "invalid-probe-actor",
			"creatorGroups":       []string{"invalid-probe-group"},
		})

		var out water.ReportExport
		if err := api.Do(
			ctx,
			http.MethodPost,
			prefix+"reportexports?dryRun=All",
			export,
			&out,
		); err != nil {
			if kube.IsStatus(err, http.StatusUnprocessableEntity) {
				return false, nil
			}

			return false, fmt.Errorf("probe export creation: %w", err)
		}

		if out.Spec.Creator == "" ||
			out.Spec.Creator == "invalid-probe-actor" ||
			!slices.Contains(out.Spec.CreatorGroups, "system:authenticated") ||
			slices.Contains(out.Spec.CreatorGroups, "invalid-probe-group") {
			return false, nil
		}

		return true, checkReportRoutes(ctx, api)
	}); err != nil {
		return err
	}

	if err := checkNativeConversion(ctx, api); err != nil {
		return fmt.Errorf("native LabReport conversion not ready: %w", err)
	}

	writer := kube.Manifest{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "ClusterRole",
		"metadata":   kube.Manifest{"name": identity.PolicyWriter},
		"rules": []any{
			kube.Manifest{
				"apiGroups": []any{"rbac.authorization.k8s.io"},
				"resources": []any{"clusterroles"},
				"verbs":     []any{"get", "create", "update", "delete", "escalate"},
			},
			kube.Manifest{
				"apiGroups": []any{water.GroupVersion.Group},
				"resources": []any{"operators"},
				"verbs":     []any{"get"},
			},
		}}

	if err := ensureManifest(
		ctx,
		api,
		rbacAPI+"/clusterroles",
		identity.PolicyWriter,
		writer,
	); err != nil {
		return err
	}

	return installCleanupGrant(ctx, api)
}

func installCleanupGrant(ctx context.Context, api *kube.Client) error {
	const (
		group = "rbac.authorization.k8s.io"
		// The shared controller account already holds its discovery ClusterRole,
		// so the cleanup grant keeps a distinct role name.
		grant = "aquaflux-policy-cleanup"
	)

	manifest := func(kind string) kube.Manifest {
		return kube.Manifest{
			"apiVersion": group + "/v1",
			"kind":       kind,
			"metadata":   kube.Manifest{"name": grant},
		}
	}
	rule := func(group, resource string, verbs ...any) kube.Manifest {
		return kube.Manifest{
			"apiGroups": []any{group},
			"resources": []any{resource},
			"verbs":     verbs,
		}
	}

	role := manifest("ClusterRole")

	role["rules"] = []any{
		rule("", "namespaces", "get", "list", "delete"),
		rule(water.GroupVersion.Group, "operators", "get"),
		rule(water.GroupVersion.Group, "accessprofiles", "get", "list", "delete", "update"),
		rule(group, "clusterroles", "get", "list", "delete"),
		rule(group, "rolebindings", "get", "delete"),
	}
	if err := ensureManifest(
		ctx,
		api,
		rbacAPI+"/clusterroles",
		grant,
		role,
	); err != nil {
		return err
	}

	binding := manifest("ClusterRoleBinding")
	binding["roleRef"] = kube.Manifest{
		"apiGroup": group,
		"kind":     "ClusterRole",
		"name":     grant,
	}
	binding["subjects"] = []any{kube.Manifest{
		"kind":      "ServiceAccount",
		"name":      identity.PolicyCleanup,
		"namespace": lab.SystemNamespace,
	}}
	return ensureManifest(ctx, api, rbacAPI+"/clusterrolebindings", grant, binding)
}

func checkConversion(ctx context.Context, origin string, ca []byte) error {
	if !localOrigin(origin) {
		return errors.New("expected loopback HTTPS report conversion origin")
	}

	client, err := kube.New(origin, ca, nil, nil)
	if err != nil {
		return err
	}
	defer client.Close()

	const probe = "aquaflux-bootstrap-probe"

	report := &water.LabReport{
		TypeMeta: metav1.TypeMeta{
			APIVersion: water.GroupVersion.String(),
			Kind:       "LabReport",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      probe,
			Namespace: enrollment.PublicNamespace,
		},
		Spec: water.LabReportSpec{
			SampleRef: probe,
		},
	}
	in := &apiext.ConversionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: apiext.SchemeGroupVersion.String(),
			Kind:       "ConversionReview",
		},
		Request: &apiext.ConversionRequest{
			UID:               probe,
			DesiredAPIVersion: legacy.GroupVersion.String(),
			Objects:           []runtime.RawExtension{{Object: report}},
		},
	}

	var out apiext.ConversionReview
	if err := client.Do(ctx, http.MethodPost, conversion.Path, in, &out); err != nil ||
		out.TypeMeta != in.TypeMeta ||
		out.Response == nil ||
		out.Response.UID != probe ||
		out.Response.Result.Status != metav1.StatusSuccess ||
		len(out.Response.ConvertedObjects) != 1 {
		return errors.New("report conversion webhook not ready")
	}

	var converted legacy.LabReport
	if err := json.Unmarshal(out.Response.ConvertedObjects[0].Raw, &converted); err != nil ||
		converted.APIVersion != in.Request.DesiredAPIVersion || converted.Kind != report.Kind ||
		converted.Name != report.Name || converted.Namespace != report.Namespace || converted.Spec.SampleName != probe {
		return errors.New("unexpected report conversion probe result")
	}

	return nil
}

func checkNativeConversion(ctx context.Context, api *kube.Client) (err error) {
	const probe = "aquaflux-conversion-probe"

	base := "/apis/" + water.GroupVersion.String() + "/namespaces/" + lab.SystemNamespace + "/"

	var sample water.WaterSample
	if err := api.Do(ctx, http.MethodPost, base+"watersamples", &water.WaterSample{
		TypeMeta: metav1.TypeMeta{
			APIVersion: water.GroupVersion.String(),
			Kind:       "WaterSample",
		},
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: probe + "-",
			Namespace:    lab.SystemNamespace,
		},
		Spec: water.WaterSampleSpec{
			CollectedAt: metav1.Now(),
			Site:        probe,
		},
	}, &sample); err != nil {
		return fmt.Errorf("create private readiness sample: %w", err)
	}

	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		opts := &metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{
				UID: &sample.UID,
			},
		}

		if cleanupErr := api.Do(
			cleanupCtx,
			http.MethodDelete,
			base+"watersamples/"+sample.Name,
			opts,
			nil,
		); cleanupErr != nil &&
			!kube.IsStatus(cleanupErr, http.StatusNotFound) {
			err = errors.Join(err, fmt.Errorf("remove private readiness sample: %w", cleanupErr))
		}
	}()

	legacyBase := "/apis/" + legacy.GroupVersion.String() + "/namespaces/" + lab.SystemNamespace + "/"
	in := &legacy.LabReport{
		TypeMeta: metav1.TypeMeta{
			APIVersion: legacy.GroupVersion.String(),
			Kind:       "LabReport",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      sample.Name,
			Namespace: lab.SystemNamespace,
		},
		Spec: legacy.LabReportSpec{
			SampleName: sample.Name,
		},
	}

	return wait(ctx, func(ctx context.Context) (bool, error) {
		var out legacy.LabReport
		if err := api.Do(
			ctx,
			http.MethodPost,
			legacyBase+"labreports?dryRun=All",
			in,
			&out,
		); err != nil {
			if kube.IsStatus(err, http.StatusUnauthorized) ||
				kube.IsStatus(err, http.StatusForbidden) {
				return false, err
			}

			return false, nil
		}

		return out.APIVersion == in.APIVersion &&
			out.Kind == in.Kind &&
			out.Namespace == in.Namespace &&
			out.Name == in.Name &&
			out.Spec == in.Spec, nil
	})
}

func ReconcileReportConversionTrust(
	ctx context.Context,
	api *kube.Client,
	endpoint string,
	ca []byte,
) error {
	path := crdsAPI + "/labreports." + water.GroupVersion.Group

	var crd apiext.CustomResourceDefinition
	if err := api.Do(ctx, http.MethodGet, path, nil, &crd); err != nil {
		return err
	}

	live := crd.Spec.Conversion
	if crd.DeletionTimestamp == nil &&
		(live == nil || reflect.DeepEqual(live, &apiext.CustomResourceConversion{Strategy: apiext.NoneConverter})) {
		return nil
	}

	if crd.DeletionTimestamp != nil || live == nil || !managedReportConversion(live) ||
		*live.Webhook.ClientConfig.URL != endpoint {
		return fmt.Errorf("labreport CRD has unexpected conversion configuration")
	}

	if reflect.DeepEqual(live.Webhook.ClientConfig.CABundle, ca) {
		return nil
	}

	live.Webhook.ClientConfig.CABundle = ca
	return api.Do(ctx, http.MethodPut, path, &crd, nil)
}

func installConversion(ctx context.Context, api *kube.Client, endpoint string, ca []byte) error {
	path := crdsAPI + "/labreports." + water.GroupVersion.Group

	var crd apiext.CustomResourceDefinition
	if err := api.Do(ctx, http.MethodGet, path, nil, &crd); err != nil {
		return err
	}

	want := &apiext.CustomResourceConversion{
		Strategy: apiext.WebhookConverter,
		Webhook: &apiext.WebhookConversion{
			ConversionReviewVersions: []string{"v1"},
			ClientConfig: &apiext.WebhookClientConfig{
				URL:      &endpoint,
				CABundle: ca,
			},
		},
	}

	live := crd.Spec.Conversion
	if crd.DeletionTimestamp != nil || live == nil {
		return fmt.Errorf("labreport CRD has unexpected conversion configuration")
	}

	if reflect.DeepEqual(live, want) {
		return nil
	}

	if reflect.DeepEqual(live, &apiext.CustomResourceConversion{Strategy: apiext.NoneConverter}) {
		crd.Spec.Conversion = want
	} else {
		if !managedReportConversion(live) || *live.Webhook.ClientConfig.URL != endpoint {
			return fmt.Errorf("labreport CRD has unexpected conversion configuration")
		}

		live.Webhook.ClientConfig.CABundle = ca
	}

	return api.Do(ctx, http.MethodPut, path, &crd, nil)
}

func managedReportConversion(c *apiext.CustomResourceConversion) bool {
	if c == nil ||
		c.Strategy != apiext.WebhookConverter ||
		c.Webhook == nil ||
		!reflect.DeepEqual(c.Webhook.ConversionReviewVersions, []string{"v1"}) {
		return false
	}

	client := c.Webhook.ClientConfig
	if client == nil || client.Service != nil || client.URL == nil || len(client.CABundle) == 0 {
		return false
	}

	origin, ok := strings.CutSuffix(*client.URL, conversion.Path)
	return ok && localOrigin(origin)
}

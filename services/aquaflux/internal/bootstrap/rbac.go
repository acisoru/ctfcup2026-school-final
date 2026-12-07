package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/export"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/lab"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/telemetry"
)

const (
	rbacAPI           = "/apis/rbac.authorization.k8s.io/v1"
	quotaResource     = "count/registrations.water.aquaflux.ctf"
	registrationRoles = rbacAPI + "/namespaces/" + enrollment.Namespace + "/rolebindings"
	observerAggregate = "aquaflux-observer-public"
	observerSource    = "aquaflux-observer-public-source"
)

func installRBAC(ctx context.Context, api *kube.Client, dir string) error {
	objects, err := readRBACManifests(dir)
	if err != nil {
		return err
	}

	var observerRules any

	for _, obj := range objects {
		meta, _ := obj["metadata"].(kube.Manifest)
		name, _ := meta["name"].(string)
		ns, _ := meta["namespace"].(string)

		if len(validation.IsDNS1123Subdomain(name)) != 0 {
			return errors.New("invalid baseline object name")
		}

		exportLedger := ns == export.SystemNamespace &&
			(name == export.PermitAccount || name == export.ExportAccount)
		telemetryPublisher := ns == enrollment.PublicNamespace && name == telemetry.Account

		var path string

		switch obj["apiVersion"] {
		case "v1":
			if obj["kind"] == "Namespace" && ns == "" {
				path = "/api/v1/namespaces"
			} else if obj["kind"] == "ServiceAccount" &&
				ns == lab.SystemNamespace &&
				(name == lab.AdmissionAccount ||
					name == "aquaflux-lab-controller" ||
					name == "aquaflux-policy-controller" ||
					name == identity.PolicyCleanup ||
					name == telemetry.Account ||
					exportLedger) {
				path = "/api/v1/namespaces/" + ns + "/serviceaccounts"
			}

		case rbacv1.GroupName + "/v1":
			switch obj["kind"] {
			case "ClusterRole":
				if ns == "" {
					path = rbacAPI + "/clusterroles"
				}
			case "ClusterRoleBinding":
				if ns == "" {
					path = rbacAPI + "/clusterrolebindings"
				}
			case "Role":
				if ns == enrollment.Namespace || exportLedger || telemetryPublisher {
					path = rbacAPI + "/namespaces/" + ns + "/roles"
				}
			case "RoleBinding":
				if (ns == enrollment.Namespace && (name == "aquaflux-enrollment" || name == "aquaflux-controller-discovery")) ||
					exportLedger ||
					telemetryPublisher {
					path = rbacAPI + "/namespaces/" + ns + "/rolebindings"
				}
			}
		}

		if path == "" {
			return fmt.Errorf("unexpected baseline object %s", name)
		}

		if err := ensureManifest(ctx, api, path, name, obj); err != nil {
			return err
		}

		if path == rbacAPI+"/clusterroles" && name == observerSource {
			observerRules = obj["rules"]
		}
	}

	if observerRules == nil {
		return errors.New("expected trusted observer policy source")
	}

	return wait(ctx, func(ctx context.Context) (bool, error) {
		var live kube.Manifest

		err := api.Do(ctx, http.MethodGet, rbacAPI+"/clusterroles/"+observerAggregate, nil, &live)
		required, _ := observerRules.([]any)
		liveRules, _ := live["rules"].([]any)
		for _, wanted := range required {
			if !slices.ContainsFunc(liveRules, func(actual any) bool { return reflect.DeepEqual(actual, wanted) }) {
				return false, err
			}
		}
		return true, err
	})
}

func ensureManifest(
	ctx context.Context,
	api *kube.Client,
	path, name string,
	want kube.Manifest,
) error {
	err := api.Do(ctx, http.MethodPost, path, want, nil)
	if err != nil && !kube.IsStatus(err, http.StatusConflict) {
		return fmt.Errorf("create %s: %w", name, err)
	}

	if err == nil ||
		(want["kind"] != "ValidatingWebhookConfiguration" && want["kind"] != "MutatingWebhookConfiguration") {
		return checkManifest(ctx, api, path, name, want)
	}

	objectPath := path + "/" + name
	wantMeta, _ := want["metadata"].(kube.Manifest)
	checkWebhook := func(allowRotation bool) (string, error) {
		var live kube.Manifest
		if err := api.Do(ctx, http.MethodGet, objectPath, nil, &live); err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}

		meta, _ := live["metadata"].(kube.Manifest)
		if meta["deletionTimestamp"] != nil ||
			meta["name"] != name ||
			meta["namespace"] != wantMeta["namespace"] ||
			live["kind"] != want["kind"] ||
			live["apiVersion"] != want["apiVersion"] {
			return "", fmt.Errorf(
				"bootstrap object %s has unexpected identity or is terminating",
				name,
			)
		}

		drift := fmt.Errorf("bootstrap object %s has unexpected webhook configuration", name)
		rv, _ := meta["resourceVersion"].(string)
		desired := maps.Clone(want)
		desiredMeta := maps.Clone(wantMeta)
		desired["metadata"] = desiredMeta

		for _, key := range []string{
			"resourceVersion",
			"uid",
			"creationTimestamp",
			"generation",
			"managedFields",
			"deletionTimestamp",
		} {
			delete(meta, key)
			delete(desiredMeta, key)
		}

		elideDefault := func(got, expected kube.Manifest, key string, value any) {
			if _, present := expected[key]; !present &&
				want["apiVersion"] == "admissionregistration.k8s.io/v1" &&
				reflect.DeepEqual(got[key], value) {
				delete(got, key)
			}
		}

		gotHooks, gotOK := live["webhooks"].([]any)

		wantHooks, wantOK := want["webhooks"].([]any)
		if !gotOK || !wantOK || len(gotHooks) != len(wantHooks) {
			return "", drift
		}

		rotate := false

		for i, hook := range wantHooks {
			got, _ := gotHooks[i].(kube.Manifest)
			expected, _ := hook.(kube.Manifest)
			gotClient, gotOK := got["clientConfig"].(kube.Manifest)

			wantClient, wantOK := expected["clientConfig"].(kube.Manifest)
			if !gotOK || !wantOK {
				return "", drift
			}

			elideDefault(got, expected, "failurePolicy", "Fail")
			elideDefault(got, expected, "matchPolicy", "Equivalent")
			elideDefault(got, expected, "timeoutSeconds", float64(10))
			elideDefault(got, expected, "namespaceSelector", kube.Manifest{})
			elideDefault(got, expected, "objectSelector", kube.Manifest{})

			if want["kind"] == "MutatingWebhookConfiguration" {
				elideDefault(got, expected, "reinvocationPolicy", "Never")
			}

			gotService, _ := gotClient["service"].(kube.Manifest)
			wantService, _ := wantClient["service"].(kube.Manifest)

			elideDefault(gotService, wantService, "port", float64(443))

			gotRules, _ := got["rules"].([]any)
			wantRules, _ := expected["rules"].([]any)

			if len(gotRules) == len(wantRules) {
				for j, rule := range wantRules {
					gotRule, _ := gotRules[j].(kube.Manifest)
					wantRule, _ := rule.(kube.Manifest)
					elideDefault(gotRule, wantRule, "scope", "*")
				}
			}

			if allowRotation {
				ca, present := wantClient["caBundle"]

				liveCA, livePresent := gotClient["caBundle"]
				if present != livePresent || !reflect.DeepEqual(ca, liveCA) {
					rotate = true

					if present {
						gotClient["caBundle"] = ca
					} else {
						delete(gotClient, "caBundle")
					}
				}
			}
		}

		if !reflect.DeepEqual(live, desired) {
			return "", drift
		}

		if !rotate {
			return "", nil
		}

		if rv == "" {
			return "", fmt.Errorf(
				"bootstrap object %s has no resourceVersion for CA rotation",
				name,
			)
		}

		return rv, nil
	}

	rv, err := checkWebhook(true)
	if err != nil || rv == "" {
		return err
	}

	update := maps.Clone(want)
	updateMeta := maps.Clone(wantMeta)
	updateMeta["resourceVersion"] = rv
	update["metadata"] = updateMeta

	if err := api.Do(ctx, http.MethodPut, objectPath, update, nil); err != nil {
		return fmt.Errorf("update %s: %w", name, err)
	}

	_, err = checkWebhook(false)
	return err
}

func checkManifest(
	ctx context.Context,
	api *kube.Client,
	path, name string,
	want kube.Manifest,
) error {
	var live kube.Manifest
	if err := api.Do(ctx, http.MethodGet, path+"/"+name, nil, &live); err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}

	wantMeta, _ := want["metadata"].(kube.Manifest)

	liveMeta, _ := live["metadata"].(kube.Manifest)
	if liveMeta["deletionTimestamp"] != nil ||
		liveMeta["name"] != name ||
		liveMeta["namespace"] != wantMeta["namespace"] ||
		live["kind"] != want["kind"] ||
		live["apiVersion"] != want["apiVersion"] {
		return fmt.Errorf("bootstrap object %s has unexpected identity or is terminating", name)
	}

	if want["kind"] == "Namespace" {
		labels, _ := liveMeta["labels"].(kube.Manifest)

		status, _ := live["status"].(kube.Manifest)
		if labels["app.kubernetes.io/managed-by"] != "aquaflux-bootstrap" ||
			status["phase"] != "Active" {
			return fmt.Errorf("namespace %s is not managed and active", name)
		}

		return nil
	}

	if wantMeta["labels"] != nil && !reflect.DeepEqual(wantMeta["labels"], liveMeta["labels"]) {
		return fmt.Errorf("bootstrap object %s has different labels", name)
	}

	for _, key := range []string{
		"rules",
		"aggregationRule",
		"roleRef",
		"subjects",
		"spec",
		"webhooks",
		"automountServiceAccountToken",
	} {
		if key == "rules" && want["aggregationRule"] != nil {
			continue
		}

		if !reflect.DeepEqual(want[key], live[key]) {
			return fmt.Errorf("bootstrap object %s has different %s", name, key)
		}
	}

	return nil
}

func installQuota(ctx context.Context, api *kube.Client, limit int) error {
	quantity := *resource.NewQuantity(int64(limit), resource.DecimalSI)
	desired := kube.Manifest{
		"apiVersion": "v1",
		"kind":       "ResourceQuota",
		"metadata": kube.Manifest{
			"name":      quotaName,
			"namespace": enrollment.Namespace,
		},
		"spec": kube.Manifest{
			"hard": kube.Manifest{
				quotaResource: quantity.String(),
			},
		},
	}

	if err := ensureManifest(ctx, api, quotaAPI, quotaName, desired); err != nil {
		return err
	}

	return waitFor(ctx, 50*time.Second, func(ctx context.Context) (bool, error) {
		quota, err := readQuota(ctx, api)
		return quota.ready() && quota.Spec.Hard[quotaResource].Equal(quantity), err
	})
}

const (
	quotaName = "aquaflux-registrations"
	quotaAPI  = "/api/v1/namespaces/" + enrollment.Namespace + "/resourcequotas"
)

type quotaUsage struct {
	Spec struct {
		Hard map[string]resource.Quantity
	}
	Status struct {
		Hard map[string]resource.Quantity
		Used map[string]resource.Quantity
	}
}

func readQuota(ctx context.Context, api *kube.Client) (quotaUsage, error) {
	var quota quotaUsage

	err := api.Do(ctx, http.MethodGet, quotaAPI+"/"+quotaName, nil, &quota)
	return quota, err
}

func (q quotaUsage) ready() bool {
	configured := q.Spec.Hard[quotaResource]
	hard := q.Status.Hard[quotaResource]
	used, known := q.Status.Used[quotaResource]
	return configured.Sign() > 0 && hard.Equal(configured) && known && used.Sign() >= 0
}

func (q quotaUsage) full() bool {
	used := q.Status.Used[quotaResource]
	return q.ready() && used.Cmp(q.Status.Hard[quotaResource]) >= 0
}

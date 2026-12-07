package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"

	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

const crdsAPI = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"

func InstallCRDs(ctx context.Context, api *kube.Client, dir string) error {
	for _, resource := range []string{
		"accessprofiles",
		"exportpermits",
		"labreports",
		"operators",
		"planttelemetries",
		"registrations",
		"reportexports",
		"watersamples",
	} {
		name := resource + "." + water.GroupVersion.Group
		path := filepath.Join(dir, "water.aquaflux.ctf_"+resource+".yaml")

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		var desired apiext.CustomResourceDefinition
		if err := yaml.UnmarshalStrict(data, &desired); err != nil {
			return fmt.Errorf("read CRD %s: %w", name, err)
		}

		if desired.Name != name ||
			desired.Spec.Group != water.GroupVersion.Group ||
			desired.Spec.Names.Plural != resource ||
			desired.APIVersion != apiext.SchemeGroupVersion.String() ||
			desired.Kind != "CustomResourceDefinition" {
			return fmt.Errorf("unexpected definition for %s", name)
		}

		if err := api.Do(
			ctx,
			http.MethodPost,
			crdsAPI,
			&desired,
			nil,
		); err != nil &&
			!kube.IsStatus(err, http.StatusConflict) {
			return fmt.Errorf("create %s: %w", name, err)
		}

		if err := wait(ctx, func(ctx context.Context) (bool, error) {
			var live apiext.CustomResourceDefinition
			if err := api.Do(ctx, http.MethodGet, crdsAPI+"/"+name, nil, &live); err != nil {
				return false, err
			}

			if live.DeletionTimestamp != nil || !sameCRD(&desired, &live) {
				return false, fmt.Errorf("CRD %s does not match bootstrap definition", name)
			}

			for _, c := range live.Status.Conditions {
				if c.Type == apiext.NamesAccepted && c.Status == apiext.ConditionFalse {
					return false, fmt.Errorf("CRD %s names rejected", name)
				}

				if c.Type == apiext.Established && c.Status == apiext.ConditionTrue {
					return discover(ctx, api, &live)
				}
			}

			return false, nil
		}); err != nil {
			return fmt.Errorf("wait for %s: %w", name, err)
		}
	}

	return nil
}

func sameCRD(want, live *apiext.CustomResourceDefinition) bool {
	expected := want.Spec.DeepCopy()
	if expected.Conversion == nil {
		expected.Conversion = &apiext.CustomResourceConversion{
			Strategy: apiext.NoneConverter,
		}
	}

	if expected.Conversion.Strategy == apiext.NoneConverter &&
		want.Spec.Names.Kind == "LabReport" &&
		managedReportConversion(live.Spec.Conversion) {
		expected.Conversion = live.Spec.Conversion
	}

	return reflect.DeepEqual(expected, &live.Spec)
}

func discover(
	ctx context.Context,
	api *kube.Client,
	crd *apiext.CustomResourceDefinition,
) (bool, error) {
	for _, v := range crd.Spec.Versions {
		if !v.Served {
			continue
		}

		var resources metav1.APIResourceList

		path := "/apis/" + crd.Spec.Group + "/" + v.Name
		if err := api.Do(ctx, http.MethodGet, path, nil, &resources); err != nil {
			if kube.IsStatus(err, http.StatusNotFound) {
				return false, nil
			}

			return false, err
		}

		ok := false

		for _, r := range resources.APIResources {
			if r.Name == crd.Spec.Names.Plural &&
				r.Kind == crd.Spec.Names.Kind &&
				r.Namespaced == (crd.Spec.Scope == apiext.NamespaceScoped) {
				ok = true
				break
			}
		}

		if !ok {
			return false, nil
		}
	}

	return true, nil
}

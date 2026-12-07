package bootstrap

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"sigs.k8s.io/yaml"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

//go:embed writer-binding-policy.yaml
var writerBindingPolicyYAML string

type manifestList struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Items      []kube.Manifest `json:"items"`
}

func installWriterBindingGuard(ctx context.Context, api *kube.Client) error {
	const (
		base      = "/apis/admissionregistration.k8s.io/v1/"
		name      = "aquaflux-policy-writer-binding"
		probeName = "aquaflux-writer-binding-probe"
		message   = "cluster binding must grant only the tenant profile writer"
	)

	data := strings.NewReplacer(
		"{{PolicyName}}", name,
		"{{ProbeName}}", probeName,
		"{{Message}}", message,
		"{{PolicyWriter}}", identity.PolicyWriter,
		"{{PolicyAccount}}", identity.PolicyAccount,
	).Replace(writerBindingPolicyYAML)

	var list manifestList
	if err := yaml.UnmarshalStrict([]byte(data), &list); err != nil {
		return fmt.Errorf("decode writer binding policy: %w", err)
	}

	if list.APIVersion != "v1" || list.Kind != "List" || len(list.Items) != 3 {
		return errors.New("expected writer binding policy, binding, and probe")
	}

	for i, resource := range []string{
		"validatingadmissionpolicies",
		"validatingadmissionpolicybindings",
	} {
		if err := ensureManifest(ctx, api, base+resource, name, list.Items[i]); err != nil {
			return err
		}
	}

	return wait(ctx, func(ctx context.Context) (bool, error) {
		var status *kube.StatusError

		err := api.Do(
			ctx,
			http.MethodPost,
			rbacAPI+"/clusterrolebindings?dryRun=All",
			list.Items[2],
			nil,
		)
		return errors.As(err, &status) &&
			status.Code == http.StatusForbidden &&
			strings.Contains(status.Message, message), nil
	})
}

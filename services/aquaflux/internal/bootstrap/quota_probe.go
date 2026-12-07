package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

func checkQuotaEnforcement(ctx context.Context, api *kube.Client) error {
	const (
		name     = "aquaflux-quota-probe"
		resource = "count/secrets"
		path     = "/api/v1/namespaces/" + name
		quotas   = path + "/resourcequotas"
	)

	ns := kube.Manifest{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata": kube.Manifest{
			"name": name,
			"labels": kube.Manifest{
				"app.kubernetes.io/managed-by": "aquaflux-bootstrap",
			},
		},
	}
	if err := ensureManifest(ctx, api, "/api/v1/namespaces", name, ns); err != nil {
		return err
	}

	quota := kube.Manifest{
		"apiVersion": "v1",
		"kind":       "ResourceQuota",
		"metadata": kube.Manifest{
			"name":      name,
			"namespace": name,
		},
		"spec": kube.Manifest{
			"hard": kube.Manifest{
				resource: "0",
			},
		},
	}
	if err := ensureManifest(ctx, api, quotas, name, quota); err != nil {
		return err
	}

	var pending error

	err := wait(ctx, func(ctx context.Context) (bool, error) {
		var observed quotaUsage
		if err := api.Do(ctx, http.MethodGet, quotas+"/"+name, nil, &observed); err != nil {
			return false, err
		}

		hard, limited := observed.Status.Hard[resource]

		used, counted := observed.Status.Used[resource]
		if !limited || !hard.IsZero() || !counted || used.Sign() < 0 {
			return false, nil
		}

		probe := kube.Manifest{
			"apiVersion": "v1",
			"kind":       "Secret",
			"type":       "Opaque",
			"metadata": kube.Manifest{
				"name":      name,
				"namespace": name,
			},
		}

		err := api.Do(ctx, http.MethodPost, path+"/secrets?dryRun=All", probe, nil)
		if err == nil {
			pending = errors.New("API server allowed a dry-run create over quota")
			return false, nil
		}

		var status *kube.StatusError
		if errors.As(err, &status) && status.Code == http.StatusForbidden {
			prefix := "secrets \"" + name + "\" is forbidden: "
			if strings.HasPrefix(
				status.Message,
				prefix+"exceeded quota: "+name+", requested: "+resource+"=1,",
			) {
				return true, nil
			}

			if strings.HasPrefix(status.Message, prefix+"status unknown for quota: "+name+",") {
				pending = err
				return false, nil
			}
		}

		return false, err
	})

	if pending != nil && errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(pending, err)
	}

	return err
}

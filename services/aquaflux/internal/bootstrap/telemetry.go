package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/enrollment"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/telemetry"
)

func installTelemetry(ctx context.Context, api *kube.Client) error {
	const (
		kind      = "PlantTelemetry"
		managedBy = "app.kubernetes.io/managed-by"
		manager   = "aquaflux-bootstrap"
	)

	path := "/apis/" + water.GroupVersion.String() + "/namespaces/" + enrollment.PublicNamespace + "/planttelemetries"
	seed := water.PlantTelemetry{
		TypeMeta: metav1.TypeMeta{
			APIVersion: water.GroupVersion.String(),
			Kind:       kind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      telemetry.Name,
			Namespace: enrollment.PublicNamespace,
			Labels: map[string]string{
				managedBy: manager,
			}},
		Spec: water.PlantTelemetrySpec{
			LastUpdated: metav1.NewTime(time.Unix(0, 0).UTC()),
		},
	}

	if err := api.Do(
		ctx,
		http.MethodPost,
		path,
		&seed,
		nil,
	); err != nil &&
		!kube.IsStatus(err, http.StatusConflict) {
		return err
	}

	var live water.PlantTelemetry
	if err := api.Do(ctx, http.MethodGet, path+"/"+telemetry.Name, nil, &live); err != nil {
		return err
	}

	if live.TypeMeta != seed.TypeMeta ||
		live.Name != seed.Name ||
		live.Namespace != seed.Namespace ||
		live.DeletionTimestamp != nil ||
		live.Labels[managedBy] != manager {
		return errors.New("unexpected telemetry singleton")
	}

	return nil
}

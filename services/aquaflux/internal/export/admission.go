package export

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

const (
	SystemNamespace = "aquaflux-system"
	// The combined export process issues permits and commits exports with one
	// identity, so both transition sets belong to the same service account.
	PermitAccount = "aquaflux-export"
	ExportAccount = "aquaflux-export"

	pending    = "PendingAuthorization"
	authorized = "Authorized"
	exporting  = "Exporting"
	completed  = "Completed"
	denied     = "Denied"
	failed     = "Failed"

	notAuthorized     = "NotAuthorized"
	sourceUnavailable = "SourceUnavailable"
	invalidPermit     = "InvalidPermit"
	sourceChanged     = "SourceChanged"
	dependencyFailure = "DependencyFailure"
	retryDeadline     = "RetryDeadlineExceeded"
)

const SourceRevisionAnnotation = "water.aquaflux.ctf/export-revision"

func ValidRevision(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && value == id.String()
}

func SameSpec(a, b water.ReportExportSpec) bool {
	return a.SourceRef == b.SourceRef &&
		a.RetryKey == b.RetryKey &&
		a.Creator == b.Creator &&
		a.IncludeMeasurements == b.IncludeMeasurements &&
		slices.Equal(a.CreatorGroups, b.CreatorGroups)
}

func ValidCreator(spec water.ReportExportSpec, username string, groups []string) bool {
	if spec.Creator != username || len(groups) > 64 || !slices.Equal(spec.CreatorGroups, groups) {
		return false
	}

	for _, group := range groups {
		if group == "" || len(group) > 253 {
			return false
		}
	}

	return true
}

func StatusAllowed(username string, old, next *water.ReportExport) bool {
	if old.DeletionTimestamp != nil || len(next.Status.Conditions) != 0 {
		return false
	}

	s := next.Status
	if (s.Phase != completed && (s.Result != "" || len(s.Measurements) != 0)) ||
		(s.CommitAttempt != "" && (s.Phase != exporting || !ValidRevision(s.CommitAttempt))) {
		return false
	}

	before := old.Status.Phase

	if username != "system:serviceaccount:"+SystemNamespace+":"+ExportAccount {
		return false
	}

	// One combined identity owns every phase transition.
	switch s.Phase {
	case pending:
		return before == "" && s.Reason == ""
	case authorized:
		return before == pending && s.Reason == ""
	case denied:
		return before == pending && s.Reason == notAuthorized
	case exporting:
		return s.Reason == "" &&
			(before == authorized && s.CommitAttempt == "" ||
				before == exporting &&
					s.CommitAttempt != "" &&
					s.CommitAttempt != old.Status.CommitAttempt &&
					next.ResourceVersion != "" &&
					next.ResourceVersion == old.ResourceVersion)
	case completed:
		return before == exporting && ValidRevision(old.Status.CommitAttempt) &&
			next.ResourceVersion != "" && next.ResourceVersion == old.ResourceVersion &&
			s.Reason == "" && s.Result == requestName(next.UID) &&
			(next.Spec.IncludeMeasurements && validMeasurements(s.Measurements) || !next.Spec.IncludeMeasurements && len(s.Measurements) == 0)
	case failed:
		return (before == "" || before == pending) &&
			(s.Reason == notAuthorized || s.Reason == sourceUnavailable ||
				s.Reason == invalidPermit || s.Reason == dependencyFailure ||
				s.Reason == retryDeadline) ||
			(before == authorized || before == exporting) &&
				(s.Reason == invalidPermit || s.Reason == sourceChanged ||
					s.Reason == dependencyFailure || s.Reason == retryDeadline)
	}

	return false
}

func CheckPublication(
	ctx context.Context,
	api client.Reader,
	r *water.ReportExport,
) (metav1.CauseType, error) {
	start := time.Now()
	key := permitKey(r)

	var p water.ExportPermit
	if err := api.Get(ctx, key, &p); apierrors.IsNotFound(err) {
		return invalidPermit, nil
	} else if err != nil {
		return "", err
	}

	owner, err := requester(ctx, api, r)
	if err != nil {
		return "", err
	}

	if !permitMatches(r, &p, owner) {
		return invalidPermit, nil
	}

	source, err := readSource(ctx, api, r)
	if err != nil {
		return "", err
	}

	if !sourceMatches(source, &p, r.Spec.IncludeMeasurements) ||
		r.Spec.IncludeMeasurements &&
			!maps.Equal(r.Status.Measurements, source.Status.Measurements) {
		return sourceChanged, nil
	}

	liveOwner, err := requester(ctx, api, r)
	if err != nil {
		return "", err
	}

	if liveOwner == nil || !sameVersion(owner, liveOwner) {
		return invalidPermit, nil
	}

	var livePermit water.ExportPermit
	if err := api.Get(ctx, key, &livePermit); apierrors.IsNotFound(err) {
		return invalidPermit, nil
	} else if err != nil {
		return "", err
	}

	observed := time.Now()

	now := checkpointTime(start, observed, observed.Sub(start))
	if !sameVersion(&p, &livePermit) || !now.Before(p.Spec.ExpiresAt.Time) {
		return invalidPermit, nil
	}

	if !now.Before(r.CreationTimestamp.Add(requestTimeout)) {
		return retryDeadline, nil
	}

	return "", ctx.Err()
}

func sameVersion(a, b client.Object) bool {
	return a.GetUID() != "" && a.GetUID() == b.GetUID() &&
		a.GetResourceVersion() != "" && a.GetResourceVersion() == b.GetResourceVersion()
}

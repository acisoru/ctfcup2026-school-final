package client

import (
	"context"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"time"
)

func (s State) Valid() bool {
	return validName(s.Report.Name) &&
		validName(s.Report.Namespace) &&
		s.Report.Namespace == s.Credentials.Namespace &&
		validName(s.Credentials.Username) &&
		s.Credentials.PrivateKey != "" &&
		s.Credentials.Certificate != "" &&
		validToken(s.Token)
}

func (c *Client) Put(ctx context.Context, flag string) (State, error) {
	creds, err := c.Enroll(ctx)
	if err != nil {
		return State{}, err
	}

	tenant, err := c.WithCredentials(creds)
	if err != nil {
		return State{}, err
	}
	defer tenant.Close()

	report, err := tenant.submit(ctx, creds.Namespace, flag)
	if err != nil {
		return State{}, err
	}
	if err := tenant.verifyReport(ctx, report, flag, ErrMumble); err != nil {
		return State{}, err
	}

	return State{
		Credentials: creds,
		Report:      reportRef(report),
		Token:       randomHex(),
	}, nil
}

func (c *Client) Get(ctx context.Context, state State, flag string) error {
	if !state.Valid() {
		return fail(ErrCorrupt, "invalid private flag ID")
	}

	tenant, err := c.WithCredentials(state.Credentials)
	if err != nil {
		return err
	}
	defer tenant.Close()

	report, err := tenant.completedReport(ctx, state.Report, ErrCorrupt)
	if err != nil {
		return err
	}

	return tenant.verifyReport(ctx, report, flag, ErrCorrupt)
}

func (c *Client) Check(ctx context.Context) error {
	creds, err := c.Enroll(ctx)
	if err != nil {
		return err
	}

	tenant, err := c.WithCredentials(creds)
	if err != nil {
		return err
	}
	defer tenant.Close()

	notes := "routine sample " + randomHex()
	report, err := tenant.submit(ctx, creds.Namespace, notes)
	if err != nil {
		return err
	}
	if err := tenant.acknowledge(ctx, report, creds.Username); err != nil {
		return err
	}
	if err := tenant.verifyReport(ctx, report, notes, ErrMumble); err != nil {
		return err
	}

	guestCreds, err := c.Enroll(ctx)
	if err != nil {
		return err
	}
	guest, err := c.WithCredentials(guestCreds)
	if err != nil {
		return err
	}
	defer guest.Close()

	if err := tenant.share(ctx, report, guest, guestCreds.Username); err != nil {
		return err
	}
	if err := tenant.export(ctx, report); err != nil {
		return err
	}
	if err := tenant.telemetry(ctx); err != nil {
		return err
	}
	return tenant.activity(ctx, report)
}

func reportRef(report LabReport) ObjectReference {
	return ObjectReference{Namespace: report.Metadata.Namespace, Name: report.Metadata.Name}
}

func createObject[S, T any](ctx context.Context, c *Client, resource string, obj Object[S, T]) (Object[S, T], error) {
	ref := ObjectReference{Namespace: obj.Metadata.Namespace, Name: obj.Metadata.Name}
	var created Object[S, T]
	err := c.do(ctx, http.MethodPost, collection(V1, ref.Namespace, resource), "application/json", obj, &created)

	if err != nil {
		return created, operationError("create "+resource, err)
	}
	if !matches(created, V1, obj.Kind, ref) {
		return created, fail(ErrMumble, "unexpected identity after creating "+resource)
	}
	return created, nil
}

func (c *Client) submit(ctx context.Context, namespace, notes string) (LabReport, error) {
	sample := newObject[WaterSampleSpec, struct{}](
		"WaterSample",
		namespace,
		"sample-"+randomHex(),
		WaterSampleSpec{
			PH:          7,
			Turbidity:   2,
			Chlorine:    1,
			CollectedAt: time.Now().UTC(),
			Site:        "routine-check",
		},
	)

	if _, err := createObject(ctx, c, "watersamples", sample); err != nil {
		return LabReport{}, err
	}

	report := newObject[LabReportSpec, LabReportStatus](
		"LabReport",
		namespace,
		"report-"+randomHex(),
		LabReportSpec{
			SampleRef:    sample.Metadata.Name,
			PrivateNotes: &notes,
			Submitted:    true,
		},
	)
	created, err := createObject(ctx, c, "labreports", report)
	if err != nil {
		return LabReport{}, err
	}

	completed, err := c.completedReport(ctx, reportRef(report), ErrMumble)
	if err != nil {
		return LabReport{}, err
	}
	if completed.Metadata.UID != created.Metadata.UID || completed.Spec.SampleRef != sample.Metadata.Name {
		return LabReport{}, fail(ErrMumble, "submitted report changed identity or sample")
	}

	return completed, nil
}

func (c *Client) completedReport(ctx context.Context, ref ObjectReference, missing error) (LabReport, error) {
	var report LabReport
	path := collection(V1, ref.Namespace, "labreports") + "/" + ref.Name
	err := c.poll(ctx, "report", func(ctx context.Context) (bool, error) {
		err := readObject(ctx, c, path, V1, "LabReport", ref, &report)
		if objectNotFound(err, Group, "labreports", ref.Name) {
			return false, fail(missing, "stored report missing")
		}
		if transient(err) {
			return false, nil
		}
		if err != nil {
			return false, operationError("read report", err)
		}
		if report.Metadata.UID == "" || !validName(report.Spec.SampleRef) || report.Spec.PrivateNotes == nil || !report.Spec.Submitted {
			return false, fail(ErrMumble, "incomplete submitted report")
		}
		if report.Status == nil {
			return false, nil
		}

		switch report.Status.Phase {
		case "", "Pending", "Processing":
			return false, nil
		case "Completed":
			if !validMeasurements(report.Status.Measurements) {
				return false, fail(ErrMumble, "completed report has invalid measurements")
			}
			return true, nil
		default:
			return false, fail(ErrMumble, "report did not complete normally")
		}
	})
	return report, err
}

func (c *Client) verifyReport(ctx context.Context, report LabReport, notes string, mismatch error) error {
	if *report.Spec.PrivateNotes != notes {
		return fail(mismatch, "report content mismatch")
	}

	ref := reportRef(report)
	path := collection(V1Beta1, ref.Namespace, "labreports") + "/" + ref.Name
	var legacy LegacyLabReport
	if err := readObject(ctx, c, path, V1Beta1, "LabReport", ref, &legacy); err != nil {
		return operationError("read legacy report", err)
	}

	if legacy.Metadata.UID != report.Metadata.UID ||
		legacy.Spec.SampleName != report.Spec.SampleRef ||
		!legacy.Spec.Submitted ||
		legacy.Spec.ConfidentialNotes == nil ||
		legacy.Status == nil ||
		legacy.Status.Phase != "Completed" ||
		!equalMeasurements(legacy.Status.Measurements, report.Status.Measurements) {
		return fail(ErrMumble, "invalid legacy report conversion")
	}
	if *legacy.Spec.ConfidentialNotes != *report.Spec.PrivateNotes {
		return fail(ErrMumble, "legacy report content mismatch")
	}
	return nil
}

func finite(x *float64) bool {
	return x != nil && !math.IsNaN(*x) && !math.IsInf(*x, 0)
}

func validMeasurements(m map[string]*float64) bool {
	for _, x := range m {
		if !finite(x) {
			return false
		}
	}
	return len(m) > 0
}

func equalMeasurements(a, b map[string]*float64) bool {
	return maps.EqualFunc(a, b, func(x, y *float64) bool {
		return finite(x) && finite(y) && *x == *y
	})
}

func (c *Client) acknowledge(ctx context.Context, report LabReport, username string) error {
	const message = "Reviewed by laboratory operator"
	ref := reportRef(report)
	path := collection(V1, ref.Namespace, "labreports") + "/" + ref.Name
	return c.poll(ctx, "acknowledgment", func(ctx context.Context) (bool, error) {
		var current LabReport
		if err := readObject(ctx, c, path, V1, "LabReport", ref, &current); err != nil {
			if transient(err) {
				return false, nil
			}
			return false, operationError("read report before acknowledgment", err)
		}
		if current.Metadata.UID != report.Metadata.UID ||
			current.Metadata.ResourceVersion == "" ||
			current.Status == nil ||
			current.Status.Phase != "Completed" ||
			!equalMeasurements(current.Status.Measurements, report.Status.Measurements) {
			return false, fail(ErrMumble, "report changed before acknowledgment")
		}

		entries := slices.Clone(current.Status.Acknowledgments)
		for _, entry := range entries {
			if entry.Actor == username {
				if entry.Message == message &&
					entry.AcknowledgedAt != nil &&
					!entry.AcknowledgedAt.IsZero() {
					return true, nil
				}
				return false, fail(ErrMumble, "unexpected stored acknowledgment")
			}
		}

		patch := map[string]any{
			"metadata": map[string]string{
				"resourceVersion": current.Metadata.ResourceVersion,
			},
			"status": map[string]any{
				"acknowledgments": append(entries, ReportAcknowledgment{Message: message}),
			},
		}

		err := c.do(ctx, http.MethodPatch, path+"/status", "application/merge-patch+json", patch, nil)
		if transient(err) || hasStatus(err, http.StatusConflict) {
			return false, nil
		}
		if err != nil {
			return false, operationError("patch acknowledgment", err)
		}
		return false, nil
	})
}

func (c *Client) share(ctx context.Context, report LabReport, guest *Client, username string) error {
	ref := reportRef(report)
	profile := newObject[AccessProfileSpec, AccessProfileStatus](
		"AccessProfile",
		ref.Namespace,
		"profile-"+randomHex(),
		AccessProfileSpec{
			Rules: []PolicyRule{{
				Verbs:     []string{"get"},
				APIGroups: []string{Group},
				Resources: []string{"labreports", "watersamples"},
			}},
			Subjects: []Subject{{
				Kind:     "User",
				APIGroup: "rbac.authorization.k8s.io",
				Name:     username,
			}},
		},
	)

	if _, err := createObject(ctx, c, "accessprofiles", profile); err != nil {
		return err
	}

	path := collection(V1, ref.Namespace, "labreports") + "/" + ref.Name
	return guest.poll(ctx, "local sharing", func(ctx context.Context) (bool, error) {
		var shared LabReport
		err := readObject(ctx, guest, path, V1, "LabReport", ref, &shared)

		if transient(err) || hasStatus(err, http.StatusForbidden) {
			return false, nil
		}
		if err != nil {
			return false, operationError("read shared report", err)
		}
		if shared.Metadata.UID != report.Metadata.UID ||
			shared.Spec.PrivateNotes == nil ||
			*shared.Spec.PrivateNotes != *report.Spec.PrivateNotes {
			return false, fail(ErrMumble, "shared report did not match")
		}

		return true, nil
	})
}

func (c *Client) export(ctx context.Context, report LabReport) error {
	ref := reportRef(report)
	request := newObject[ReportExportSpec, ReportExportStatus](
		"ReportExport",
		ref.Namespace,
		"export-"+randomHex(),
		ReportExportSpec{
			SourceRef:           ref,
			RetryKey:            randomHex(),
			IncludeMeasurements: true,
		},
	)

	path := collection(V1, ref.Namespace, "reportexports") + "/" + request.Metadata.Name
	createAndWait := func(previousUID string) (string, error) {
		created, err := createObject(ctx, c, "reportexports", request)
		if err != nil {
			return "", err
		}

		uid := created.Metadata.UID
		if uid == "" || uid == previousUID {
			return "", fail(ErrMumble, "invalid export UID")
		}

		err = c.poll(ctx, "export", func(ctx context.Context) (bool, error) {
			var result ReportExport
			err := readObject(ctx, c, path, V1, "ReportExport", ObjectReference{ref.Namespace, request.Metadata.Name}, &result)
			if transient(err) {
				return false, nil
			}
			if err != nil {
				return false, operationError("read export", err)
			}
			if result.Metadata.UID != uid ||
				result.Spec.SourceRef != ref ||
				result.Spec.RetryKey != request.Spec.RetryKey ||
				!result.Spec.IncludeMeasurements {
				return false, fail(ErrMumble, "export identity or options changed")
			}
			if result.Status == nil {
				return false, nil
			}

			switch result.Status.Phase {
			case "", "PendingAuthorization", "Authorized", "Exporting":
				return false, nil
			case "Completed":
				if result.Status.Result == "" || !equalMeasurements(result.Status.Measurements, report.Status.Measurements) {
					return false, fail(ErrMumble, "invalid completed export")
				}
				return true, nil
			default:
				return false, fail(ErrMumble, "authorized export did not complete normally")
			}
		})
		return uid, err
	}

	uid, err := createAndWait("")
	if err != nil {
		return err
	}

	options := map[string]any{
		"apiVersion":    "v1",
		"kind":          "DeleteOptions",
		"preconditions": map[string]string{"uid": uid},
	}

	if err := c.do(ctx, http.MethodDelete, path, "application/json", options, nil); err != nil {
		return operationError("delete export for retry", err)
	}
	if err := c.poll(ctx, "export deletion", func(ctx context.Context) (bool, error) {
		var current ReportExport
		err := c.do(ctx, http.MethodGet, path, "", nil, &current)
		if hasStatus(err, http.StatusNotFound) {
			return true, nil
		}
		if transient(err) {
			return false, nil
		}
		if err != nil {
			return false, operationError("wait for export deletion", err)
		}
		if current.Metadata.UID != uid {
			return false, fail(ErrMumble, "unexpected replacement before export retry")
		}
		return false, nil
	}); err != nil {
		return err
	}

	_, err = createAndWait(uid)
	return err
}

func (c *Client) telemetry(ctx context.Context) error {
	path := collection(V1, PublicNamespace, "planttelemetries")
	return c.poll(ctx, "telemetry", func(ctx context.Context) (bool, error) {
		var list objectList[PlantTelemetry]
		err := c.do(ctx, http.MethodGet, path, "", nil, &list)
		if transient(err) {
			return false, nil
		}
		if err != nil {
			return false, operationError("read telemetry", err)
		}
		if list.APIVersion != V1 || list.Kind != "PlantTelemetryList" || len(list.Items) > 1 || list.Items == nil {
			return false, fail(ErrMumble, "invalid telemetry collection")
		}
		if len(list.Items) == 0 {
			return false, nil
		}

		item := list.Items[0]
		s := item.Spec
		if item.Metadata.Namespace != PublicNamespace || !validName(item.Metadata.Name) || s.SampleCount < 0 {
			return false, fail(ErrMumble, "invalid telemetry singleton")
		}
		if s.SampleCount == 0 {
			return false, nil
		}
		if s.LastUpdated.IsZero() ||
			!validRange(s.Minimums.PH, s.Averages.PH, s.Maximums.PH) ||
			!validRange(s.Minimums.Turbidity, s.Averages.Turbidity, s.Maximums.Turbidity) ||
			!validRange(s.Minimums.Chlorine, s.Averages.Chlorine, s.Maximums.Chlorine) {
			return false, fail(ErrMumble, "invalid numeric telemetry")
		}
		return true, nil
	})
}

func validRange(min, avg, max *float64) bool {
	const epsilon = 1e-9
	return finite(min) &&
		finite(avg) &&
		finite(max) &&
		*min <= *max &&
		*min-epsilon <= *avg &&
		*avg <= *max+epsilon
}

func (c *Client) activity(ctx context.Context, report LabReport) error {
	ref := reportRef(report)
	query := url.Values{
		"fieldSelector": {
			"involvedObject.uid=" + report.Metadata.UID,
		},
	}

	path := "/api/v1/namespaces/" + ref.Namespace + "/events?" + query.Encode()

	return c.poll(ctx, "report activity", func(ctx context.Context) (bool, error) {
		var list objectList[event]
		err := c.do(ctx, http.MethodGet, path, "", nil, &list)
		if transient(err) {
			return false, nil
		}
		if err != nil {
			return false, operationError("read report activity", err)
		}
		if list.APIVersion != "v1" || list.Kind != "EventList" || list.Items == nil {
			return false, fail(ErrMumble, "invalid report activity collection")
		}
		for _, item := range list.Items {
			obj := item.InvolvedObject
			if obj.UID == report.Metadata.UID && obj.ObjectReference == ref && obj.Kind == "LabReport" &&
				item.Type == "Normal" && item.Reason != "" {
				return true, nil
			}
		}
		return false, nil
	})
}

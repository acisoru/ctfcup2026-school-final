package conversion

import (
	"context"
	"net/http"
	"reflect"
	"time"

	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	legacy "aquaflux.ctfcup.kube/services/aquaflux/api/v1beta1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/webhook"
)

const (
	Path       = "/convert-reports"
	maxObjects = 4096
)

var conversionCache = newCache(cacheCapacity, cacheTTL, time.Now)

var reviewType = metav1.TypeMeta{
	APIVersion: apiext.SchemeGroupVersion.String(),
	Kind:       "ConversionReview",
}

func Handler() http.Handler {
	return webhook.JSON(
		func(ctx context.Context, in *apiext.ConversionReview) (*apiext.ConversionReview, bool) {
			return conversionCache.review(ctx, in)
		},
	)
}

func (c *cache) review(
	ctx context.Context,
	in *apiext.ConversionReview,
) (*apiext.ConversionReview, bool) {
	if in.TypeMeta != reviewType || in.Request == nil || in.Request.UID == "" ||
		(in.Response != nil && !reflect.DeepEqual(*in.Response, apiext.ConversionResponse{})) {
		return nil, false
	}

	req := in.Request
	resp := &apiext.ConversionResponse{
		UID: req.UID,
		Result: metav1.Status{
			Status:  metav1.StatusFailure,
			Message: "invalid report conversion request",
			Code:    http.StatusBadRequest,
			Reason:  metav1.StatusReasonBadRequest,
		},
	}
	out := &apiext.ConversionReview{
		TypeMeta: reviewType,
		Response: resp,
	}

	var dst schema.GroupVersion

	switch req.DesiredAPIVersion {
	case water.GroupVersion.String():
		dst = water.GroupVersion
	case legacy.GroupVersion.String():
		dst = legacy.GroupVersion
	default:
		return out, true
	}

	if len(req.Objects) == 0 || len(req.Objects) > maxObjects {
		return out, true
	}

	converted := make([]runtime.RawExtension, 0, len(req.Objects))
	for _, raw := range req.Objects {
		if ctx.Err() != nil {
			return out, true
		}

		obj, err := c.convert(raw, dst.Version)
		if err != nil {
			return out, true
		}

		converted = append(converted, runtime.RawExtension{Object: obj})
	}

	resp.ConvertedObjects = converted
	resp.Result = metav1.Status{Status: metav1.StatusSuccess}
	return out, true
}

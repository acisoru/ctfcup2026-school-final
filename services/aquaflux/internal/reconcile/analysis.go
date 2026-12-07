package reconcile

import (
	"math"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
)

func Measurements(s water.WaterSampleSpec) (map[string]float64, bool) {
	valid := func(n, max float64) bool {
		return !math.IsNaN(n) && n >= 0 && n <= max
	}

	if !valid(s.PH, 14) || !valid(s.Turbidity, 1000) || !valid(s.Chlorine, 20) {
		return nil, false
	}

	return map[string]float64{"ph": s.PH, "turbidity": s.Turbidity, "chlorine": s.Chlorine}, true
}

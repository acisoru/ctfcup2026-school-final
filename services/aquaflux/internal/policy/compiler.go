package policy

import (
	"cmp"
	"errors"
	"regexp"
	"slices"

	rbac "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/namespaces"
)

var operatorName = regexp.MustCompile(`^operator-[0-9a-f]{32}$`)

// TenantNamespace reports whether the namespace follows the tenant naming
// scheme; the classification lives in the leaf namespaces package so other
// packages can use it without importing policy.
func TenantNamespace(ns string) bool { return namespaces.Tenant(ns) }

func Compile(
	namespace string,
	spec water.AccessProfileSpec,
) ([]rbac.PolicyRule, []rbac.Subject, error) {
	if !TenantNamespace(namespace) {
		return nil, nil, errors.New(InvalidDestination)
	}

	if len(spec.Rules) < 1 || len(spec.Rules) > 8 || len(spec.Subjects) < 1 ||
		len(spec.Subjects) > 8 {
		return nil, nil, errors.New("access profile exceeds rule or subject bounds")
	}

	subjects := make([]rbac.Subject, 0, len(spec.Subjects))

	seen := make(map[string]bool, len(spec.Subjects))
	for _, subject := range spec.Subjects {
		if subject.Kind != rbac.UserKind || subject.APIGroup != rbac.GroupName ||
			subject.Namespace != "" ||
			!operatorName.MatchString(subject.Name) ||
			seen[subject.Name] {
			return nil, nil, errors.New(
				"access profile requires distinct canonical enrolled operators",
			)
		}

		seen[subject.Name] = true
		subjects = append(subjects, rbac.Subject(subject))
	}

	slices.SortFunc(subjects, func(a, b rbac.Subject) int { return cmp.Compare(a.Name, b.Name) })

	rules := make([]rbac.PolicyRule, 0, len(spec.Rules))
	for _, rule := range spec.Rules {
		if !slices.Equal(rule.Verbs, []string{"get"}) ||
			!slices.Equal(rule.APIGroups, []string{water.GroupVersion.Group}) ||
			len(rule.NonResourceURLs) != 0 ||
			len(rule.Resources) < 1 ||
			len(rule.Resources) > 2 ||
			len(rule.ResourceNames) > 8 {
			return nil, nil, errors.New("access profile permits only exact sample and report reads")
		}

		for _, resource := range rule.Resources {
			if resource != "watersamples" && resource != "labreports" {
				return nil, nil, errors.New("access profile contains a disallowed resource")
			}
		}

		for _, name := range rule.ResourceNames {
			if len(validation.IsDNS1123Subdomain(name)) != 0 {
				return nil, nil, errors.New("access profile contains an invalid resource name")
			}
		}

		rules = append(
			rules,
			rbac.PolicyRule{Verbs: []string{"get"}, APIGroups: []string{water.GroupVersion.Group},
				Resources: canonical(rule.Resources), ResourceNames: canonical(rule.ResourceNames)},
		)
	}

	slices.SortFunc(rules, compareRules)
	return slices.CompactFunc(
		rules,
		func(a, b rbac.PolicyRule) bool { return compareRules(a, b) == 0 },
	), subjects, nil
}

func canonical(values []string) []string {
	if len(values) == 0 {
		return nil
	}

	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

func compareRules(a, b rbac.PolicyRule) int {
	if n := slices.Compare(a.Resources, b.Resources); n != 0 {
		return n
	}

	return slices.Compare(a.ResourceNames, b.ResourceNames)
}

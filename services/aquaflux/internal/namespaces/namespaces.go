// Package namespaces classifies Aquaflux namespace naming conventions.
package namespaces

import "regexp"

var tenant = regexp.MustCompile(`^tenant-[0-9a-f]{32}$`)

// Tenant reports whether the namespace follows the tenant naming scheme.
func Tenant(ns string) bool { return tenant.MatchString(ns) }

package identity

import (
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/types"
)

const (
	LabAccount    = "aquaflux-lab"
	PolicyAccount = "aquaflux-policy"
	PolicyWriter  = "aquaflux-profile-writer"
	// System cleanup runs inside the shared access-profile controller process,
	// so it acts with the controller's service account identity.
	PolicyCleanup      = "aquaflux-policy-controller"
	PolicyCleanupUser  = "system:serviceaccount:aquaflux-system:" + PolicyCleanup
	TenantRegistration = "water.aquaflux.ctf/registration-uid"
	TenantOperator     = "water.aquaflux.ctf/operator-uid"
)

var canonicalUID = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
)

type Identity struct {
	Username    string
	Namespace   string
	Certificate string
}

func DeriveIdentity(uid types.UID) Identity {
	if !canonicalUID.MatchString(string(uid)) {
		return Identity{}
	}

	suffix := strings.ReplaceAll(string(uid), "-", "")
	return Identity{Username: "operator-" + suffix, Namespace: "tenant-" + suffix}
}

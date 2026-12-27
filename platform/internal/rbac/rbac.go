package rbac

import "sort"

// Permission is a stable permission key enforced by backend routes and services.
// The UI may hide affordances based on /auth/me, but that is never the boundary.
type Permission string

const (
	PermCatalogRead       Permission = "catalog:read"
	PermRequestsCreate    Permission = "requests:create"
	PermRequestsReadOwn   Permission = "requests:read_own"
	PermRequestsCancelOwn Permission = "requests:cancel_own"
	PermDeliveryWeb       Permission = "delivery:web"
	PermDeliveryTelegram  Permission = "delivery:telegram"
	PermDeliveryGroup     Permission = "delivery:group_target"

	PermAdminQueueRead     Permission = "admin:queue:read"
	PermAdminQueueModify   Permission = "admin:queue:modify"
	PermAdminLibraryModify Permission = "admin:library:modify"
	PermAdminRightsReview  Permission = "admin:rights:review"
	PermAdminRightsRevoke  Permission = "admin:rights:revoke"
	PermAdminProvidersRead Permission = "admin:providers:read"
	PermAdminProvidersConf Permission = "admin:providers:configure"
	PermAdminTelegramConf  Permission = "admin:telegram:configure"
	PermAdminSecretsRotate Permission = "admin:secrets:rotate"
	PermAdminUsersManage   Permission = "admin:users:manage"
	PermAdminStorageConfig Permission = "admin:storage:configure"
	PermAdminLogsRead      Permission = "admin:logs:read"
	PermAdminBackupCreate  Permission = "admin:backup:create"
	PermAdminBackupRestore Permission = "admin:backup:restore_check"
	PermAdminDeliveryRecon Permission = "admin:delivery:reconcile"
	PermAdminMaintenance   Permission = "admin:maintenance:configure"
)

// Role names as stored in the roles table.
const (
	RoleUser      = "user"
	RoleModerator = "moderator"
	RoleOperator  = "operator"
	RoleAdmin     = "admin"
	RoleOwner     = "owner"
)

var basePermissions = []Permission{
	PermCatalogRead, PermRequestsCreate, PermRequestsReadOwn, PermRequestsCancelOwn,
	PermDeliveryWeb, PermDeliveryTelegram,
}

// DefaultRolePermissions is the seeded permission set for each role. Owner gets
// every permission; the migration seeds the same map, and a test asserts they agree.
func DefaultRolePermissions() map[string][]Permission {
	moderator := append(append([]Permission{}, basePermissions...), PermAdminLibraryModify, PermAdminRightsReview)
	operator := append(append([]Permission{}, moderator...),
		PermAdminQueueRead, PermAdminQueueModify, PermAdminProvidersRead,
		PermAdminLogsRead, PermAdminDeliveryRecon)
	admin := append(append([]Permission{}, operator...),
		PermAdminProvidersConf, PermAdminTelegramConf, PermAdminUsersManage,
		PermAdminStorageConfig, PermAdminRightsRevoke, PermAdminMaintenance)
	owner := append(append([]Permission{}, admin...),
		PermAdminSecretsRotate, PermAdminBackupCreate, PermAdminBackupRestore)
	return map[string][]Permission{
		RoleUser:      basePermissions,
		RoleModerator: dedupe(moderator),
		RoleOperator:  dedupe(operator),
		RoleAdmin:     dedupe(admin),
		RoleOwner:     dedupe(owner),
	}
}

// DownloadOnlyPermissions is the capability preset for a web-only user: no
// Telegram delivery at all, matching the spec's T48 acceptance scenario.
func DownloadOnlyPermissions() []Permission {
	return []Permission{PermCatalogRead, PermRequestsCreate, PermRequestsReadOwn,
		PermRequestsCancelOwn, PermDeliveryWeb}
}

func dedupe(in []Permission) []Permission {
	seen := make(map[Permission]struct{}, len(in))
	out := make([]Permission, 0, len(in))
	for _, p := range in {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Principal is the authenticated actor for one request.
type Principal struct {
	UserID      string
	Username    string
	Role        string
	SessionID   string
	Permissions map[Permission]bool
	// AllowedModes restricts which delivery capabilities the account may use; an
	// empty set means "whatever the admin preset allows".
	AllowedModes []string
}

// Can reports whether the principal holds perm.
func (p *Principal) Can(perm Permission) bool {
	if p == nil {
		return false
	}
	return p.Permissions[perm]
}

// IsAdminish reports whether the principal may see the admin surface at all.
func (p *Principal) IsAdminish() bool {
	if p == nil {
		return false
	}
	for perm := range p.Permissions {
		if len(perm) >= 6 && string(perm)[:6] == "admin:" {
			return true
		}
	}
	return false
}

// PermissionList renders permissions sorted for stable JSON.
func (p *Principal) PermissionList() []string {
	out := make([]string, 0, len(p.Permissions))
	for perm := range p.Permissions {
		out = append(out, string(perm))
	}
	sort.Strings(out)
	return out
}

// AllPermissions lists every permission key for admin UIs and tests.
func AllPermissions() []Permission {
	set := DefaultRolePermissions()[RoleOwner]
	return set
}

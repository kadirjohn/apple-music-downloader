package main

import (
	"fmt"
	"sort"

	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

func main() {
	m := rbac.DefaultRolePermissions()
	roleID := map[string]string{
		rbac.RoleUser: "rol_user", rbac.RoleModerator: "rol_moderator",
		rbac.RoleOperator: "rol_operator", rbac.RoleAdmin: "rol_admin", rbac.RoleOwner: "rol_owner",
	}
	names := []string{rbac.RoleUser, rbac.RoleModerator, rbac.RoleOperator, rbac.RoleAdmin, rbac.RoleOwner}
	fmt.Println("-- 002_seed_permissions: role permissions derived from rbac.DefaultRolePermissions().")
	fmt.Println("-- Regenerate with `go run ./internal/db/gen` after changing the permission map.")
	for _, n := range names {
		perms := m[n]
		sort.Slice(perms, func(i, j int) bool { return perms[i] < perms[j] })
		for _, p := range perms {
			fmt.Printf("INSERT OR IGNORE INTO role_permissions (role_id, permission_key) VALUES ('%s', '%s');\n", roleID[n], p)
		}
	}
}

package rbac

import (
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	t.Parallel()
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPassword("correct horse battery", hash); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := VerifyPassword("wrong horse battery", hash); err != ErrPasswordMismatch {
		t.Fatalf("expected mismatch, got %v", err)
	}
	if NeedsRehash(hash) {
		t.Fatal("fresh hash should not need rehash")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password must be rejected")
	}
	// Distinct salts must produce distinct hashes for the same password.
	other, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if other == hash {
		t.Fatal("hash is not salted")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=1,t=1,p=1$aa$bb", "$argon2id$v=99$m=1,t=1,p=1$aa$bb"} {
		if err := VerifyPassword("x", bad); err != ErrPasswordMismatch {
			t.Fatalf("%q: expected mismatch, got %v", bad, err)
		}
	}
	if !NeedsRehash("garbage") {
		t.Fatal("garbage hash should need rehash")
	}
}

func TestRolePermissionModel(t *testing.T) {
	t.Parallel()
	roles := DefaultRolePermissions()
	// Owners hold everything admins hold, plus secret/backup actions.
	admin := roles[RoleAdmin]
	if !contains(admin, PermAdminUsersManage) {
		t.Fatal("admin must manage users")
	}
	if contains(admin, PermAdminSecretsRotate) {
		t.Fatal("admin must not rotate secrets")
	}
	owner := roles[RoleOwner]
	if !contains(owner, PermAdminSecretsRotate) || !contains(owner, PermAdminBackupRestore) {
		t.Fatal("owner must hold secret/backup permissions")
	}
	user := roles[RoleUser]
	if contains(user, PermAdminQueueRead) {
		t.Fatal("plain user must not read the queue")
	}
	// Download-only users must have no Telegram capability at all (T48).
	for _, p := range DownloadOnlyPermissions() {
		if p == PermDeliveryTelegram || p == PermDeliveryGroup {
			t.Fatalf("download-only must not include %s", p)
		}
	}
	// Owner must be a superset of admin.
	for _, p := range admin {
		if !contains(owner, p) {
			t.Fatalf("owner missing %s", p)
		}
	}
}

func TestPrincipalCan(t *testing.T) {
	t.Parallel()
	p := &Principal{Permissions: map[Permission]bool{PermCatalogRead: true, PermAdminLogsRead: true}}
	if !p.Can(PermCatalogRead) {
		t.Fatal("expected permission")
	}
	if p.Can(PermDeliveryTelegram) {
		t.Fatal("unexpected permission")
	}
	if !p.IsAdminish() {
		t.Fatal("admin permission present but IsAdminish false")
	}
	var nilP *Principal
	if nilP.Can(PermCatalogRead) || nilP.IsAdminish() {
		t.Fatal("nil principal must deny")
	}
	if got := p.PermissionList(); len(got) != 2 || got[0] != "admin:logs:read" {
		t.Fatalf("permission list not sorted: %v", got)
	}
}

func contains(list []Permission, p Permission) bool {
	for _, x := range list {
		if x == p {
			return true
		}
	}
	return false
}

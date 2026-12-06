package handler

import (
	"strings"
	"testing"

	"analytics/services"
	"github.com/google/uuid"
)

func TestReportBaseScopeFieldStaffIncludesOwnParentOwnedRecords(t *testing.T) {
	orgID := uuid.New()
	userID := uuid.New()
	ds := &rbDataset{OrgExpr: "p.org_id", UserExpr: "p.salesperson_id"}

	where, args := rbBaseScope(ds, services.Principal{OrgID: orgID, UserID: userID, Role: services.RoleEmployee})

	if len(where) != 2 || len(args) != 2 {
		t.Fatalf("expected workspace and owner predicates with two arguments, got where=%v args=%v", where, args)
	}
	if !strings.Contains(where[0], "scope_org.workspace_id=client_workspace_id($1)") {
		t.Fatalf("missing workspace isolation: %s", where[0])
	}
	if where[1] != "p.salesperson_id = $2::uuid" {
		t.Fatalf("missing own-record scope: %s", where[1])
	}
	if args[0] != orgID || args[1] != userID {
		t.Fatalf("unexpected scope arguments: %v", args)
	}
}

func TestReportBaseScopeManagerKeepsOrganizationSubtree(t *testing.T) {
	orgID := uuid.New()
	ds := &rbDataset{OrgExpr: "p.org_id", UserExpr: "p.salesperson_id"}

	where, args := rbBaseScope(ds, services.Principal{OrgID: orgID, UserID: uuid.New(), Role: services.RoleManager})

	if len(where) != 1 || where[0] != "org_in_subtree(p.org_id, $1)" {
		t.Fatalf("unexpected manager scope: %v", where)
	}
	if len(args) != 1 || args[0] != orgID {
		t.Fatalf("unexpected manager arguments: %v", args)
	}
}

func TestReportBaseScopeUserDirectoryKeepsOrganizationSubtree(t *testing.T) {
	ds := &rbDataset{OrgExpr: "u.org_id"}
	where, args := rbBaseScope(ds, services.Principal{OrgID: uuid.New(), UserID: uuid.New(), Role: services.RoleEmployee})
	if len(where) != 1 || where[0] != "org_in_subtree(u.org_id, $1)" || len(args) != 1 {
		t.Fatalf("directory scope must remain organization based: where=%v args=%v", where, args)
	}
}

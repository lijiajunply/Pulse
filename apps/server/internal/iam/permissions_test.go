package iam

import "testing"

func TestPermissionMatrix(t *testing.T) {
	cases := []struct {
		role       ProjectRole
		action     Action
		production bool
		want       bool
	}{
		{RoleProjectAdmin, ActionPublishConfig, true, true},
		{RoleProjectAdmin, ActionManageDeletion, true, true},
		{RoleDeveloper, ActionEditDefinitions, true, true},
		{RoleDeveloper, ActionPublishConfig, false, false},
		{RoleDeveloper, ActionViewRealtime, false, true},
		{RoleDeveloper, ActionViewRealtime, true, false},
		{RoleAnalyst, ActionViewAggregate, true, true},
		{RoleAnalyst, ActionCreateInsight, true, true},
		{RoleAnalyst, ActionRequestExport, true, true},
		{RoleAnalyst, ActionManageExport, true, false},
		{RoleAnalyst, ActionViewRealtime, false, false},
		{RoleViewer, ActionViewAggregate, true, true},
		{RoleViewer, ActionCreateInsight, false, false},
		{RoleViewer, ActionManageKeys, false, false},
		{"unknown", ActionViewAggregate, false, false},
	}
	for _, tc := range cases {
		if got := Can(tc.role, tc.action, tc.production); got != tc.want {
			t.Errorf("Can(%s,%s,prod=%v)=%v want %v", tc.role, tc.action, tc.production, got, tc.want)
		}
	}
	if !CanManageWorkspace(WorkspaceOwner) || !CanManageWorkspace(WorkspaceAdmin) || CanManageWorkspace(WorkspaceMember) {
		t.Fatal("workspace role matrix mismatch")
	}
}

package main

import "testing"

func TestPrimaryAdminIsOnlyGlobalViewer(t *testing.T) {
	access := NewAccessControl(100, "200", "300")

	if !access.IsPrimaryAdmin(100) {
		t.Fatal("primary admin must have global visibility")
	}
	if access.IsPrimaryAdmin(200) {
		t.Fatal("secondary admin must not have global visibility")
	}
	if access.IsPrimaryAdmin(300) {
		t.Fatal("regular allowed user must not have global visibility")
	}
	if !access.IsAdmin(200) {
		t.Fatal("secondary admin role should remain intact")
	}
	if !access.IsAllowed(200) || !access.IsAllowed(300) {
		t.Fatal("configured users must retain allowed access")
	}
}

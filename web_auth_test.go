package main

import (
	"strconv"
	"testing"
	"time"
)

func TestWebSessionIsBoundToPrimaryAdmin(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ownerID := int64(100)
	expiresAt := now.Add(14 * 24 * time.Hour).Unix()
	uid := strconv.FormatInt(ownerID, 10)
	exp := strconv.FormatInt(expiresAt, 10)
	sig := signWebSession("test-secret", ownerID, expiresAt)

	if !validWebSession("test-secret", ownerID, uid, exp, sig, now) {
		t.Fatal("valid primary-admin session was rejected")
	}
	if validWebSession("test-secret", 200, uid, exp, sig, now) {
		t.Fatal("session must not authorize a different admin")
	}
	if validWebSession("wrong-secret", ownerID, uid, exp, sig, now) {
		t.Fatal("session must not authorize with a different secret")
	}
	if validWebSession("test-secret", ownerID, uid, exp, sig, now.Add(15*24*time.Hour)) {
		t.Fatal("expired session must be rejected")
	}
}

package auth

import "testing"

func TestPasswordHashAndVerify(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}
	h, err := HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !VerifyPassword("correct-horse-battery-staple", h) {
		t.Fatal("expected valid password to verify")
	}
	if VerifyPassword("wrong-password-123", h) {
		t.Fatal("expected wrong password to fail")
	}
	if VerifyPassword("anything", "") {
		t.Fatal("expected empty hash to fail")
	}
}

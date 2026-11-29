package ruspell

import "testing"

func TestVersionContract(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must not be empty")
	}
	if ABIVersion < 1 {
		t.Fatalf("ABIVersion must be >= 1, got %d", ABIVersion)
	}
	if ModelSchemaVersion < 1 {
		t.Fatalf("ModelSchemaVersion must be >= 1, got %d", ModelSchemaVersion)
	}
}

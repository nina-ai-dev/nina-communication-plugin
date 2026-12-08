package main

import (
	"bytes"
	"os"
	"testing"
)

// plugin/schema.go is what the generator writes now (go run ./internal/schemagen > plugin/schema.go).
func TestTheModulesSchemaIsCurrent(t *testing.T) {
	want, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../plugin/schema.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("plugin/schema.go is not current: go run ./internal/schemagen > plugin/schema.go")
	}
}

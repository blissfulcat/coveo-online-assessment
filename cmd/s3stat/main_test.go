package main

import "testing"

func TestVersionDefaults(t *testing.T) {
	if version == "" {
		t.Fatal("version must have a non-empty default")
	}
}

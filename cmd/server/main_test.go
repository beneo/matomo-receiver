package main

import "testing"

func TestSetupLogger(t *testing.T) {
	setupLogger("debug")
	setupLogger("info")
}


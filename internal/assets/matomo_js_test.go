package assets

import "testing"

func TestMatomoJSEmbedded(t *testing.T) {
	if len(MatomoJS) == 0 {
		t.Fatal("MatomoJS should not be empty")
	}
}


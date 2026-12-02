package tools

import "testing"

func TestServiceSummary(t *testing.T) {
	for status, want := range map[string]string{
		"partly_down": "Acme is partly down: API (down).",
		"down":        "Acme is down: API (down).",
	} {
		if got := serviceSummary(publicService{Name: "Acme", Status: status}, []string{"API (down)"}, nil); got != want {
			t.Errorf("%s: %q, want %q", status, got, want)
		}
	}
}

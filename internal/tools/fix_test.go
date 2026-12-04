package tools

import (
	"strings"
	"testing"
)

func TestPickGitHubAsksForWhatOnlyTheUserCanDo(t *testing.T) {
	slack := integration{UUID: "s", Provider: "slack", Name: "Acme"}
	if _, err := pickGitHub([]integration{slack}, "github"); err == nil || !strings.Contains(err.Error(), "Only the user can do this: ask them to connect GitHub") {
		t.Errorf("no GitHub: %v", err)
	}
	a := integration{UUID: "a", Provider: "github", Name: "acme/api"}
	b := integration{UUID: "b", Provider: "github", Name: "acme/web"}
	if _, err := pickGitHub([]integration{a, b}, "github"); err == nil || !strings.Contains(err.Error(), "GitHub (acme/api); GitHub (acme/web)") {
		t.Errorf("two GitHubs: %v", err)
	}
	if got, err := pickGitHub([]integration{a, b}, "acme/web"); err != nil || got.UUID != "b" {
		t.Errorf("by name: %v %v", got, err)
	}
}

func TestPickScheduleAsksForWhatOnlyTheUserCanDo(t *testing.T) {
	if _, err := pickSchedule(nil, ""); err == nil || !strings.Contains(err.Error(), "create one at https://app.upti.my/on-call (or give pageEmails instead)") {
		t.Errorf("no schedule: %v", err)
	}
	two := []onCallSchedule{{UUID: "1", Name: "Days"}, {UUID: "2", Name: "Nights"}}
	if _, err := pickSchedule(two, ""); err == nil || !strings.Contains(err.Error(), "Days, Nights") {
		t.Errorf("two schedules: %v", err)
	}
	if got, err := pickSchedule(two, "nights"); err != nil || got != "2" {
		t.Errorf("by name: %v %v", got, err)
	}
}

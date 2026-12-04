package tools

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOnCallSummary(t *testing.T) {
	jane := onCallPerson{Name: "Jane Doe", Email: "jane@example.com"}
	john := onCallPerson{Name: "John Roe", Email: "john@example.com"}
	from := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	now := onCallShift{Person: jane, From: from, Until: &until}

	cases := []struct {
		name string
		in   onCallSchedule
		want string
	}{
		{"now and next", onCallSchedule{Timezone: "Europe/Berlin", Now: &now, Shifts: []onCallShift{now, {Person: john, From: until}}},
			"Jane Doe until Fri 4 Dec 18:00 (Europe/Berlin), then John Roe."},
		{"covering", onCallSchedule{Timezone: "UTC", Now: &onCallShift{Person: john, From: from, Until: &until, CoversFor: &jane}, Shifts: []onCallShift{{Person: john}}},
			"John Roe (covering for Jane Doe) until Fri 4 Dec 17:00 (UTC)."},
		{"nobody takes over", onCallSchedule{Timezone: "UTC", Now: &onCallShift{Person: jane, From: from}, Shifts: []onCallShift{{Person: jane}}},
			"Jane Doe, nobody takes over in the next 7 days."},
		{"later", onCallSchedule{Timezone: "UTC", Shifts: []onCallShift{{Person: john, From: until}}},
			"Nobody is on call now; John Roe from Fri 4 Dec 17:00 (UTC)."},
		{"empty", onCallSchedule{Timezone: "UTC"}, "Nobody is on call in the next 7 days."},
	}
	for _, c := range cases {
		if got := onCallSummary(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAcknowledgeMessage(t *testing.T) {
	john := "John Roe"
	cases := []struct {
		in   acknowledgeOut
		want string
	}{
		{acknowledgeOut{Acknowledged: true, AcknowledgedAs: "Jane Doe", Status: "Acknowledged"}, "Acknowledged as Jane Doe; escalation stops."},
		{acknowledgeOut{AcknowledgedBy: &john, Status: "Investigating"}, "Already acknowledged by John Roe; nothing changed."},
		{acknowledgeOut{AcknowledgedBy: &john, Status: "Resolved"}, "Already resolved; nothing changed."},
	}
	for _, c := range cases {
		if got := acknowledgeMessage(c.in); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestIncidentDetailPagedAndAuthors(t *testing.T) {
	var inc incident
	payload := `{"uuid":"i1","status":"Acknowledged",
		"statusHistory":[{"fromStatus":"Created","toStatus":"Acknowledged","changedAt":"2026-12-04T09:26:00Z","authorFirstName":"Jane","authorLastName":"Doe"}],
		"pages":[{"name":"Jane Doe","pagedAt":"2026-12-04T09:24:00Z","deliveries":[{"channel":"email","status":"sent"},{"channel":"whatsapp","status":"failed"}]}]}`
	if err := json.Unmarshal([]byte(payload), &inc); err != nil {
		t.Fatal(err)
	}
	out := inc.detail()
	if len(out.Paged) != 1 || out.Paged[0].Channels != "email sent, whatsapp failed" {
		t.Errorf("paged = %+v", out.Paged)
	}
	if len(out.Timeline) != 1 || out.Timeline[0].By != "Jane Doe" {
		t.Errorf("timeline = %+v", out.Timeline)
	}
}

package tools

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata" // schedules name any IANA zone; the image has none

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/uptimy/mcp/internal/upstream"
)

// onCallSchedule is workflows' GET /v1/api/on-call entry: who's on now and the
// next week of shifts, as name and email.
type onCallSchedule struct {
	UUID     string        `json:"uuid"`
	Name     string        `json:"name"`
	Timezone string        `json:"timezone"`
	Now      *onCallShift  `json:"now"`
	Shifts   []onCallShift `json:"shifts"`
	UsedBy   []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	} `json:"usedBy"`
}

type onCallPerson struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type onCallShift struct {
	Person    onCallPerson  `json:"person"`
	From      time.Time     `json:"from"`
	Until     *time.Time    `json:"until,omitempty"`
	CoversFor *onCallPerson `json:"coversFor,omitempty"`
}

type onCallOut struct {
	Schedules []onCallScheduleOut `json:"schedules"`
}

type onCallScheduleOut struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	// Summary is the answer in one line: who to ping now and who's next.
	Summary string        `json:"summary"`
	Now     *onCallShift  `json:"now,omitempty"`
	Shifts  []onCallShift `json:"shifts"`
	// PagedBy names the enabled workflows that page from it; none means
	// nobody is paged from this schedule automatically.
	PagedBy []string `json:"pagedBy"`
}

func (t *toolset) getOnCall(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, onCallOut, error) {
	var res struct {
		Results []onCallSchedule `json:"results"`
	}
	if err := t.call(ctx, req, upstream.Workflows, http.MethodGet, "/v1/api/on-call", nil, nil, &res); err != nil {
		return nil, onCallOut{}, err
	}
	out := onCallOut{Schedules: make([]onCallScheduleOut, 0, len(res.Results))}
	for _, s := range res.Results {
		pagedBy := []string{}
		for _, w := range s.UsedBy {
			if w.Enabled {
				pagedBy = append(pagedBy, w.Name)
			}
		}
		shifts := s.Shifts
		if shifts == nil {
			shifts = []onCallShift{}
		}
		out.Schedules = append(out.Schedules, onCallScheduleOut{
			Name: s.Name, Timezone: s.Timezone, Summary: onCallSummary(s), Now: s.Now, Shifts: shifts, PagedBy: pagedBy,
		})
	}
	return nil, out, nil
}

// onCallSummary reads like "Jane Doe until Fri 4 Dec 18:00 (Europe/Berlin), then John Roe".
func onCallSummary(s onCallSchedule) string {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		loc = time.UTC
	}
	at := func(t time.Time) string { return t.In(loc).Format("Mon 2 Jan 15:04") + " (" + loc.String() + ")" }
	if s.Now == nil {
		if len(s.Shifts) == 0 {
			return "Nobody is on call in the next 7 days."
		}
		return "Nobody is on call now; " + s.Shifts[0].Person.Name + " from " + at(s.Shifts[0].From) + "."
	}
	var b strings.Builder
	b.WriteString(s.Now.Person.Name)
	if s.Now.CoversFor != nil {
		b.WriteString(" (covering for " + s.Now.CoversFor.Name + ")")
	}
	if s.Now.Until == nil {
		b.WriteString(", nobody takes over in the next 7 days.")
		return b.String()
	}
	b.WriteString(" until " + at(*s.Now.Until))
	if len(s.Shifts) > 1 {
		b.WriteString(", then " + s.Shifts[1].Person.Name)
	}
	b.WriteString(".")
	return b.String()
}

type acknowledgeOut struct {
	// Acknowledged is true when this call took the incident.
	Acknowledged bool `json:"acknowledged"`
	// AcknowledgedAs is who the key acknowledges as: the person it belongs to.
	AcknowledgedAs string `json:"acknowledgedAs"`
	// AcknowledgedBy is who has it now, if anyone.
	AcknowledgedBy *string `json:"acknowledgedBy,omitempty"`
	Status         string  `json:"status"`
	Message        string  `json:"message"`
}

func (t *toolset) acknowledgeIncident(ctx context.Context, req *mcp.CallToolRequest, in incidentIn) (*mcp.CallToolResult, acknowledgeOut, error) {
	if in.UUID == "" {
		return nil, acknowledgeOut{}, errors.New("uuid is required")
	}
	var out acknowledgeOut
	if err := t.call(ctx, req, upstream.Workflows, http.MethodPost, "/v1/api/incidents/"+url.PathEscape(in.UUID)+"/acknowledge", nil, nil, &out); err != nil {
		return nil, acknowledgeOut{}, err
	}
	out.Message = acknowledgeMessage(out)
	return nil, out, nil
}

func acknowledgeMessage(a acknowledgeOut) string {
	switch {
	case a.Acknowledged:
		return "Acknowledged as " + a.AcknowledgedAs + "; escalation stops."
	case a.Status == "Resolved":
		return "Already resolved; nothing changed."
	case a.AcknowledgedBy != nil:
		return "Already acknowledged by " + *a.AcknowledgedBy + "; nothing changed."
	default:
		return "Already past Created (" + a.Status + "); nothing changed."
	}
}

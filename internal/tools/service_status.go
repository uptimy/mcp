package tools

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/uptimy/mcp/internal/upstream"
)

// get_service_status answers "is <provider> down, and why?" for one public
// service: what our probes see now, the incidents they opened (the open ones
// with their timeline) and its uptime. Everything it reads is public: the
// api's catalog and the service workspace's incidents on workflows.

const (
	maxOpenIncidents   = 3
	maxRecentIncidents = 5
	maxIncidentEvents  = 10
)

type serviceStatusIn struct {
	Service string `json:"service" jsonschema:"the provider, by name, slug or domain: e.g. GitHub, github or api.github.com (get_dependencies lists them)"`
}

type serviceStatusProbe struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Meaning string `json:"meaning"`
	Status  string `json:"status"`
	// When the probe last changed status.
	Since        *string  `json:"since,omitempty"`
	LatencyP50Ms *int     `json:"latencyP50Ms,omitempty"`
	Uptime24h    *float64 `json:"uptime24h,omitempty"`
	// Regions with failed checks today (UTC) and their share of passing checks.
	RegionsFailingToday []string `json:"regionsFailingToday,omitempty"`
}

type serviceIncidentEvent struct {
	At      string  `json:"at"`
	State   string  `json:"state"`
	Message *string `json:"message,omitempty"`
}

type serviceIncident struct {
	UUID            string                 `json:"uuid"`
	Title           string                 `json:"title"`
	Probe           string                 `json:"probe,omitempty"`
	Severity        string                 `json:"severity"`
	Status          string                 `json:"status"`
	StartedAt       string                 `json:"startedAt"`
	ResolvedAt      *string                `json:"resolvedAt,omitempty"`
	DurationMinutes int                    `json:"durationMinutes"`
	Description     *string                `json:"description,omitempty"`
	Events          []serviceIncidentEvent `json:"events,omitempty"`
	Updates         []string               `json:"updates,omitempty"`
}

type serviceStatusOut struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// One line to repeat to the user.
	Summary           string               `json:"summary"`
	Page              string               `json:"page"`
	OfficialStatusURL *string              `json:"officialStatusUrl,omitempty"`
	Probes            []serviceStatusProbe `json:"probes"`
	OpenIncidents     []serviceIncident    `json:"openIncidents"`
	RecentIncidents   []serviceIncident    `json:"recentIncidents"`
	Uptime            *struct {
		H24 float64 `json:"24h"`
		D7  float64 `json:"7d"`
		D30 float64 `json:"30d"`
	} `json:"uptime,omitempty"`
	IncidentsLast30Days     int      `json:"incidentsLast30Days"`
	DowntimeMinutes30Days   int      `json:"downtimeMinutes30Days"`
	FollowedByThisWorkspace bool     `json:"followedByThisWorkspace"`
	Warnings                []string `json:"warnings,omitempty"`
}

type publicIncident struct {
	UUID            string  `json:"uuid"`
	Title           string  `json:"title"`
	Status          string  `json:"status"`
	Severity        string  `json:"severity"`
	SourceUUID      *string `json:"sourceUuid"`
	StartedAt       string  `json:"startedAt"`
	ResolvedAt      *string `json:"resolvedAt"`
	DurationMinutes int     `json:"durationMinutes"`
}

type publicIncidents struct {
	Incidents []publicIncident `json:"incidents"`
	Stats     struct {
		Last30Days            int `json:"last30Days"`
		DowntimeMinutes30Days int `json:"downtimeMinutes30Days"`
	} `json:"stats"`
}

func (t *toolset) serviceIncidents(ctx context.Context, req *mcp.CallToolRequest, workspaceID int, state string, perPage int) (publicIncidents, error) {
	var out publicIncidents
	q := url.Values{"state": {state}, "perPage": {strconv.Itoa(perPage)}, "sortBy": {"startedAt"}, "sortDirection": {"DESC"}}
	err := t.call(ctx, req, upstream.Workflows, http.MethodGet, "/v1/public/workspaces/"+strconv.Itoa(workspaceID)+"/incidents", q, nil, &out)
	return out, err
}

// findService matches a slug, a name or a domain against the catalog.
func findService(services []publicService, query string) (publicService, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	q = strings.TrimPrefix(strings.TrimPrefix(q, "https://"), "http://")
	if q == "" {
		return publicService{}, errors.New("service is required, e.g. GitHub")
	}
	for _, s := range services {
		if s.Slug == q || strings.ToLower(s.Name) == q {
			return s, nil
		}
	}
	// A domain or a looser name: api.github.com, "github status", Open AI.
	compact := strings.NewReplacer(" ", "", "-", "", ".", "").Replace
	var matches []publicService
	for _, s := range services {
		if strings.Contains(compact(q), compact(s.Slug)) || strings.Contains(compact(strings.ToLower(s.Name)), compact(q)) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	names := make([]string, 0, len(matches))
	for _, s := range matches {
		names = append(names, s.Slug)
	}
	if len(matches) > 1 {
		return publicService{}, errors.New(strconv.Quote(query) + " matches " + strings.Join(names, ", ") + "; pass one of these slugs")
	}
	return publicService{}, errors.New("Uptimy doesn't measure " + strconv.Quote(query) + "; get_dependencies lists the services it does")
}

func (t *toolset) getServiceStatus(ctx context.Context, req *mcp.CallToolRequest, in serviceStatusIn) (*mcp.CallToolResult, serviceStatusOut, error) {
	services, err := t.catalog(ctx, req)
	if err != nil {
		return nil, serviceStatusOut{}, err
	}
	found, err := findService(services, in.Service)
	if err != nil {
		return nil, serviceStatusOut{}, err
	}
	s, probes, err := t.service(ctx, req, found.Slug)
	if err != nil {
		return nil, serviceStatusOut{}, err
	}

	out := serviceStatusOut{
		Slug: s.Slug, Name: s.Name, Status: s.Status,
		Page:              "https://www.upti.my/status/" + s.Slug,
		OfficialStatusURL: found.OfficialStatusURL,
		Probes:            make([]serviceStatusProbe, 0, len(probes)),
		OpenIncidents:     []serviceIncident{},
		RecentIncidents:   []serviceIncident{},
	}
	labels := map[string]string{}
	for _, p := range probes {
		labels[p.ApplicationUUID] = p.Label
	}

	avail, errAvail := t.availability(ctx, req)
	a, haveUptime := avail[s.WorkspaceID]
	if errAvail != nil {
		out.Warnings = append(out.Warnings, "uptime unavailable: "+errAvail.Error())
	} else if haveUptime {
		out.Uptime = &struct {
			H24 float64 `json:"24h"`
			D7  float64 `json:"7d"`
			D30 float64 `json:"30d"`
		}{a.Uptime.D1, a.Uptime.D7, a.Uptime.D30}
	}

	var failing []string
	for _, p := range probes {
		row := serviceStatusProbe{Key: p.Key, Label: p.Label, Meaning: p.Meaning, Status: p.Status, Since: p.LastStatusUpdate, LatencyP50Ms: p.LatencyP50Ms}
		if haveUptime {
			u := a.probeUptime(p.ApplicationUUID).D1
			row.Uptime24h = &u
		}
		for _, r := range p.Regions {
			if r.UptimeToday != nil && *r.UptimeToday < 100 {
				row.RegionsFailingToday = append(row.RegionsFailingToday, r.Name+" "+strconv.FormatFloat(*r.UptimeToday, 'f', -1, 64)+"%")
			}
		}
		if p.Status != "operational" && p.Status != "unknown" {
			failing = append(failing, p.Label+" ("+p.Status+")")
		}
		out.Probes = append(out.Probes, row)
	}

	open, err := t.serviceIncidents(ctx, req, s.WorkspaceID, "ongoing", maxOpenIncidents)
	if err != nil {
		out.Warnings = append(out.Warnings, "incidents unavailable: "+err.Error())
	} else {
		out.IncidentsLast30Days = open.Stats.Last30Days
		out.DowntimeMinutes30Days = open.Stats.DowntimeMinutes30Days
		for _, i := range open.Incidents {
			out.OpenIncidents = append(out.OpenIncidents, t.incidentWithTimeline(ctx, req, s.WorkspaceID, i, labels))
		}
	}
	if recent, err := t.serviceIncidents(ctx, req, s.WorkspaceID, "resolved", maxRecentIncidents); err == nil {
		for _, i := range recent.Incidents {
			out.RecentIncidents = append(out.RecentIncidents, toServiceIncident(i, labels))
		}
	}

	if follows, err := t.follows(ctx, req); err == nil {
		out.FollowedByThisWorkspace = len(follows[s.WorkspaceID]) > 0
	}

	out.Summary = serviceSummary(s, failing, out.OpenIncidents)
	return nil, out, nil
}

// incidentWithTimeline adds an open incident's last events and public updates.
func (t *toolset) incidentWithTimeline(ctx context.Context, req *mcp.CallToolRequest, workspaceID int, i publicIncident, labels map[string]string) serviceIncident {
	out := toServiceIncident(i, labels)
	var d struct {
		Description *string `json:"description"`
		Events      []struct {
			At      string  `json:"at"`
			State   string  `json:"state"`
			Message *string `json:"message"`
		} `json:"events"`
		Updates []struct {
			Message string `json:"message"`
		} `json:"updates"`
	}
	path := "/v1/public/workspaces/" + strconv.Itoa(workspaceID) + "/incidents/" + url.PathEscape(i.UUID)
	if err := t.call(ctx, req, upstream.Workflows, http.MethodGet, path, nil, nil, &d); err != nil {
		return out
	}
	out.Description = d.Description
	events := d.Events
	if len(events) > maxIncidentEvents {
		events = events[len(events)-maxIncidentEvents:]
	}
	for _, e := range events {
		out.Events = append(out.Events, serviceIncidentEvent{At: e.At, State: e.State, Message: e.Message})
	}
	for _, u := range d.Updates {
		out.Updates = append(out.Updates, u.Message)
	}
	return out
}

func toServiceIncident(i publicIncident, labels map[string]string) serviceIncident {
	out := serviceIncident{UUID: i.UUID, Title: i.Title, Severity: i.Severity, Status: i.Status, StartedAt: i.StartedAt, ResolvedAt: i.ResolvedAt, DurationMinutes: i.DurationMinutes}
	if i.SourceUUID != nil {
		out.Probe = labels[*i.SourceUUID]
	}
	return out
}

func serviceSummary(s publicService, failing []string, open []serviceIncident) string {
	switch {
	case s.Status == "operational" && len(open) == 0:
		return s.Name + " is up: every probe passes from every region."
	case s.Status == "unknown":
		return "No recent probe results for " + s.Name + "."
	}
	msg := s.Name + " is " + s.Status
	if s.Status == "down" {
		msg = s.Name + " is down"
	}
	if len(failing) > 0 {
		msg += ": " + strings.Join(failing, ", ")
	}
	if len(open) > 0 {
		msg += ". Open incident since " + open[0].StartedAt + " (" + strconv.Itoa(open[0].DurationMinutes) + " min)"
	}
	return msg + "."
}

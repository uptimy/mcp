package tools

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/uptimy/mcp/internal/upstream"
)

const (
	// verifyMaxMonitors bounds one call: each monitor is a trigger and a
	// results read per poll.
	verifyMaxMonitors = 20
	// verifyClockSlack starts the results window a little before the trigger,
	// so a checker clock slightly behind ours still counts.
	verifyClockSlack = 5 * time.Second
	// verifyGiveUp: a region that hasn't reported this long after the
	// trigger isn't going to; it fails as missing.
	verifyGiveUp = 5 * time.Minute
)

// One call waits at most verifyWait, below the tool-call timeouts of common
// MCP clients; the caller passes since back to keep waiting. Vars for tests.
var (
	verifyWait = 45 * time.Second
	verifyPoll = 3 * time.Second
)

type verifyIn struct {
	UUIDs []string `json:"uuids" jsonschema:"website/API monitor UUIDs from get_status_overview (at most 20)"`
	Since string   `json:"since,omitempty" jsonschema:"only to keep waiting: the since a previous verify_monitors call returned. The checks aren't run again."`
}

type verifyRegion struct {
	Region         string   `json:"region"`
	Result         string   `json:"result"` // passed, failed, pending, missing
	CheckedAt      string   `json:"checkedAt,omitempty"`
	ResponseTimeMs *float64 `json:"responseTimeMs,omitempty"`
	StatusCode     *int     `json:"statusCode,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type verifyMonitor struct {
	UUID    string         `json:"uuid"`
	Name    string         `json:"name"`
	Passed  bool           `json:"passed"`
	Regions []verifyRegion `json:"regions"`
}

type verifySkip struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type verifyOut struct {
	// Passed: every region of every monitor passed. Done: every region has
	// reported (or given up); while false, call again with since.
	Passed   bool            `json:"passed"`
	Done     bool            `json:"done"`
	Since    string          `json:"since"`
	Monitors []verifyMonitor `json:"monitors"`
	Skipped  []verifySkip    `json:"skipped"`
	Note     string          `json:"note"`
}

// verifyRow is one analytics result with the fields verify reads.
type verifyRow struct {
	result
	Success bool `json:"success"`
}

func (t *toolset) verifyMonitors(ctx context.Context, req *mcp.CallToolRequest, in verifyIn) (*mcp.CallToolResult, verifyOut, error) {
	if len(in.UUIDs) == 0 {
		return nil, verifyOut{}, errors.New("uuids is required: the website/API monitors to verify, from get_status_overview")
	}
	if len(in.UUIDs) > verifyMaxMonitors {
		return nil, verifyOut{}, errors.New("at most 20 monitors per call")
	}
	out := verifyOut{Monitors: []verifyMonitor{}, Skipped: []verifySkip{}}
	var targets []healthcheck
	seen := map[string]bool{}
	for _, uuid := range in.UUIDs {
		if seen[uuid] {
			continue
		}
		seen[uuid] = true
		m, err := t.findMonitor(ctx, req, uuid)
		if err != nil {
			return nil, verifyOut{}, err
		}
		switch h := m.healthcheck; {
		case h == nil:
			out.Skipped = append(out.Skipped, verifySkip{UUID: uuid, Name: m.heartbeat.Name, Reason: "a heartbeat waits for check-ins from its job and can't be run on demand"})
		case h.ManagedByLocationUUID != nil && *h.ManagedByLocationUUID != "":
			out.Skipped = append(out.Skipped, verifySkip{UUID: uuid, Name: h.Application.Name, Reason: "an Uptimy Agent runs it, so Cloud can't trigger it"})
		case len(h.Schedulers) == 0:
			out.Skipped = append(out.Skipped, verifySkip{UUID: uuid, Name: h.Application.Name, Reason: "it runs in no region"})
		default:
			targets = append(targets, *h)
		}
	}
	if len(targets) == 0 {
		return nil, verifyOut{}, errors.New("none of these monitors can be run on demand: " + skipNames(out.Skipped))
	}

	now := time.Now()
	since := now.Add(-verifyClockSlack)
	if in.Since == "" {
		for _, h := range targets {
			if err := t.call(ctx, req, upstream.API, http.MethodPatch, "/v1/api/healthchecks/"+url.PathEscape(h.UUID)+"/trigger", nil, nil, nil); err != nil {
				return nil, verifyOut{}, err
			}
		}
	} else {
		s, err := time.Parse(time.RFC3339Nano, in.Since)
		if err != nil {
			return nil, verifyOut{}, errors.New("since must be the since a previous verify_monitors call returned")
		}
		since = s
	}
	out.Since = since.UTC().Format(time.RFC3339Nano)

	// Poll until every region has reported, this call's wait runs out, or
	// it's too late for the rest to report.
	got := map[string]map[string]verifyRow{}
	deadline := now.Add(verifyWait)
	for {
		for _, h := range targets {
			rows, err := t.verifyResults(ctx, req, h.UUID, since)
			if err != nil {
				return nil, verifyOut{}, err
			}
			got[h.UUID] = firstManualResults(rows, h)
		}
		if allReported(targets, got) || !time.Now().Before(deadline) || time.Since(since) >= verifyGiveUp {
			break
		}
		select {
		case <-ctx.Done():
			return nil, verifyOut{}, ctx.Err()
		case <-time.After(verifyPoll):
		}
	}

	gaveUp := time.Since(since) >= verifyGiveUp
	out.Passed, out.Done = true, true
	for _, h := range targets {
		vm := verifyMonitor{UUID: h.UUID, Name: h.Application.Name, Passed: true, Regions: []verifyRegion{}}
		for _, s := range h.Schedulers {
			r := verifyRegion{Region: s.Name}
			row, ok := got[h.UUID][strings.ToLower(s.UUID)]
			switch {
			case !ok && gaveUp:
				r.Result = "missing"
			case !ok:
				r.Result, out.Done = "pending", false
			case row.Success:
				r.Result = "passed"
			default:
				r.Result = "failed"
			}
			if ok {
				r.CheckedAt, r.ResponseTimeMs, r.StatusCode = row.CheckedAt, row.ResponseTimeMs, row.StatusCode
				if !row.Success {
					r.Error = rowError(row)
				}
			}
			if r.Result != "passed" {
				vm.Passed = false
			}
			vm.Regions = append(vm.Regions, r)
		}
		if !vm.Passed {
			out.Passed = false
		}
		out.Monitors = append(out.Monitors, vm)
	}
	switch {
	case !out.Done:
		out.Note = "Some regions haven't reported yet. Call verify_monitors again with the same uuids and this since to keep waiting; it won't run the checks again."
	case out.Passed:
		out.Note = "Every region of every monitor passed."
	default:
		out.Note = "A region failed or didn't report. A failed check was already rechecked by its region, as on a scheduled run. Read error and statusCode, fix or roll back, then verify again."
	}
	return nil, out, nil
}

func (t *toolset) verifyResults(ctx context.Context, req *mcp.CallToolRequest, hc string, since time.Time) ([]verifyRow, error) {
	var res struct {
		Results []verifyRow `json:"results"`
	}
	q := url.Values{"from": {since.UTC().Format(time.RFC3339Nano)}, "limit": {"200"}}
	err := t.call(ctx, req, upstream.Analytics, http.MethodGet, "/v1/api/healthchecks/"+url.PathEscape(hc)+"/results", q, nil, &res)
	return res.Results, err
}

// firstManualResults picks, per region of the monitor (lowercased scheduler
// uuid), the earliest manual run in rows (newest first): the one this
// verify triggered, not a later one somebody else did.
func firstManualResults(rows []verifyRow, h healthcheck) map[string]verifyRow {
	wanted := map[string]bool{}
	for _, s := range h.Schedulers {
		wanted[strings.ToLower(s.UUID)] = true
	}
	out := map[string]verifyRow{}
	for _, r := range rows {
		id := strings.ToLower(r.Scheduler)
		if r.Trigger == "manual" && wanted[id] {
			out[id] = r
		}
	}
	return out
}

func allReported(targets []healthcheck, got map[string]map[string]verifyRow) bool {
	for _, h := range targets {
		if len(got[h.UUID]) < len(h.Schedulers) {
			return false
		}
	}
	return true
}

func rowError(r verifyRow) string {
	switch {
	case r.ErrorMessage != nil && *r.ErrorMessage != "":
		return *r.ErrorMessage
	case r.ErrorClass != nil:
		return *r.ErrorClass
	default:
		return "check failed"
	}
}

func skipNames(skipped []verifySkip) string {
	parts := make([]string, 0, len(skipped))
	for _, s := range skipped {
		parts = append(parts, s.Name+" ("+s.Reason+")")
	}
	return strings.Join(parts, "; ")
}

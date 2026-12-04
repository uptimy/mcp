package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uptimy/mcp/internal/upstream"
)

func TestFirstManualResultsTakesTheEarliestManualRunPerRegion(t *testing.T) {
	var h healthcheck
	if err := json.Unmarshal([]byte(`{"schedulers":[{"uuid":"S-FRA","name":"Frankfurt"},{"uuid":"s-sin","name":"Singapore"}]}`), &h); err != nil {
		t.Fatal(err)
	}
	newest := []verifyRow{
		{result: result{CheckedAt: "t4", Scheduler: "s-fra", Trigger: "manual"}, Success: true},
		{result: result{CheckedAt: "t3", Scheduler: "s-sin", Trigger: "scheduled"}, Success: true},
		{result: result{CheckedAt: "t2", Scheduler: "S-FRA", Trigger: "manual"}},
		{result: result{CheckedAt: "t1", Scheduler: "s-other", Trigger: "manual"}, Success: true},
	}
	got := firstManualResults(newest, h)
	if len(got) != 1 {
		t.Fatalf("got %d regions; want only Frankfurt (Singapore's run was scheduled, s-other isn't the monitor's)", len(got))
	}
	if r := got["s-fra"]; r.CheckedAt != "t2" || r.Success {
		t.Errorf("Frankfurt = %+v; want the earliest manual run (t2, failed), uuids in any case", r)
	}
	if allReported([]healthcheck{h}, map[string]map[string]verifyRow{"": got}) {
		t.Error("one of two regions reported is not all")
	}
}

// The first call runs the checks, then reads results until every region
// has reported: Frankfurt passes, Singapore fails after its recheck.
func TestVerifyMonitorsRunsTheChecksAndWaits(t *testing.T) {
	verifyPoll = 10 * time.Millisecond
	var mu sync.Mutex
	triggered, reads := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/api/healthchecks/hc-1/trigger":
			triggered++
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/api/healthchecks/hc-1":
			_, _ = io.WriteString(w, `{"data":{"uuid":"hc-1","application":{"name":"Checkout API"},"schedulers":[{"uuid":"s-fra","name":"Frankfurt"},{"uuid":"s-sin","name":"Singapore"}]}}`)
		case r.URL.Path == "/v1/api/healthchecks/hc-1/results":
			reads++
			rows := `{"checkedAt":"t1","schedulerUuid":"s-fra","trigger":"manual","success":true,"responseTimeMs":95,"statusCode":200}`
			if reads > 1 { // Singapore reports a round later
				rows = `{"checkedAt":"t2","schedulerUuid":"s-sin","trigger":"manual","success":false,"statusCode":502,"errorMessage":"HTTP 502"},` + rows
			}
			_, _ = io.WriteString(w, `{"data":{"results":[`+rows+`]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ts := &toolset{up: upstream.New(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)}

	_, out, err := ts.verifyMonitors(context.Background(), nil, verifyIn{UUIDs: []string{"hc-1", "hc-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if triggered != 1 || reads != 2 {
		t.Errorf("triggered %d, read results %d times; want 1 trigger (uuids deduplicated) and a second read for Singapore", triggered, reads)
	}
	if out.Passed || !out.Done || out.Since == "" {
		t.Fatalf("out = %+v; want done, failed, with since", out)
	}
	regions := out.Monitors[0].Regions
	if regions[0].Result != "passed" || regions[1].Result != "failed" || regions[1].Error != "HTTP 502" || !strings.Contains(out.Note, "failed") {
		t.Errorf("regions = %+v, note %q", regions, out.Note)
	}
}

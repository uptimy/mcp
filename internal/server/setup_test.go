package server_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestSuggestMonitorsMarksWhatsMonitored(t *testing.T) {
	cs, _, _ := setup(t)
	out := call(t, cs, "suggest_monitors", map[string]any{"domain": "acme.test"})

	if out["canAdd"] != float64(8) {
		t.Errorf("canAdd = %v, want 8", out["canAdd"])
	}
	s := out["suggestions"].([]any)
	if len(s) != 4 {
		t.Fatalf("got %d suggestions, want 4", len(s))
	}
	apex, api, ssl := s[0].(map[string]any), s[1].(map[string]any), s[2].(map[string]any)
	if apex["alreadyMonitored"] != true {
		t.Errorf("acme.test is checked by hc-ok: %v", apex)
	}
	// A 404 answer isn't taken as "up": the suggestion expects 200.
	if api["expectedStatusCode"] != float64(200) {
		t.Errorf("api suggestion = %v", api)
	}
	// hc-down checks a health endpoint on the same host: the host is monitored.
	if api["alreadyMonitored"] != true || api["note"] != "already checked at https://api.acme.test/health" {
		t.Errorf("api suggestion = %v", api)
	}
	if ssl["type"] != "ssl" || ssl["target"] != "acme.test" || ssl["alreadyMonitored"] != false {
		t.Errorf("ssl suggestion = %v", ssl)
	}
	browser := s[3].(map[string]any)
	if browser["type"] != "browser" || browser["script"] != "await step('Open pricing')" || browser["alreadyMonitored"] != false ||
		browser["note"] != "Buyers compare plans here. Steps: Open the homepage, Open pricing" || browser["expectedStatusCode"] != nil {
		t.Errorf("browser suggestion = %v", browser)
	}
	if out["canAddBrowser"] != float64(4) {
		t.Errorf("canAddBrowser = %v, want 4", out["canAddBrowser"])
	}
}

// Browser checks run where a browser can, every 5 minutes at most; two on the
// same page are two monitors.
func TestAddMonitorsBrowser(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_monitors", map[string]any{"intervalSeconds": 60, "monitors": []any{
		map[string]any{"type": "browser", "target": "https://acme.test", "name": "Pricing", "script": "await step('a')"},
		map[string]any{"type": "browser", "target": "https://acme.test", "script": "await step('b')"},
		map[string]any{"type": "browser", "target": "https://acme.test", "script": " await step('b')\n"},
	}})
	if skipped := out["alreadyMonitored"].([]any); len(skipped) != 1 {
		t.Errorf("the same script twice should be added once: %v", skipped)
	}
	items := fake.write("POST /v1/api/healthchecks/bulk")["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("bulk items = %d, want 2", len(items))
	}
	hc := items[0].(map[string]any)["healthcheck"].(map[string]any)
	if hc["healthcheckTypeId"] != float64(8) || hc["intervalSeconds"] != float64(300) || fmt.Sprint(hc["config"]) != "map[browser:chromium script:await step('a')]" {
		t.Errorf("healthcheck = %v", hc)
	}
	if s := hc["schedulers"].([]any); len(s) != 1 || s[0].(map[string]any)["name"] != "Frankfurt" {
		t.Errorf("schedulers = %v", s)
	}
	if r := out["added"].([]any)[0].(map[string]any)["regions"].([]any); len(r) != 1 || r[0] != "Frankfurt" {
		t.Errorf("regions = %v", r)
	}
	for _, m := range []map[string]any{{"type": "browser", "target": "https://acme.test"}, {"target": "https://acme.test", "script": "x"}} {
		if got := callErr(t, cs, "add_monitors", map[string]any{"monitors": []any{m}}); !strings.Contains(got, "script is required for browser monitors") {
			t.Errorf("%v: error %q", m, got)
		}
	}
}

func TestAddMonitorsUsesSetupDefaults(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_monitors", map[string]any{
		"monitors": []any{
			map[string]any{"target": "api.acme.test"},
			map[string]any{"type": "ssl", "target": "https://acme.test/login"},
			map[string]any{"target": "https://acme.test/"}, // hc-ok already checks it
		},
		"tags": []any{"prod"},
	})

	if skipped := out["alreadyMonitored"].([]any); len(skipped) != 1 || skipped[0] != "https://acme.test/" {
		t.Errorf("alreadyMonitored = %v", skipped)
	}
	if added := out["added"].([]any); len(added) != 2 || added[0].(map[string]any)["uuid"] != "hc-new1" {
		t.Errorf("added = %v", added)
	}

	items := fake.write("POST /v1/api/healthchecks/bulk")["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("bulk items = %d, want 2", len(items))
	}
	http := items[0].(map[string]any)["healthcheck"].(map[string]any)
	if http["intervalSeconds"] != float64(60) || http["healthcheckTypeId"] != float64(1) || len(http["schedulers"].([]any)) != 2 {
		t.Errorf("http healthcheck = %v", http)
	}
	if cfg := http["config"].(map[string]any); cfg["uri"] != "https://api.acme.test" || cfg["method"] != "GET" || fmt.Sprint(cfg["assertions"]) != "[map[op:eq source:status value:200]]" || len(cfg) != 3 {
		t.Errorf("http config = %v", cfg)
	}
	ssl := items[1].(map[string]any)
	if ssl["applicationName"] != "acme.test SSL" {
		t.Errorf("ssl name = %v", ssl["applicationName"])
	}
	sslHC := ssl["healthcheck"].(map[string]any)
	if cfg := sslHC["config"].(map[string]any); sslHC["intervalSeconds"] != float64(3600) || cfg["host"] != "acme.test" || cfg["port"] != float64(443) {
		t.Errorf("ssl healthcheck = %v", sslHC)
	}
	if tags := fake.write("PUT /v1/api/applications/app-new2/healthchecks/tags/")["tagIds"].([]any); len(tags) != 1 || tags[0] != float64(7) {
		t.Errorf("tagIds = %v", tags)
	}
}

func TestAddMonitorsRaisesIntervalToPlanFloor(t *testing.T) {
	cs, fake, _ := setup(t)
	call(t, cs, "add_monitors", map[string]any{"monitors": []any{map[string]any{"type": "ping", "target": "db.acme.test"}}, "intervalSeconds": 10})
	hc := fake.write("POST /v1/api/healthchecks/bulk")["items"].([]any)[0].(map[string]any)["healthcheck"].(map[string]any)
	if hc["intervalSeconds"] != float64(30) {
		t.Errorf("interval = %v, want the plan's 30", hc["intervalSeconds"])
	}
}

// An MCP server is checked by URL, without a key; an http check of the same
// URL doesn't make it a duplicate.
func TestAddMonitorsMCP(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_monitors", map[string]any{"monitors": []any{
		map[string]any{"type": "mcp", "target": "acme.test/"},
		map[string]any{"type": "MCP", "target": "https://acme.test"},
	}})
	if skipped := out["alreadyMonitored"].([]any); len(skipped) != 1 {
		t.Errorf("the same MCP URL twice should be added once: %v", skipped)
	}
	item := fake.write("POST /v1/api/healthchecks/bulk")["items"].([]any)[0].(map[string]any)
	hc := item["healthcheck"].(map[string]any)
	cfg := hc["config"].(map[string]any)
	if item["applicationName"] != "acme.test MCP" || hc["healthcheckTypeId"] != float64(13) || cfg["uri"] != "https://acme.test/" || len(cfg["headers"].(map[string]any)) != 0 {
		t.Errorf("mcp item = %v", item)
	}
}

func TestAddMonitorsChecksTargets(t *testing.T) {
	cs, _, _ := setup(t)
	if msg := callErr(t, cs, "add_monitors", map[string]any{"monitors": []any{map[string]any{"type": "tcp", "target": "db.acme.test"}}}); !strings.Contains(msg, "needs a port") {
		t.Errorf("tcp without port: %s", msg)
	}
	if msg := callErr(t, cs, "add_monitors", map[string]any{"monitors": []any{map[string]any{"type": "dns", "target": "acme.test", "recordType": "SOA"}}}); !strings.Contains(msg, "isn't supported") {
		t.Errorf("dns SOA: %s", msg)
	}
}

func TestAddCronMonitor(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_cron_monitor", map[string]any{"name": "Queue worker", "everySeconds": 300})
	body := fake.write("POST /v1/api/heartbeat-monitors/")
	if body["intervalSeconds"] != float64(300) || body["graceSeconds"] != float64(300) || body["cron"] != nil {
		t.Errorf("create body = %v", body)
	}
	if out["pingUrl"] != "https://ping.upti.my/pubnew" || !strings.Contains(out["howToPing"].(string), "curl") || out["alreadyExisted"] != false {
		t.Errorf("out = %v", out)
	}

	if msg := callErr(t, cs, "add_cron_monitor", map[string]any{"name": "Report", "everySeconds": 60, "cron": "0 9 * * *"}); !strings.Contains(msg, "either") {
		t.Errorf("both schedules: %s", msg)
	}
}

func TestAddCronMonitorReturnsExistingByName(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_cron_monitor", map[string]any{"name": "nightly BACKUP", "cron": "0 2 * * *"})
	if out["uuid"] != "hb-1" || out["alreadyExisted"] != true {
		t.Errorf("out = %v", out)
	}
	if body := fake.write("POST /v1/api/heartbeat-monitors/"); body != nil {
		t.Errorf("created a duplicate: %v", body)
	}
}

func TestCreateStatusPageIsPrivateByDefault(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "create_status_page", map[string]any{"name": "Acme Public", "monitorUuids": []any{"hc-down", "hb-1"}})

	if page := fake.write("POST /v1/api/status-pages/"); page["public"] != false || page["name"] != "Acme Public" {
		t.Errorf("page = %v", page)
	}
	entries := fake.write("POST /v1/api/status-pages/sp-new/groups/")["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %v", entries)
	}
	// A check is shown as its application; a heartbeat as itself.
	first, second := entries[0].(map[string]any), entries[1].(map[string]any)
	if first["kind"] != "service" || first["applicationUuid"] != "app-down" || first["order"] != float64(0) {
		t.Errorf("first entry = %v", first)
	}
	if second["kind"] != "heartbeat" || second["heartbeatMonitorUuid"] != "hb-1" || second["order"] != float64(1) {
		t.Errorf("second entry = %v", second)
	}
	if out["url"] != "https://acme-public.upti.my" || out["public"] != false {
		t.Errorf("out = %v", out)
	}
}

func TestAddToStatusPageKeepsRowsAndSkipsShownOnes(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_to_status_page", map[string]any{"statusPageUuid": "sp-1", "monitorUuids": []any{"hc-ok", "hb-1"}})

	if shown := out["alreadyShown"].([]any); len(shown) != 1 || shown[0] != "Website" {
		t.Errorf("alreadyShown = %v", shown)
	}
	entries := fake.write("PUT /v1/api/status-pages/sp-1/groups/g-1")["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %v", entries)
	}
	if kept := entries[0].(map[string]any); kept["applicationUuid"] != "app-ok" || kept["customLabel"] != "Website" {
		t.Errorf("existing row changed: %v", kept)
	}
	if added := entries[1].(map[string]any); added["heartbeatMonitorUuid"] != "hb-1" || added["order"] != float64(1) {
		t.Errorf("added row = %v", added)
	}
}

// A keyword monitor is an http check with a body assertion. On a URL that's
// already checked it's a new monitor, not a duplicate.
func TestAddMonitorsKeyword(t *testing.T) {
	cs, fake, _ := setup(t)
	out := call(t, cs, "add_monitors", map[string]any{
		"monitors": []any{
			map[string]any{"target": "https://acme.test/", "keyword": "Add to cart", "name": "Shop has a cart"},
			map[string]any{"target": "https://acme.test/", "keyword": "Maintenance", "keywordMode": "absent"},
		},
	})
	if skipped := out["alreadyMonitored"].([]any); len(skipped) != 0 {
		t.Errorf("keyword monitors were skipped as duplicates: %v", skipped)
	}
	items := fake.write("POST /v1/api/healthchecks/bulk")["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("bulk items = %d, want 2", len(items))
	}
	cfg := func(i int) string {
		return fmt.Sprint(items[i].(map[string]any)["healthcheck"].(map[string]any)["config"].(map[string]any)["assertions"])
	}
	if got := cfg(0); got != "[map[op:eq source:status value:200] map[op:contains source:body value:Add to cart]]" {
		t.Errorf("contains config = %s", got)
	}
	if got := cfg(1); got != "[map[op:eq source:status value:200] map[op:not_contains source:body value:Maintenance]]" {
		t.Errorf("absent config = %s", got)
	}
}

func TestAddMonitorsKeywordNeedsHTTP(t *testing.T) {
	cs, _, _ := setup(t)
	for want, m := range map[string]map[string]any{
		"keyword is for http monitors": {"type": "ssl", "target": "acme.test", "keyword": "x"},
		"keywordMode needs a keyword":  {"target": "acme.test", "keywordMode": "absent"},
		"use contains or absent":       {"target": "acme.test", "keyword": "x", "keywordMode": "maybe"},
	} {
		if got := callErr(t, cs, "add_monitors", map[string]any{"monitors": []any{m}}); !strings.Contains(got, want) {
			t.Errorf("%v: error %q, want %q", m, got, want)
		}
	}
}

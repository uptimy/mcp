package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/uptimy/mcp/internal/upstream"
)

// Fix workflows: incidents go to the user's coding agent, which opens a pull
// request with the fix, and a person is paged when it doesn't fix them
// (upti.my-workflows utils/alert_template.ts, SOFTWARE_FACTORY_PLAN.md).
// Connecting GitHub and making on-call schedules stay in the app, so this
// tool tells the agent to ask the user for those.

const onCallURL = "https://app.upti.my/on-call"

// fixDefinition is workflows' spec.fix, as GET /v1/api/workflows/ returns it.
type fixDefinition struct {
	Dispatch struct {
		Type            string `json:"type"`
		IntegrationUUID string `json:"integrationUuid"`
		URL             string `json:"url"`
	} `json:"dispatch"`
	Page struct {
		Type               string   `json:"type"`
		OnCallScheduleUUID string   `json:"onCallScheduleUuid"`
		Recipients         []string `json:"recipients"`
	} `json:"page"`
	NotFixedMinutes int      `json:"notFixedMinutes"`
	MaxFixAttempts  int      `json:"maxFixAttempts"`
	TagIDs          []int    `json:"tagIds"`
	Severities      []string `json:"severities"`
	SourceUUIDs     []string `json:"sourceUuids"`
}

func (n alertNames) describeFix(out alertOut, f fixDefinition) alertOut {
	switch f.Dispatch.Type {
	case "github":
		out.SendsTo = append(out.SendsTo, "coding agent: issues in "+n.integrationLabel(f.Dispatch.IntegrationUUID, "github"))
	default:
		out.SendsTo = append(out.SendsTo, "coding agent: webhook "+f.Dispatch.URL)
	}
	pages := "email " + strings.Join(f.Page.Recipients, ", ")
	if f.Page.Type == "onCall" {
		name := n.schedules[f.Page.OnCallScheduleUUID]
		if name == "" {
			name = "a schedule that was removed"
		}
		pages = "whoever is on call in " + name
	}
	out.Guardrails = fmt.Sprintf("pages %s when an incident is still open %d minutes after it opened, or after %d fix attempts", pages, f.NotFixedMinutes, f.MaxFixAttempts)
	for _, id := range f.TagIDs {
		out.Tags = append(out.Tags, n.tags[id])
	}
	out.Severities = f.Severities
	for _, u := range f.SourceUUIDs {
		name := n.monitors[u]
		if name == "" {
			name = u + " (deleted)"
		}
		out.Monitors = append(out.Monitors, name)
	}
	return out
}

type addFixWorkflowIn struct {
	Name            string   `json:"name,omitempty" jsonschema:"default 'Coding agent fixes incidents'"`
	GitHub          string   `json:"github,omitempty" jsonschema:"open an issue for the coding agent in this connected GitHub integration: its UUID or label from list_alerts, or just 'github' when there's one"`
	WebhookURL      string   `json:"webhookUrl,omitempty" jsonschema:"or POST the fix prompt to this https URL, e.g. a CI job that runs the agent headless"`
	OnCallSchedule  string   `json:"onCallSchedule,omitempty" jsonschema:"page whoever is on call in this schedule (name or UUID from get_on_call); default the only schedule"`
	PageEmails      []string `json:"pageEmails,omitempty" jsonschema:"or page these email addresses instead"`
	NotFixedMinutes int      `json:"notFixedMinutes,omitempty" jsonschema:"page when an incident is still open this many minutes after it opened (default 30)"`
	MaxFixAttempts  int      `json:"maxFixAttempts,omitempty" jsonschema:"page when it's still open after this many fix attempts: deploys shipped while it was open (default 3)"`
	Tags            []string `json:"tags,omitempty" jsonschema:"only incidents of monitors with one of these existing tags"`
	Severities      []string `json:"severities,omitempty" jsonschema:"only these severities: critical, high, medium, low"`
	MonitorUUIDs    []string `json:"monitorUuids,omitempty" jsonschema:"only incidents of these monitors or cron monitors"`
}

type addFixWorkflowOut struct {
	alertOut
	// True when a workflow with this name already existed; nothing was added.
	AlreadyExisted bool   `json:"alreadyExisted"`
	Note           string `json:"note"`
}

// needsUser is the error for a step only the user can take in the app.
func needsUser(what, where string) error {
	return fmt.Errorf("%s. Only the user can do this: ask them to %s, then call add_fix_workflow again", what, where)
}

func (t *toolset) addFixWorkflow(ctx context.Context, req *mcp.CallToolRequest, in addFixWorkflowIn) (*mcp.CallToolResult, addFixWorkflowOut, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Coding agent fixes incidents"
	}
	if (strings.TrimSpace(in.GitHub) != "") == (strings.TrimSpace(in.WebhookURL) != "") {
		return nil, addFixWorkflowOut{}, errors.New("give exactly one of github (an issue the coding agent picks up) or webhookUrl (your own agent runner)")
	}
	if strings.TrimSpace(in.OnCallSchedule) != "" && len(in.PageEmails) > 0 {
		return nil, addFixWorkflowOut{}, errors.New("give onCallSchedule or pageEmails, not both")
	}

	var wfs upstream.Results[workflow]
	if err := t.call(ctx, req, upstream.Workflows, http.MethodGet, "/v1/api/workflows/", nil, nil, &wfs); err != nil {
		return nil, addFixWorkflowOut{}, err
	}
	names, ints, err := t.loadAlertNames(ctx, req)
	if err != nil {
		return nil, addFixWorkflowOut{}, err
	}
	for _, w := range wfs.Results {
		if strings.EqualFold(w.Name, name) {
			return nil, addFixWorkflowOut{alertOut: names.describe(w), AlreadyExisted: true, Note: "A workflow with this name already exists; nothing was added."}, nil
		}
	}

	body := map[string]any{"name": name}
	var github integration
	if want := strings.TrimSpace(in.GitHub); want != "" {
		github, err = pickGitHub(ints, want)
		if err != nil {
			return nil, addFixWorkflowOut{}, err
		}
		body["dispatch"] = map[string]any{"type": "github", "integrationUuid": github.UUID}
	} else {
		body["dispatch"] = map[string]any{"type": "webhook", "url": strings.TrimSpace(in.WebhookURL)}
	}

	if len(in.PageEmails) > 0 {
		body["page"] = map[string]any{"type": "email", "recipients": in.PageEmails}
	} else {
		uuid, err := pickSchedule(names.scheduleList, strings.TrimSpace(in.OnCallSchedule))
		if err != nil {
			return nil, addFixWorkflowOut{}, err
		}
		body["page"] = map[string]any{"type": "onCall", "onCallScheduleUuid": uuid}
	}
	if in.NotFixedMinutes != 0 {
		body["notFixedMinutes"] = in.NotFixedMinutes
	}
	if in.MaxFixAttempts != 0 {
		body["maxFixAttempts"] = in.MaxFixAttempts
	}
	if err := t.addScope(ctx, req, names, body, in.Tags, in.Severities, in.MonitorUUIDs); err != nil {
		return nil, addFixWorkflowOut{}, err
	}

	var created workflow
	if err := t.call(ctx, req, upstream.Workflows, http.MethodPost, "/v1/api/fix-workflows/", nil, body, &created); err != nil {
		return nil, addFixWorkflowOut{}, err
	}
	note := "Live now. The coding agent gets {{event.fixPrompt}}: investigate read-only, open a pull request with the fix, never merge or deploy. "
	if github.UUID != "" {
		note += "Issues are labelled uptimy and ai-fix in " + github.label() + ": the user assigns them to their coding agent, or sets the agent to watch that label. "
	} else {
		note += "The webhook gets incidentUuid, severity, title, fixAttempts and prompt as JSON, once per incident. "
	}
	note += "A fix attempt is a deploy recorded with `uptimyctl deploy` that ships while the incident is open, so record deploys in the pipeline for the attempt cap to work."
	return nil, addFixWorkflowOut{alertOut: names.describe(created), Note: note}, nil
}

// pickGitHub finds the GitHub integration the agent's issues go to.
func pickGitHub(ints []integration, want string) (integration, error) {
	var githubs []integration
	for _, i := range ints {
		if i.Provider != "github" {
			if i.UUID == want || strings.EqualFold(i.label(), want) || strings.EqualFold(i.Name, want) || strings.EqualFold(i.Provider, want) {
				return i, fmt.Errorf("%s isn't a GitHub integration; fix workflows open GitHub issues (or use webhookUrl)", i.label())
			}
			continue
		}
		if i.UUID == want || strings.EqualFold(i.label(), want) || strings.EqualFold(i.Name, want) {
			return i, nil
		}
		githubs = append(githubs, i)
	}
	if len(githubs) == 0 {
		return integration{}, needsUser("No GitHub integration is connected", "connect GitHub (the repository the agent works in) under Settings → Integrations in the Uptimy app, "+integrationsURL)
	}
	if strings.EqualFold(want, "github") && len(githubs) == 1 {
		return githubs[0], nil
	}
	labels := make([]string, 0, len(githubs))
	for _, i := range githubs {
		labels = append(labels, i.label())
	}
	return integration{}, fmt.Errorf("pick a GitHub integration: %s", strings.Join(labels, "; "))
}

// pickSchedule finds the on-call schedule the guardrails page.
func pickSchedule(schedules []onCallSchedule, want string) (string, error) {
	if len(schedules) == 0 {
		return "", needsUser("The workspace has no on-call schedule, so there's nobody to page", "create one at "+onCallURL+" (or give pageEmails instead)")
	}
	if want == "" {
		if len(schedules) == 1 {
			return schedules[0].UUID, nil
		}
		names := make([]string, 0, len(schedules))
		for _, s := range schedules {
			names = append(names, s.Name)
		}
		return "", fmt.Errorf("pick the on-call schedule to page: %s", strings.Join(names, ", "))
	}
	for _, s := range schedules {
		if s.UUID == want || strings.EqualFold(s.Name, want) {
			return s.UUID, nil
		}
	}
	return "", fmt.Errorf("no on-call schedule %q; get_on_call lists them", want)
}

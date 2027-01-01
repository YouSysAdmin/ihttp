package mcp

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"net/url"
	"strings"

	"github.com/yousysadmin/ihttp/internal/models/project"
)

func rulesListTool(c *Client) Tool {
	return Tool{
		Name: "rules_list",
		Description: "The open project's traffic rules: what the proxy is doing to matching traffic " +
			"on the operator's behalf - mocking, blocking, rewriting, delaying - and how often each " +
			"one acted. Worth reading before concluding a response came from the real backend.",
		InputSchema: schema(noArgs),
		Call: func(ctx context.Context, _ jsontext.Value) (string, error) {
			var out struct {
				Settings struct {
					Rules []project.Rule `json:"rules"`
				} `json:"settings"`
			}

			if err := c.get(ctx, "/project/settings", nil, &out); err != nil {
				return "", err
			}

			rules := out.Settings.Rules
			if len(rules) == 0 {
				return "No rules: every response came from the real upstream.", nil
			}

			var stats struct {
				Stats []struct {
					ID      string `json:"id"`
					Matched int    `json:"matched"`
					Fired   int    `json:"fired"`
				} `json:"stats"`
			}

			if err := c.get(ctx, "/rules/stats", nil, &stats); err != nil {
				return "", err
			}

			fired := make(map[string]int, len(stats.Stats))
			for _, s := range stats.Stats {
				fired[s.ID] = s.Fired
			}

			var b strings.Builder
			for _, rule := range rules {
				fmt.Fprintf(&b, "%s  acted %d times\n", ruleLine(rule), fired[rule.ID])
			}

			return b.String(), nil
		},
	}
}

// ruleLine is one rule as text.
func ruleLine(r project.Rule) string {
	state := "off"
	if r.Enabled {
		state = "on "
	}

	match := strings.Join(strings.Fields(strings.Join([]string{r.Method, r.URL, r.Filter}, " ")), " ")

	if r.Every > 1 {
		match += fmt.Sprintf(" (every %d)", r.Every)
	}

	if r.Times > 0 {
		match += fmt.Sprintf(" (%d times at most)", r.Times)
	}

	return fmt.Sprintf("%s  %s  %-18s %s  <- %s", r.ID, state, r.Action.Type,
		cmp.Or(strings.TrimSpace(match), "every request"), cmp.Or(r.Name, "unnamed"))
}

// ---------- write ----------

// ruleAddSchema names the fields each action reads, since the API takes
// them all in one object and only says afterwards which was missing.
const ruleAddSchema = `{"type":"object","properties":{` +
	`"name":{"type":"string","description":"What the operator will see in the list. Say what it is for."},` +
	`"url":{"type":"string","description":"Regular expression over the whole URL, Go syntax. Empty is every URL."},` +
	`"method":{"type":"string","description":"Empty is any method."},` +
	`"filter":{"type":"string","description":"A query in the filter language over the request alone: req.* fields only. See filter_help."},` +
	`"every":{"type":"integer","minimum":0,"description":"Act on each Nth match only."},` +
	`"times":{"type":"integer","minimum":0,"description":"Act this many times and then no more: 2 with a mocked 503 tests a retry."},` +
	`"enabled":{"type":"boolean","description":"Off adds the rule without applying it. On by default."},` +
	`"action":{"type":"object","properties":{` +
	`"type":{"type":"string","enum":["mock","map_local","rewrite_url","set_request_header","remove_request_header",` +
	`"set_response_header","remove_response_header","set_status","replace_body","replace_request_body","delay",` +
	`"delay_response","block","throttle","allow_cors","capture","replay","ws_replace","ws_drop","ws_delay"]},` +
	`"status":{"type":"integer","description":"mock, block, set_status."},` +
	`"headers":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"value":{"type":"string"}},` +
	`"required":["name"]},"description":"mock and the set actions, and names alone for the remove actions."},` +
	`"body":{"type":"string","description":"mock."},` +
	`"path":{"type":"string","description":"map_local: an absolute path on the machine running ihttp."},` +
	`"pattern":{"type":"string","description":"rewrite_url: what to replace, empty for the url match. capture, ws_drop, ws_delay: narrows the value or the message."},` +
	`"replace":{"type":"string","description":"rewrite_url: the replacement, with $1 for groups."},` +
	`"replacements":{"type":"array","items":{"type":"object","properties":{"pattern":{"type":"string"},"replace":{"type":"string"}},` +
	`"required":["pattern"]},"description":"replace_body, replace_request_body, ws_replace: regular expressions, in order."},` +
	`"delay_ms":{"type":"integer","description":"delay, delay_response, ws_delay."},` +
	`"rate_bps":{"type":"integer","description":"throttle: bytes a second."},` +
	`"from":{"type":"string","description":"capture: a field of the filter language, res.body."},` +
	`"name":{"type":"string","description":"capture: remembered under this name, for ${name} in other rules."},` +
	`"query":{"type":"string","description":"replay: a log_search query for the exchanges to answer from, empty for all."},` +
	`"strict":{"type":"boolean","description":"replay: refuse what was not recorded instead of passing it on."},` +
	`"direction":{"type":"string","enum":["","in","out"],"description":"The ws actions: out from the client, in from the server, empty for both."}` +
	`},"required":["type"],"additionalProperties":false}` +
	`},"required":["name","action"],"additionalProperties":false}`

func ruleAddTool(c *Client) Tool {
	return Tool{
		Name: "rule_add",
		Description: "Add a traffic rule to the open project: mock an answer, block a host, fail the " +
			"first requests, answer from the log. It applies at once to every client of the proxy, " +
			"the operator's browser included, so match narrowly and switch it off when you are done.",
		InputSchema: schema(ruleAddSchema),
		Call: func(ctx context.Context, args jsontext.Value) (string, error) {
			var in struct {
				Name    string             `json:"name"`
				URL     string             `json:"url"`
				Method  string             `json:"method"`
				Filter  string             `json:"filter"`
				Every   int                `json:"every"`
				Times   int                `json:"times"`
				Enabled *bool              `json:"enabled"`
				Action  project.RuleAction `json:"action"`
			}

			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}

			var out struct {
				Rule project.Rule `json:"rule"`
			}

			if err := c.post(ctx, "/project/settings/rules", project.Rule{
				Enabled: in.Enabled == nil || *in.Enabled,
				Name:    in.Name, URL: in.URL, Method: strings.ToUpper(in.Method), Filter: in.Filter,
				Every: in.Every, Times: in.Times, Action: in.Action,
			}, &out); err != nil {
				return "", err
			}

			return "Added at the end of the list:\n" + ruleLine(out.Rule) + "\n", nil
		},
	}
}

func ruleSwitchTool(c *Client) Tool {
	return Tool{
		Name: "rule_switch",
		Description: "Turn a rule of the open project on or off. Turning one on starts its count over, " +
			"so a rule that acts a number of times acts again.",
		InputSchema: schema(`{"type":"object","properties":{` +
			`"id":{"type":"string","description":"The rule id from rules_list."},` +
			`"enabled":{"type":"boolean"}` +
			`},"required":["id","enabled"],"additionalProperties":false}`),
		Call: func(ctx context.Context, args jsontext.Value) (string, error) {
			var in struct {
				ID      string `json:"id"`
				Enabled *bool  `json:"enabled"`
			}

			if err := decodeArgs(args, &in); err != nil {
				return "", err
			}

			if in.ID == "" || in.Enabled == nil {
				return "", fmt.Errorf("id and enabled are both needed - rules_list has the ids")
			}

			var out struct {
				Rule project.Rule `json:"rule"`
			}

			if err := c.patch(ctx, "/project/settings/rules/"+url.PathEscape(in.ID),
				map[string]bool{"enabled": *in.Enabled}, &out); err != nil {
				return "", err
			}

			return ruleLine(out.Rule) + "\n", nil
		},
	}
}

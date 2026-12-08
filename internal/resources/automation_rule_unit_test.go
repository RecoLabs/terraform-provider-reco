package resources_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/recolabs/terraform-provider-reco/internal/client"
	"github.com/recolabs/terraform-provider-reco/internal/fakereco"
)

const (
	automationRuleAddr    = "reco_automation_rule.test"
	alertCreatedEventType = "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED"
)

func webhookRuleConfig(srv *fakereco.Server, name, filter string, enabled *bool) string {
	filterLine := ""
	if filter != "" {
		filterLine = fmt.Sprintf("\n  filter_expression = %q", filter)
	}
	enabledLine := ""
	if enabled != nil {
		enabledLine = fmt.Sprintf("\n  enabled = %t", *enabled)
	}
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = %q
  trigger_event_type = %q%s%s
  actions = [{
    action_type = "WEBHOOK"
    webhook_id  = "wh-1"
  }]
}
`, name, alertCreatedEventType, filterLine, enabledLine)
}

func describedWebhookConfig(srv *fakereco.Server, name, description string) string {
	descriptionLine := ""
	if description != "" {
		descriptionLine = fmt.Sprintf("\n  description = %q", description)
	}
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = %q
  trigger_event_type = %q%s
  actions = [{
    action_type = "WEBHOOK"
    webhook_id  = "wh-1"
  }]
}
`, name, alertCreatedEventType, descriptionLine)
}

func fullAutomationRuleConfig(srv *fakereco.Server, name string) string {
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = %q
  description        = "Notify on new alerts."
  trigger_event_type = %q
  filter_expression  = "$severity = \"HIGH\""
  actions = [
    {
      action_type = "WEBHOOK"
      webhook_id  = "wh-1"
      enabled     = false
    },
    {
      action_type    = "MESSAGE"
      data_source_id = "DATA_SOURCE_ID_SLACK_NOTIFICATIONS_BOT"
      instance_id    = "slack-1"
      recipients     = ["C123"]
      cc_recipients  = ["U456"]
      config = {
        message = "Alert {{alert_title}}"
      }
    },
    {
      action_type    = "TICKET"
      data_source_id = "DATA_SOURCE_ID_JIRA_WRITE"
      instance_id    = "jira-1"
      template_id    = "tmpl-1"
      config = {
        project_key = "SEC"
        issue_type  = "Task"
        summary     = "Reco alert"
      }
    },
    {
      action_type    = "MESSAGE"
      data_source_id = "DATA_SOURCE_ID_RECO_EMAIL_NOTIFICATIONS"
      recipients     = ["oncall@example.com"]
      bcc_recipients = ["audit@example.com"]
      config = {
        message = "Email body"
        subject = "Reco alert"
      }
    },
  ]
}
`, name, alertCreatedEventType)
}

func findAutomationRule(srv *fakereco.Server, name string) *client.AutomationRule {
	rules := srv.AutomationRules()
	for i := range rules {
		if rules[i].Name == name {
			return &rules[i]
		}
	}
	return nil
}

func automationWritePaths(srv *fakereco.Server) []string {
	var writes []string
	for _, req := range srv.Requests() {
		if strings.Contains(req, "/automation-rules/") && !strings.HasPrefix(req, "GET ") {
			writes = append(writes, req)
		}
	}
	return writes
}

func TestAutomationRule_omittedEnabledDefaultsOn(t *testing.T) {
	srv := fakereco.New(t)
	cfg := webhookRuleConfig(srv, "Page on call", "", nil)
	unitTest(t,
		resource.TestStep{
			Config: cfg,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrSet(automationRuleAddr, "id"),
				resource.TestCheckResourceAttr(automationRuleAddr, "enabled", "true"),
				resource.TestCheckResourceAttr(automationRuleAddr, "trigger_label", "Alert Created"),
				resource.TestCheckResourceAttr(automationRuleAddr, "origin", "API"),
				resource.TestCheckResourceAttr(automationRuleAddr, "version", "1"),
				resource.TestCheckResourceAttr(automationRuleAddr, "success_count_7d", "0"),
				resource.TestCheckResourceAttr(automationRuleAddr, "failure_count_7d", "0"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.0.enabled", "true"),
				resource.TestCheckResourceAttrSet(automationRuleAddr, "actions.0.id"),
				resource.TestCheckNoResourceAttr(automationRuleAddr, "description"),
				resource.TestCheckNoResourceAttr(automationRuleAddr, "filter_expression"),
				resource.TestCheckNoResourceAttr(automationRuleAddr, "last_status"),
				func(*terraform.State) error {
					got := findAutomationRule(srv, "Page on call")
					if got == nil || !got.Enabled {
						return fmt.Errorf("omitted enabled should create the rule on, API has %+v", got)
					}
					if strings.Contains(strings.Join(automationWritePaths(srv), "\n"), "/state") {
						return fmt.Errorf("create should not call the state endpoint, requests: %v", srv.Requests())
					}
					return nil
				},
			),
		},
		resource.TestStep{
			Config:           cfg,
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionNoop),
		},
	)
	if n := len(srv.AutomationRules()); n != 0 {
		t.Errorf("rule should be destroyed at the end of the test, %d left", n)
	}
}

func TestAutomationRule_createDisabledDoesNotCallState(t *testing.T) {
	srv := fakereco.New(t)
	disabled := false
	unitTest(t, resource.TestStep{
		Config: webhookRuleConfig(srv, "Quiet rule", "", &disabled),
		Check: resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr(automationRuleAddr, "enabled", "false"),
			func(*terraform.State) error {
				got := findAutomationRule(srv, "Quiet rule")
				if got == nil || got.Enabled {
					return fmt.Errorf("enabled = false should be stored, API has %+v", got)
				}
				if strings.Contains(strings.Join(automationWritePaths(srv), "\n"), "/state") {
					return fmt.Errorf("create should send enabled on the create call, requests: %v", srv.Requests())
				}
				return nil
			},
		),
	})
}

func TestAutomationRule_definitionAndStateUseDifferentEndpoints(t *testing.T) {
	srv := fakereco.New(t)
	disabled := false
	var actionID string
	unitTest(t,
		resource.TestStep{
			Config: webhookRuleConfig(srv, "Page on call", `$severity = "HIGH"`, nil),
			Check: func(*terraform.State) error {
				got := findAutomationRule(srv, "Page on call")
				if got == nil || len(got.Actions) != 1 || got.Actions[0].ID == "" {
					return fmt.Errorf("created rule = %+v", got)
				}
				actionID = got.Actions[0].ID
				return nil
			},
		},
		resource.TestStep{
			Config:           webhookRuleConfig(srv, "Page on call renamed", `$severity = "HIGH"`, nil),
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionUpdate),
			Check: func(*terraform.State) error {
				got := findAutomationRule(srv, "Page on call renamed")
				if got == nil || !got.Enabled || len(got.Actions) != 1 || got.Actions[0].ID != actionID {
					return fmt.Errorf("rename should keep enabled and the action id, API has %+v", got)
				}
				if stateCalls(srv) != 0 || updateCalls(srv) != 1 {
					return fmt.Errorf("rename should call update once and not state, requests: %v", srv.Requests())
				}
				return nil
			},
		},
		resource.TestStep{
			Config:           webhookRuleConfig(srv, "Page on call renamed", `$severity = "HIGH"`, &disabled),
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionUpdate),
			Check: func(*terraform.State) error {
				got := findAutomationRule(srv, "Page on call renamed")
				if got == nil || got.Enabled || got.Version != 3 {
					return fmt.Errorf("disabling should bump the version and leave the definition, API has %+v", got)
				}
				if stateCalls(srv) != 1 || updateCalls(srv) != 1 {
					return fmt.Errorf("disabling should call only the state endpoint, requests: %v", srv.Requests())
				}
				return nil
			},
		},
		resource.TestStep{
			Config:           webhookRuleConfig(srv, "Page on call again", `$severity = "LOW"`, nil),
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionUpdate),
			Check: func(*terraform.State) error {
				writes := automationWritePaths(srv)
				if len(writes) < 2 {
					return fmt.Errorf("expected update then state, requests: %v", srv.Requests())
				}
				last := writes[len(writes)-2:]
				if !strings.HasSuffix(last[0], "/automation-rules/update") || !strings.HasSuffix(last[1], "/state") {
					return fmt.Errorf("definition update must run before the state endpoint, got %v", last)
				}
				got := findAutomationRule(srv, "Page on call again")
				if got == nil || !got.Enabled || got.FilterExpression != `$severity = "LOW"` || got.Actions[0].ID != actionID {
					return fmt.Errorf("combined update = %+v", got)
				}
				return nil
			},
		},
	)
}

func stateCalls(srv *fakereco.Server) int {
	n := 0
	for _, req := range srv.Requests() {
		if strings.HasPrefix(req, "PUT ") && strings.HasSuffix(req, "/state") {
			n++
		}
	}
	return n
}

func updateCalls(srv *fakereco.Server) int {
	n := 0
	for _, req := range srv.Requests() {
		if strings.HasPrefix(req, "PUT ") && strings.HasSuffix(req, "/automation-rules/update") {
			n++
		}
	}
	return n
}

func TestAutomationRule_allActionTypesRoundTrip(t *testing.T) {
	srv := fakereco.New(t)
	cfg := fullAutomationRuleConfig(srv, "All actions")
	unitTest(t,
		resource.TestStep{
			Config: cfg,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.#", "4"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.0.enabled", "false"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.1.config.message", "Alert {{alert_title}}"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.1.recipients.0", "C123"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.1.cc_recipients.0", "U456"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.2.template_id", "tmpl-1"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.2.template_name", "Alert template"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.2.config.project_key", "SEC"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.3.config.subject", "Reco alert"),
				resource.TestCheckResourceAttr(automationRuleAddr, "actions.3.bcc_recipients.0", "audit@example.com"),
				resource.TestCheckNoResourceAttr(automationRuleAddr, "actions.0.config"),
				func(*terraform.State) error {
					got := findAutomationRule(srv, "All actions")
					if got == nil || len(got.Actions) != 4 || got.Actions[0].Enabled == nil || *got.Actions[0].Enabled {
						return fmt.Errorf("webhook action should be stored off, API has %+v", got)
					}
					return nil
				},
			),
		},
		resource.TestStep{
			Config:           cfg,
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionNoop),
		},
		resource.TestStep{
			ResourceName:      automationRuleAddr,
			ImportState:       true,
			ImportStateVerify: true,
		},
	)
}

func TestAutomationRule_validation(t *testing.T) {
	srv := fakereco.New(t)
	unitTest(t,
		resource.TestStep{
			Config: srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = "Bad type"
  trigger_event_type = %q
  actions            = [{ action_type = "PAGE", webhook_id = "wh-1" }]
}
`, alertCreatedEventType),
			PlanOnly:    true,
			ExpectError: errorMatching(`action_type[\s\S]*must be one of`),
		},
		resource.TestStep{
			Config: srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = "No webhook"
  trigger_event_type = %q
  actions            = [{ action_type = "WEBHOOK" }]
}
`, alertCreatedEventType),
			PlanOnly:    true,
			ExpectError: errorMatching(`WEBHOOK actions require webhook_id`),
		},
		resource.TestStep{
			Config: srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = "No ticket instance"
  trigger_event_type = %q
  actions = [{
    action_type    = "TICKET"
    data_source_id = "DATA_SOURCE_ID_JIRA_WRITE"
  }]
}
`, alertCreatedEventType),
			PlanOnly:    true,
			ExpectError: errorMatching(`TICKET actions require instance_id`),
		},
		resource.TestStep{
			Config: srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = "Email without subject"
  trigger_event_type = %q
  actions = [{
    action_type    = "MESSAGE"
    data_source_id = "DATA_SOURCE_ID_RECO_EMAIL_NOTIFICATIONS"
    recipients     = ["oncall@example.com"]
    config         = { message = "hello" }
  }]
}
`, alertCreatedEventType),
			PlanOnly:    true,
			ExpectError: errorMatching(`config.subject`),
		},
		resource.TestStep{
			Config: srv.ProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = "Message without recipients"
  trigger_event_type = %q
  actions = [{
    action_type    = "MESSAGE"
    data_source_id = "DATA_SOURCE_ID_SLACK_NOTIFICATIONS_BOT"
    instance_id    = "slack-1"
    config         = { message = "hello" }
  }]
}
`, alertCreatedEventType),
			PlanOnly:    true,
			ExpectError: errorMatching(`at least one recipient`),
		},
	)
}

func TestAutomationRule_descriptionRoundTrip(t *testing.T) {
	srv := fakereco.New(t)
	unitTest(t,
		resource.TestStep{
			Config: describedWebhookConfig(srv, "Described", "suppress nothing"),
			Check:  resource.TestCheckResourceAttr(automationRuleAddr, "description", "suppress nothing"),
		},
		resource.TestStep{
			Config:           describedWebhookConfig(srv, "Described", ""),
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckNoResourceAttr(automationRuleAddr, "description"),
				func(*terraform.State) error {
					got := findAutomationRule(srv, "Described")
					if got == nil || got.Description != "" {
						return fmt.Errorf("clearing description should store an empty description, API has %+v", got)
					}
					return nil
				},
			),
		},
		resource.TestStep{
			Config:           describedWebhookConfig(srv, "Described", ""),
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionNoop),
		},
	)
}

func TestAutomationRule_recreatedWhenDeletedOutOfBand(t *testing.T) {
	srv := fakereco.New(t)
	cfg := webhookRuleConfig(srv, "Drift rule", "", nil)
	unitTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig:        func() { srv.DeleteAutomationRule(findAutomationRule(srv, "Drift rule").ID) },
			Config:           cfg,
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionCreate),
			Check: func(*terraform.State) error {
				if findAutomationRule(srv, "Drift rule") == nil {
					return errors.New("rule was not recreated")
				}
				return nil
			},
		},
	)
}

func TestAutomationRule_readFailureAfterCreateKeepsID(t *testing.T) {
	srv := fakereco.New(t)
	cfg := webhookRuleConfig(srv, "Orphan guard", "", nil)
	srv.FailWith("GET", "/automation-rules/list", http.StatusBadRequest, "list unavailable")
	var createdID string
	unitTest(t,
		resource.TestStep{
			Config:      cfg,
			ExpectError: errorMatching(`rule [\w-]+ was created but could not be read[\s\S]*list unavailable`),
		},
		resource.TestStep{
			PreConfig: func() {
				rules := srv.AutomationRules()
				if len(rules) != 1 {
					t.Fatalf("created rule should still exist after the read failure, got %d", len(rules))
				}
				createdID = rules[0].ID
				srv.ClearFailures()
			},
			Config:           cfg,
			ConfigPlanChecks: expectAction(automationRuleAddr, plancheck.ResourceActionDestroyBeforeCreate),
			Check: func(*terraform.State) error {
				if srv.CountRequests(http.MethodDelete, "/automation-rules/"+createdID) != 1 {
					return fmt.Errorf("saved id %s was not deleted before the replacement create, requests: %v", createdID, srv.Requests())
				}
				if n := len(srv.AutomationRules()); n != 1 {
					return fmt.Errorf("replacement should leave one rule, got %d", n)
				}
				return nil
			},
		},
	)
}

func TestAutomationRule_apiErrorsAreReported(t *testing.T) {
	srv := fakereco.New(t)
	srv.FailWith("POST", "/automation-rules/create", http.StatusBadRequest, "trigger is not selectable")
	unitTest(t, resource.TestStep{
		Config:      webhookRuleConfig(srv, "Create error", "", nil),
		ExpectError: errorMatching(`Error creating automation rule[\s\S]*trigger is not selectable`),
	})

	srv = fakereco.New(t)
	cfg := webhookRuleConfig(srv, "Update error", "", nil)
	unitTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			PreConfig:   func() { srv.FailWith("PUT", "/automation-rules/update", http.StatusBadRequest, "version conflict") },
			Config:      webhookRuleConfig(srv, "Update error renamed", "", nil),
			ExpectError: errorMatching(`Error updating automation rule[\s\S]*version conflict`),
		},
	)
}

func TestAutomationRule_partialWriteIsReported(t *testing.T) {
	srv := fakereco.New(t)
	disabled := false
	unitTest(t,
		resource.TestStep{Config: webhookRuleConfig(srv, "Partial write", "", nil)},
		resource.TestStep{
			PreConfig: func() {
				srv.FailWith(http.MethodPut, "/state", http.StatusBadRequest, "state rejected")
			},
			Config:      webhookRuleConfig(srv, "Partial write renamed", "", &disabled),
			ExpectError: errorMatching(`The rule definition was updated, but turning the rule on or off failed[\s\S]*state rejected`),
		},
	)
}

func TestAutomationRule_importUnknownID(t *testing.T) {
	srv := fakereco.New(t)
	cfg := webhookRuleConfig(srv, "Import missing", "", nil)
	unitTest(t,
		resource.TestStep{Config: cfg},
		resource.TestStep{
			Config:        cfg,
			ResourceName:  automationRuleAddr,
			ImportState:   true,
			ImportStateId: "00000000-0000-4000-8000-000000000099",
			ExpectError:   errorMatching(`cannot find automation rule "00000000-0000-4000-8000-000000000099"`),
		},
	)
}

func TestAutomationRule_nonStringConfigIsReported(t *testing.T) {
	srv := fakereco.New(t)
	enabled := true
	id := srv.SeedAutomationRule(client.AutomationRule{
		Name:             "Bad config",
		Enabled:          true,
		TriggerEventType: alertCreatedEventType,
		Actions: []client.AutomationRuleAction{{
			ActionType:   client.AutomationActionMessage,
			DataSourceID: client.DataSourceEmailNotifications,
			Enabled:      &enabled,
			Recipients:   []string{"oncall@example.com"},
			Config:       map[string]any{"message": "hi", "n": 1},
		}},
	})
	unitTest(t, resource.TestStep{
		Config:        webhookRuleConfig(srv, "Unused", "", nil),
		ResourceName:  automationRuleAddr,
		ImportState:   true,
		ImportStateId: id,
		ExpectError:   errorMatching(`config key "n" is not a string`),
	})
}

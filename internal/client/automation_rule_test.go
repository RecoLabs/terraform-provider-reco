package client_test

import (
	"context"
	"testing"
	"time"

	"github.com/recolabs/terraform-provider-reco/internal/client"
	"github.com/recolabs/terraform-provider-reco/internal/fakereco"
)

const renamedQuietRule = "Quiet rule renamed"

func TestClient_automationRules(t *testing.T) {
	c, srv := newFakeClient(t)
	ctx := t.Context()

	created := mustCreateAutomationRule(t, ctx, c, webhookRuleRequest("Quiet rule", false))
	if created.Enabled {
		t.Fatal("create with enabled false stored the rule on")
	}
	other := mustCreateAutomationRule(t, ctx, c, webhookRuleRequest("Other rule", true))
	if other.ID == created.ID {
		t.Fatal("second create reused the first id")
	}

	got := mustGetAutomationRule(t, ctx, c, created.ID, "Quiet rule", false)
	if got.TriggerLabel != "Alert Created" || len(got.Actions) != 1 {
		t.Fatalf("created rule = %+v", got)
	}
	if otherGot := mustGetAutomationRule(t, ctx, c, other.ID, "Other rule", true); otherGot.ID != other.ID {
		t.Fatalf("GetAutomationRuleByID(other) = %+v", otherGot)
	}
	mustMissAutomationRule(t, ctx, c, "00000000-0000-4000-8000-000000000099")

	if _, err := c.UpdateAutomationRule(ctx, &client.UpdateAutomationRuleRequest{
		ID:      created.ID,
		Version: got.Version,
		Definition: client.AutomationRuleDefinition{
			Name:             renamedQuietRule,
			Description:      "still off",
			TriggerEventType: got.TriggerEventType,
			Actions:          got.Actions,
		},
	}); err != nil {
		t.Fatal(err)
	}
	got = mustGetAutomationRule(t, ctx, c, created.ID, renamedQuietRule, false)
	if got.Description != "still off" {
		t.Fatalf("after update = %+v", got)
	}
	if _, err := c.UpdateAutomationRule(ctx, &client.UpdateAutomationRuleRequest{
		ID: created.ID, Version: got.Version + 5,
		Definition: client.AutomationRuleDefinition{
			Name: "Stale", TriggerEventType: got.TriggerEventType, Actions: got.Actions,
		},
	}); err == nil {
		t.Fatal("stale version should fail")
	}

	if _, err := c.SetAutomationRuleState(ctx, client.SetAutomationRuleStateRequest{ID: created.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mustGetAutomationRule(t, ctx, c, created.ID, renamedQuietRule, true)

	all, err := c.ListAllAutomationRules(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListAllAutomationRules = %+v, %v", all, err)
	}
	mustDeleteAutomationRule(t, ctx, c, created.ID)
	mustMissAutomationRule(t, ctx, c, created.ID)
	if err := c.DeleteAutomationRule(ctx, created.ID); !client.IsNotFound(err) {
		t.Fatalf("second delete: want not found, got %v", err)
	}
	if len(srv.AutomationRules()) != 1 {
		t.Fatalf("the other rule should remain, got %+v", srv.AutomationRules())
	}
}

func TestClient_getAutomationRuleWaitsForNewerVersion(t *testing.T) {
	srv := fakereco.New(t)
	c := client.New(srv.URL, fakereco.APIKey, "test", client.WithRetryBackoff(func(int) time.Duration {
		return time.Millisecond
	}))
	ctx := t.Context()
	created := mustCreateAutomationRule(t, ctx, c, webhookRuleRequest("Before rename", true))
	stale := *created
	if _, err := c.UpdateAutomationRule(ctx, &client.UpdateAutomationRuleRequest{
		ID: created.ID, Version: created.Version,
		Definition: client.AutomationRuleDefinition{
			Name: "After rename", TriggerEventType: created.TriggerEventType, Actions: created.Actions,
		},
	}); err != nil {
		t.Fatal(err)
	}
	srv.ShowStaleAutomationRule(stale, 1)

	got, err := c.AwaitAutomationRuleVersion(ctx, created.ID, created.Version+1)
	if err != nil || got.Name != "After rename" || got.Version < created.Version+1 {
		t.Fatalf("AwaitAutomationRuleVersion = %+v, %v", got, err)
	}
}

func TestClient_deleteWaitsUntilListDropsRule(t *testing.T) {
	srv := fakereco.New(t)
	c := client.New(srv.URL, fakereco.APIKey, "test", client.WithRetryBackoff(func(int) time.Duration {
		return time.Millisecond
	}))
	ctx := t.Context()
	created := mustCreateAutomationRule(t, ctx, c, webhookRuleRequest("Going away", true))
	snapshot := *created
	if err := c.DeleteAutomationRule(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	srv.ShowStaleAutomationRule(snapshot, 1)
	if err := c.AwaitAutomationRuleDeleted(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.AwaitNoAutomationRuleNamed(ctx, snapshot.Name); err != nil {
		t.Fatal(err)
	}
}

func TestClient_getAutomationRuleWaitsUntilListed(t *testing.T) {
	srv := fakereco.New(t)
	c := client.New(srv.URL, fakereco.APIKey, "test", client.WithRetryBackoff(func(int) time.Duration {
		return time.Millisecond
	}))
	ctx := t.Context()
	created := mustCreateAutomationRule(t, ctx, c, webhookRuleRequest("Lagging rule", true))
	srv.HideNextAutomationRuleLists(1)

	got, err := c.GetAutomationRuleByID(ctx, created.ID)
	if err != nil || got.ID != created.ID || got.Name != "Lagging rule" {
		t.Fatalf("GetAutomationRuleByID = %+v, %v", got, err)
	}
}

func mustCreateAutomationRule(t *testing.T, ctx context.Context, c *client.Client, req *client.CreateAutomationRuleRequest) *client.AutomationRule {
	t.Helper()
	created, err := c.CreateAutomationRule(ctx, req)
	if err != nil || created.ID == "" {
		t.Fatalf("CreateAutomationRule(%q) = %+v, %v", req.Definition.Name, created, err)
	}
	return created
}

func mustGetAutomationRule(t *testing.T, ctx context.Context, c *client.Client, id, name string, enabled bool) *client.AutomationRule {
	t.Helper()
	got, err := c.GetAutomationRuleByID(ctx, id)
	if err != nil || got.Name != name || got.Enabled != enabled {
		t.Fatalf("GetAutomationRuleByID(%s) = %+v, %v", id, got, err)
	}
	return got
}

func mustMissAutomationRule(t *testing.T, ctx context.Context, c *client.Client, id string) {
	t.Helper()
	if _, err := c.GetAutomationRuleByID(ctx, id); !client.IsNotFound(err) {
		t.Fatalf("GetAutomationRuleByID(%s): want not found, got %v", id, err)
	}
}

func mustDeleteAutomationRule(t *testing.T, ctx context.Context, c *client.Client, id string) {
	t.Helper()
	if err := c.DeleteAutomationRule(ctx, id); err != nil {
		t.Fatalf("DeleteAutomationRule(%s): %v", id, err)
	}
}

func webhookRuleRequest(name string, enabled bool) *client.CreateAutomationRuleRequest {
	return &client.CreateAutomationRuleRequest{
		Definition: client.AutomationRuleDefinition{
			Name:             name,
			TriggerEventType: "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED",
			Actions: []client.AutomationRuleAction{{
				ActionType: client.AutomationActionWebhook,
				WebhookID:  "wh-1",
			}},
		},
		Enabled: enabled,
	}
}

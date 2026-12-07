package client_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestAwaitNoAutomationRuleNamedIgnoresOtherRules(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"automationRules":[{"id":"other-id","name":"someone-elses-rule"}],"totalResults":"1"}`))
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test", client.WithRetryBackoff(func(int) time.Duration { return time.Millisecond }))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := c.AwaitNoAutomationRuleNamed(ctx, "tf-acc-already-gone"); err != nil {
		t.Fatalf("other rules were treated as this one still existing: %v", err)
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

func TestUpdateAutomationRuleRetriesNotFound(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/automation-rules/update") {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("automation rule not found"))
			return
		}
		_, _ = w.Write([]byte(`{"automationRule":{"id":"rule-1","name":"renamed","version":2}}`))
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test", client.WithRetryBackoff(func(int) time.Duration { return time.Millisecond }))

	got, err := c.UpdateAutomationRule(t.Context(), &client.UpdateAutomationRuleRequest{
		ID: "rule-1", Version: 1,
		Definition: client.AutomationRuleDefinition{Name: "renamed"},
	})
	if err != nil || got.Name != "renamed" {
		t.Fatalf("UpdateAutomationRule = %+v, %v", got, err)
	}
	if calls.Load() != 2 {
		t.Errorf("update sent %d times, want 2", calls.Load())
	}
}

func TestDeleteAutomationRuleRetriesWhileTheListStillHasIt(t *testing.T) {
	const id = "rule-1"
	var deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			if deletes.Add(1) == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("automation rule not found"))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case http.MethodGet:
			if deletes.Load() < 2 {
				_, _ = w.Write([]byte(`{"automationRules":[{"id":"` + id + `","name":"lagging"}],"totalResults":"1"}`))
				return
			}
			_, _ = w.Write([]byte(`{"automationRules":[],"totalResults":"0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test", client.WithRetryBackoff(func(int) time.Duration { return time.Millisecond }))

	if err := c.DeleteAutomationRule(t.Context(), id); err != nil {
		t.Fatalf("DeleteAutomationRule: %v", err)
	}
	if deletes.Load() != 2 {
		t.Errorf("delete sent %d times, want 2", deletes.Load())
	}
}

func TestDeleteAutomationRuleReportsTheRuleWhenTheListKeepsIt(t *testing.T) {
	const id = "rule-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("automation rule not found"))
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"automationRules":[{"id":"` + id + `","name":"lagging"}],"totalResults":"1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "k", "test", client.WithRetryBackoff(func(int) time.Duration { return 0 }))

	err := c.DeleteAutomationRule(t.Context(), id)
	if err == nil || client.IsNotFound(err) || !strings.Contains(err.Error(), `automation rule "rule-1" still exists after destroy`) {
		t.Fatalf("DeleteAutomationRule = %v, want the rule still listed", err)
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

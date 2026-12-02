package resources_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/recolabs/terraform-provider-reco/internal/acctestutil"
	"github.com/recolabs/terraform-provider-reco/internal/client"
)

func TestAccAutomationRule_lifecycle(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	testAccPreCheck(t)

	name := fmt.Sprintf("tf-acc-automation-rule-%s", acctestutil.Suffix())
	renamed := name + "-renamed"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy: resource.ComposeTestCheckFunc(
			checkAutomationRuleDestroyed(name),
			checkAutomationRuleDestroyed(renamed),
		),
		Steps: []resource.TestStep{
			{
				Config: testAccAutomationRuleConfig(name, true, "Acceptance test"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("reco_automation_rule.test", "name", name),
					resource.TestCheckResourceAttr("reco_automation_rule.test", "enabled", "true"),
					resource.TestCheckResourceAttr("reco_automation_rule.test", "actions.0.action_type", "MESSAGE"),
					resource.TestCheckResourceAttrSet("reco_automation_rule.test", "id"),
				),
			},
			{
				Config: testAccAutomationRuleConfig(renamed, true, "Acceptance test renamed"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("reco_automation_rule.test", "name", renamed),
					resource.TestCheckResourceAttr("reco_automation_rule.test", "actions.0.config.message", "Acceptance test renamed"),
					resource.TestCheckResourceAttr("reco_automation_rule.test", "enabled", "true"),
				),
			},
			{
				Config: testAccAutomationRuleConfig(renamed, false, "Acceptance test renamed"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("reco_automation_rule.test", "enabled", "false"),
					resource.TestCheckResourceAttr("reco_automation_rule.test", "name", renamed),
				),
			},
		},
	})
}

func TestAccAutomationRule_import(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("TF_ACC not set; skipping acceptance test")
	}
	testAccPreCheck(t)

	name := fmt.Sprintf("tf-acc-automation-rule-import-%s", acctestutil.Suffix())
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: providerFactories(),
		CheckDestroy:             checkAutomationRuleDestroyed(name),
		Steps: []resource.TestStep{
			{Config: testAccAutomationRuleConfig(name, true, "Import me")},
			{
				ResourceName:      "reco_automation_rule.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func testAccAutomationRuleConfig(name string, enabled bool, message string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "reco_automation_rule" "test" {
  name               = %q
  description        = "Acceptance test automation rule"
  enabled            = %t
  trigger_event_type = "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED"
  actions = [{
    action_type    = "MESSAGE"
    data_source_id = "DATA_SOURCE_ID_RECO_EMAIL_NOTIFICATIONS"
    recipients     = ["tf-acc-automation@reco-test.example.com"]
    config = {
      message = %q
      subject = "Reco acceptance test"
    }
  }]
}
`, name, enabled, message)
}

// automationRuleDestroyWait is how long the destroy check polls the list. Delete
// removes the Postgres row immediately; ClickHouse can still return it.
const automationRuleDestroyWait = 30 * time.Second

func checkAutomationRuleDestroyed(name string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		c := client.New(os.Getenv("RECO_BASE_URL"), os.Getenv("RECO_API_KEY"), "test")
		deadline := time.Now().Add(automationRuleDestroyWait)
		backoff := time.Second
		var lastErr error
		for {
			rules, err := c.ListAllAutomationRules(context.Background())
			switch {
			case err != nil:
				lastErr = err
			case automationRuleNamed(rules, name):
				lastErr = fmt.Errorf("automation rule %q still exists after destroy", name)
			default:
				return nil
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return lastErr
			}
			wait := min(backoff, remaining)
			time.Sleep(wait)
			if backoff < 8*time.Second {
				backoff *= 2
			}
		}
	}
}

func automationRuleNamed(rules []client.AutomationRule, name string) bool {
	for i := range rules {
		if rules[i].Name == name {
			return true
		}
	}
	return false
}

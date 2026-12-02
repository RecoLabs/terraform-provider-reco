resource "reco_automation_rule" "page_on_call" {
  name               = "Page on call"
  description        = "Notify when a high severity alert is created."
  trigger_event_type = "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED"
  filter_expression  = "$severity = \"HIGH\""

  actions = [
    {
      action_type = "WEBHOOK"
      webhook_id  = "00000000-0000-4000-8000-000000000001"
    },
    {
      action_type    = "MESSAGE"
      data_source_id = "DATA_SOURCE_ID_SLACK_NOTIFICATIONS_BOT"
      instance_id    = "00000000-0000-4000-8000-000000000002"
      recipients     = ["C0123ABCD"]
      config = {
        message = "Alert {{alert_title}}: {{reco_link}}"
      }
    },
    {
      action_type    = "TICKET"
      data_source_id = "DATA_SOURCE_ID_JIRA_WRITE"
      instance_id    = "00000000-0000-4000-8000-000000000003"
      config = {
        project_key = "SEC"
        issue_type  = "Task"
        summary     = "Reco alert {{alert_title}}"
      }
    },
  ]
}

resource "reco_automation_rule" "email_digest" {
  name               = "Email high severity alerts"
  enabled            = false
  trigger_event_type = "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED"
  filter_expression  = "$severity = \"HIGH\""

  actions = [{
    action_type    = "MESSAGE"
    data_source_id = "DATA_SOURCE_ID_RECO_EMAIL_NOTIFICATIONS"
    recipients     = ["oncall@example.com"]
    cc_recipients  = ["secops@example.com"]
    config = {
      subject = "Reco alert"
      message = "{{alert_title}}"
    }
  }]
}

## 0.1.0 (Unreleased)

FEATURES:

* **New Resource:** `reco_user`
* **New Resource:** `reco_role`
* **New Resource:** `reco_api_key`
* **New Resource:** `reco_posture_check`
* **New Resource:** `reco_compliance_framework`
* **New Resource:** `reco_threat_detection_policy`
* **New Resource:** `reco_threat_detection_exclusion`
* **New Resource:** `reco_automation_rule`
* **New Data Source:** `reco_users`
* **New Data Source:** `reco_roles`
* **New Data Source:** `reco_api_keys`
* **New Data Source:** `reco_policies`
* **New Data Source:** `reco_posture_checks`
* **New Data Source:** `reco_integrations`
* **New Data Source:** `reco_threat_detection_exclusions`
* **New Data Source:** `reco_compliance_frameworks`
* `reco_posture_check` reads the full definition from Reco, so changes made outside Terraform are detected and import fills every attribute. It also supports `entities`, `affected_entities_preset_id` and `affected_entities_columns`.

ENHANCEMENTS:

* `reco_threat_detection_policy` accepts `instance_to_status` on create, a map of connected instance IDs to `POLICY_STATUS_OFF`, `POLICY_STATUS_PREVIEW`, or `POLICY_STATUS_ON`. Omitting it keeps `default_status` for every instance. The update API does not accept the map, so changing or removing it replaces the policy.
* The provider paces its requests below the Reco API's per-key rate limits (about 18 writes and 150 reads per minute, against limits of 20 and 200), so large applies no longer trip the limiter and its escalating lockouts.
* Rate-limited (HTTP 429) and temporarily failing requests are retried with jittered backoff, honoring `Retry-After`, for at most 2 minutes per request. Each retry wait is logged at `WARN` level, and paced waits of a second or more at `INFO` level (visible with `TF_LOG=INFO`).

BUG FIXES:

* Every read and every write waits up to five minutes for one attempt, instead of timing out after 30 seconds and sending the request again. A later read is capped to the time left in the five-minute retry budget; a write keeps its full attempt even after a throttle, so a slow retry is not reported as a final timeout. A timed-out write is not retried, because Reco may already be applying it. A read is retried only when another full attempt still fits in that budget. The error explains how to recover: check Reco before creating again, `terraform untaint` and apply when Terraform has already stored an ID, or apply again for an update or delete.

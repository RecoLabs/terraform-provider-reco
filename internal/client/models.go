package client

import "encoding/json"

type RecoUser struct {
	UserID                 string          `json:"userId,omitempty"`
	EmailAddress           string          `json:"emailAddress,omitempty"`
	Name                   string          `json:"name,omitempty"`
	UserRoles              []string        `json:"userRoles"`
	Segments               []string        `json:"segments"`
	Expiration             *string         `json:"expiration,omitempty"`
	IsBypassSSOEnforcement bool            `json:"isBypassSsoEnforcement"`
	AuthMethods            []string        `json:"authMethods,omitempty"`
	EnablementStatus       string          `json:"enablementStatus,omitempty"`
	ProfilePictureURL      string          `json:"profilePictureUrl,omitempty"`
	CreationTime           *string         `json:"creationTime,omitempty"`
	LastLoginTime          *string         `json:"lastLoginTime,omitempty"`
	OauthConnections       map[string]bool `json:"oauthConnections,omitempty"`
}

type CreateRecoUserRequest struct {
	User RecoUser `json:"user"`
}

type UpdateRecoUserRequest struct {
	User             RecoUser `json:"user"`
	EnablementStatus string   `json:"enablementStatus,omitempty"`
}

type listRecoUsersResponse struct {
	Users []RecoUser `json:"users"`
	Total int32      `json:"total"`
}

type ResourcePermission struct {
	ResourceName string `json:"resourceName"`
	Resource     string `json:"resource"`
	Permission   string `json:"permission"`
}

type RecoCustomRole struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Permissions []string             `json:"permissions"`
	Resources   []ResourcePermission `json:"resources"`
}

type RecoRole struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Permissions []string             `json:"permissions,omitempty"`
	Type        string               `json:"type,omitempty"`
	CreatedAt   *string              `json:"createdAt,omitempty"`
	Resources   []ResourcePermission `json:"resources,omitempty"`
}

type CreateRecoCustomRoleRequest struct {
	Role RecoCustomRole `json:"role"`
}

type UpdateRecoCustomRoleRequest struct {
	Role         RecoCustomRole `json:"role"`
	OriginalName string         `json:"originalName,omitempty"`
}

type listRecoRolesResponse struct {
	Roles []RecoRole `json:"roles"`
}

type ThreatDetectionPolicy struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Apps               []string `json:"apps,omitempty"`
	DisplaySource      string   `json:"displaySource,omitempty"`
	RiskType           string   `json:"riskType,omitempty"`
	Severity           string   `json:"severity,omitempty"`
	Type               string   `json:"type,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	Status             string   `json:"status,omitempty"`
	CreatedAt          *string  `json:"createdAt,omitempty"`
	PolicyType         string   `json:"policyType,omitempty"`
	OpenAlerts         int32    `json:"openAlerts"`
	AllAlerts          int32    `json:"allAlerts"`
	IsTemporary        bool     `json:"isTemporary"`
	ActivityPolicyType string   `json:"activityPolicyType,omitempty"`
}

type listThreatDetectionPoliciesResponse struct {
	TotalResults json.Number             `json:"totalResults"`
	ItemsPerPage json.Number             `json:"itemsPerPage"`
	Policies     []ThreatDetectionPolicy `json:"policies"`
}

type AppInstance struct {
	ID      string `json:"id"`
	AppName string `json:"appName,omitempty"`
}

type Integration struct {
	Instance        AppInstance `json:"instance"`
	App             string      `json:"app,omitempty"`
	Status          string      `json:"status,omitempty"`
	HasNewEndpoints bool        `json:"hasNewEndpoints"`
	CreatedOn       *string     `json:"createdOn,omitempty"`
	LastUpdatedOn   *string     `json:"lastUpdatedOn,omitempty"`
	LastUpdatedBy   string      `json:"lastUpdatedBy,omitempty"`
	SeverityConfig  string      `json:"severityConfig,omitempty"`
	ErrorDetails    string      `json:"errorDetails,omitempty"`
}

type listIntegrationsResponse struct {
	TotalResults json.Number   `json:"totalResults"`
	ItemsPerPage json.Number   `json:"itemsPerPage"`
	Integrations []Integration `json:"integrations"`
}

type PostureCheckDefinition struct {
	Title                    string                  `json:"title"`
	Description              string                  `json:"description,omitempty"`
	DataSource               string                  `json:"dataSource"`
	ViolationRiskLevel       string                  `json:"violationRiskLevel"`
	ViolationRiskType        string                  `json:"violationRiskType"`
	DefaultStatus            string                  `json:"defaultStatus,omitempty"`
	PostureUniqueJsonata     string                  `json:"postureUniqueJsonata"`
	PostureValueJsonata      string                  `json:"postureValueJsonata,omitempty"`
	ConditionsJsonata        string                  `json:"conditionsJsonata"`
	StatusJsonata            string                  `json:"statusJsonata,omitempty"`
	HowToRemediate           string                  `json:"howToRemediate,omitempty"`
	WhyShouldICare           string                  `json:"whyShouldICare,omitempty"`
	Tags                     []string                `json:"tags,omitempty"`
	ComplianceFrameworkIDs   []string                `json:"complianceFrameworkIds,omitempty"`
	Entities                 []PostureCheckEntity    `json:"entities,omitempty"`
	AffectedEntitiesPresetID string                  `json:"affectedEntitiesPresetId,omitempty"`
	AffectedEntitiesColumns  []PostureEntitiesColumn `json:"affectedEntitiesColumns,omitempty"`
}

type PostureCheckEntity struct {
	Name    string `json:"name,omitempty"`
	Jsonata string `json:"jsonata"`
}

type PostureEntitiesColumn struct {
	Name    string `json:"name"`
	Jsonata string `json:"jsonata"`
}

type getPostureCheckResponse struct {
	Definition PostureCheckDefinition `json:"definition"`
}

type CreatePostureCheckRequest struct {
	Definition PostureCheckDefinition `json:"definition"`
}

type CreatePostureCheckResponse struct {
	ID string `json:"id"`
}

type UpdatePostureCheckRequest struct {
	ID         string                 `json:"id"`
	Definition PostureCheckDefinition `json:"definition"`
}

type PostureCheck struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Apps        []string `json:"apps,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Severity    string   `json:"severity,omitempty"`
	AppSource   string   `json:"appSource,omitempty"`
	PolicyType  string   `json:"policyType,omitempty"`
	// ComplianceFrameworks holds the titles of the frameworks that map a control to this check.
	ComplianceFrameworks []string `json:"complianceFrameworks,omitempty"`
}

type listPostureChecksResponse struct {
	TotalResults  json.Number    `json:"totalResults"`
	ItemsPerPage  json.Number    `json:"itemsPerPage"`
	PostureChecks []PostureCheck `json:"postureChecks"`
}

type ThreatDetectionPolicyDefinition struct {
	Title               string   `json:"title"`
	Description         string   `json:"description,omitempty"`
	DataSource          string   `json:"dataSource"`
	ViolationRiskLevel  string   `json:"violationRiskLevel"`
	ViolationRiskType   string   `json:"violationRiskType"`
	DefaultStatus       string   `json:"defaultStatus,omitempty"`
	ConditionsJsonata   string   `json:"conditionsJsonata"`
	DescriptionTemplate string   `json:"descriptionTemplate"`
	HowToRemediate      string   `json:"howToRemediate,omitempty"`
	WhyShouldICare      string   `json:"whyShouldICare,omitempty"`
	Tags                []string `json:"tags,omitempty"`
}

type CreateThreatDetectionPolicyRequest struct {
	Definition       ThreatDetectionPolicyDefinition `json:"definition"`
	InstanceToStatus map[string]string               `json:"instanceToStatus,omitempty"`
}

type CreateThreatDetectionPolicyResponse struct {
	ID string `json:"id"`
}

type UpdateThreatDetectionPolicyRequest struct {
	ID         string                          `json:"id"`
	Definition ThreatDetectionPolicyDefinition `json:"definition"`
}

const (
	ExclusionStateOnPermanent = "VIOLATION_EXCLUSION_STATE_ON_PERMANENT"
	ExclusionStateOnTemporary = "VIOLATION_EXCLUSION_STATE_ON_TEMPORARY"
	ExclusionStateOff         = "VIOLATION_EXCLUSION_STATE_OFF"
)

type ThreatDetectionExclusion struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Expression  string   `json:"expression"`
	PolicyID    string   `json:"policyId,omitempty"`
	PolicyName  string   `json:"policyName,omitempty"`
	Apps        []string `json:"apps,omitempty"`
	CreatedBy   string   `json:"createdBy,omitempty"`
	CreatedAt   *string  `json:"createdAt,omitempty"`
	UpdatedAt   *string  `json:"updatedAt,omitempty"`
	IsGlobal    bool     `json:"isGlobal"`
	PolicyIDs   []string `json:"policyIds,omitempty"`
	InstanceIDs []string `json:"instanceIds,omitempty"`
	State       string   `json:"state,omitempty"`
	ValidUntil  *string  `json:"validUntil,omitempty"`
}

type listThreatDetectionExclusionsResponse struct {
	TotalResults json.Number                `json:"totalResults"`
	ItemsPerPage json.Number                `json:"itemsPerPage"`
	Exclusions   []ThreatDetectionExclusion `json:"exclusions"`
}

type ThreatDetectionExclusionDefinition struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Expression  string   `json:"expression"`
	IsGlobal    bool     `json:"isGlobal"`
	PolicyIDs   []string `json:"policyIds,omitempty"`
	InstanceIDs []string `json:"instanceIds,omitempty"`
}

type CreateThreatDetectionExclusionRequest struct {
	Definition ThreatDetectionExclusionDefinition `json:"definition"`
	State      string                             `json:"state,omitempty"`
	ValidUntil *string                            `json:"validUntil,omitempty"`
}

type CreateThreatDetectionExclusionResponse struct {
	ID string `json:"id"`
}

type UpdateThreatDetectionExclusionRequest struct {
	ID         string                             `json:"id"`
	Definition ThreatDetectionExclusionDefinition `json:"definition"`
}

type SetThreatDetectionExclusionStateRequest struct {
	ID         string  `json:"id"`
	State      string  `json:"state"`
	ValidUntil *string `json:"validUntil,omitempty"`
}

type ApiKey struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	CreatedBy    string   `json:"createdBy,omitempty"`
	State        string   `json:"state,omitempty"`
	PermittedIps []string `json:"permittedIps,omitempty"`
	Expiration   *string  `json:"expiration,omitempty"`
	CreatedAt    *string  `json:"createdAt,omitempty"`
}

type CreateApiKeyRequest struct {
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	PermittedIps []string `json:"permittedIps,omitempty"`
	Expiration   *string  `json:"expiration,omitempty"`
}

type CreateApiKeyResponse struct {
	Key    ApiKey `json:"key"`
	Secret string `json:"secret"`
}

type UpdateApiKeyRequest struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	PermittedIps []string `json:"permittedIps"`
	State        string   `json:"state,omitempty"`
}

type UpdateApiKeyResponse struct {
	Key ApiKey `json:"key"`
}

type listApiKeysResponse struct {
	Keys []ApiKey `json:"keys"`
}

// ComplianceFramework is a row of the compliance frameworks list. The list
// holds metadata only: there is no endpoint that returns a framework's controls.
type ComplianceFramework struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Type        string `json:"type,omitempty"`
	IsCustom    bool   `json:"isCustom"`
	IsActive    bool   `json:"isActive"`
	CreatedAt   string `json:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

type ComplianceFrameworkDefinition struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Type        string `json:"type,omitempty"`
	IsActive    bool   `json:"isActive"`
}

type CreateComplianceFrameworkRequest struct {
	Definition ComplianceFrameworkDefinition `json:"definition"`
}

type CreateComplianceFrameworkResponse struct {
	ID string `json:"id"`
}

type ComplianceFrameworkInput struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Type        string `json:"type,omitempty"`
	IsActive    bool   `json:"isActive"`
}

type ComplianceControl struct {
	ControlID        string   `json:"controlId"`
	Title            string   `json:"title,omitempty"`
	Description      string   `json:"description,omitempty"`
	ParentControlID  string   `json:"parentControlId,omitempty"`
	RelatedPolicyIDs []string `json:"relatedPolicyIds,omitempty"`
	Manual           bool     `json:"manual"`
	Skipped          bool     `json:"skipped"`
}

// UpsertComplianceFrameworkRequest replaces the framework's metadata and its
// whole control list: a request without controls deletes every control.
type UpsertComplianceFrameworkRequest struct {
	Framework ComplianceFrameworkInput `json:"framework"`
	Controls  []ComplianceControl      `json:"controls"`
}

type listComplianceFrameworksResponse struct {
	TotalResults         json.Number           `json:"totalResults"`
	ItemsPerPage         json.Number           `json:"itemsPerPage"`
	ComplianceFrameworks []ComplianceFramework `json:"complianceFrameworks"`
}

const (
	AutomationActionWebhook = "WEBHOOK"
	AutomationActionTicket  = "TICKET"
	AutomationActionMessage = "MESSAGE"

	// DataSourceEmailNotifications is the MESSAGE destination that delivers email.
	// Slack and Teams need an instance id; email does not.
	DataSourceEmailNotifications = "DATA_SOURCE_ID_RECO_EMAIL_NOTIFICATIONS"
)

// AutomationRule is a row of GET /automation-rules/list.
type AutomationRule struct {
	ID               string                 `json:"id"`
	Name             string                 `json:"name"`
	Description      string                 `json:"description,omitempty"`
	Enabled          bool                   `json:"enabled"`
	TriggerEventType string                 `json:"triggerEventType"`
	TriggerLabel     string                 `json:"triggerLabel,omitempty"`
	FilterExpression string                 `json:"filterExpression,omitempty"`
	Actions          []AutomationRuleAction `json:"actions"`
	Version          int32                  `json:"version"`
	Origin           string                 `json:"origin,omitempty"`
	CreatedBy        string                 `json:"createdBy,omitempty"`
	CreatedAt        *string                `json:"createdAt,omitempty"`
	UpdatedBy        string                 `json:"updatedBy,omitempty"`
	UpdatedAt        *string                `json:"updatedAt,omitempty"`
	LastStatus       string                 `json:"lastStatus,omitempty"`
	LastRunAt        *string                `json:"lastRunAt,omitempty"`
	SuccessCount7d   int32                  `json:"successCount7d"`
	FailureCount7d   int32                  `json:"failureCount7d"`
	CreatedByID      string                 `json:"createdById,omitempty"`
	UpdatedByID      string                 `json:"updatedById,omitempty"`
}

// AutomationRuleAction is one action of an automation rule, in run order.
type AutomationRuleAction struct {
	ID            string         `json:"id,omitempty"`
	ActionType    string         `json:"actionType"`
	DataSourceID  string         `json:"dataSourceId,omitempty"`
	InstanceID    string         `json:"instanceId,omitempty"`
	WebhookID     string         `json:"webhookId,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
	Enabled       *bool          `json:"enabled,omitempty"`
	Recipients    []string       `json:"recipients,omitempty"`
	CCRecipients  []string       `json:"ccRecipients,omitempty"`
	BCCRecipients []string       `json:"bccRecipients,omitempty"`
	TemplateID    string         `json:"templateId,omitempty"`
	TemplateName  string         `json:"templateName,omitempty"`
}

// AutomationRuleDefinition is the editable part of a rule. Enabled is not part of it:
// the update endpoint keeps the current on/off state.
type AutomationRuleDefinition struct {
	Name             string                 `json:"name"`
	Description      string                 `json:"description,omitempty"`
	TriggerEventType string                 `json:"triggerEventType"`
	FilterExpression string                 `json:"filterExpression,omitempty"`
	Actions          []AutomationRuleAction `json:"actions"`
}

type CreateAutomationRuleRequest struct {
	Definition AutomationRuleDefinition `json:"definition"`
	Enabled    bool                     `json:"enabled"`
}

// AutomationRuleResponse is the body of create, update and set-state.
type AutomationRuleResponse struct {
	AutomationRule AutomationRule `json:"automationRule"`
}

type UpdateAutomationRuleRequest struct {
	ID         string                   `json:"id"`
	Definition AutomationRuleDefinition `json:"definition"`
	Version    int32                    `json:"version,omitempty"`
}

type SetAutomationRuleStateRequest struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

type listAutomationRulesResponse struct {
	TotalResults    json.Number      `json:"totalResults"`
	ItemsPerPage    json.Number      `json:"itemsPerPage"`
	AutomationRules []AutomationRule `json:"automationRules"`
}

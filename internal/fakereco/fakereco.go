// Package fakereco is an in-memory fake of the Reco external API, used by unit tests so that the
// client, resources and data sources can be exercised without a real tenant.
//
// It mirrors the details the provider depends on: the /api/v1/external-api prefix, bearer auth,
// SCIM-style `field eq "value"` filters, 1-based startIndex pagination and the per-endpoint
// response envelopes (users report `total`, the other lists report `totalResults`).
//
//nolint:errchkjson,goconst,gocritic // test support that mirrors the API handlers one-to-one
package fakereco

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/recolabs/terraform-provider-reco/internal/client"
	"github.com/recolabs/terraform-provider-reco/internal/tfutil"
)

const (
	// APIKey is the bearer token the fake accepts.
	APIKey = "fake-api-key"

	apiPrefix = "/api/v1/external-api"
	epoch     = "2026-01-01T00:00:00Z"

	noExpiration = "1970-01-01T00:00:00Z"

	// BuiltInFrameworkID is the ID of the built-in (not custom) compliance framework every fake tenant has.
	BuiltInFrameworkID = "00000000-0000-4000-8000-00000000b001"

	updatedEpoch = "2026-01-02T00:00:00Z"
)

var (
	// A conjunction of `field eq "value"` and `field ne "value"` clauses, which is all the provider sends.
	clauseRe    = regexp.MustCompile(`(\w+) (eq|ne) "((?:[^"\\]|\\.)*)"`)
	filterAndRe = regexp.MustCompile(`^(\w+ (?:eq|ne) "(?:[^"\\]|\\.)*")( and \w+ (?:eq|ne) "(?:[^"\\]|\\.)*")*$`)
)

type failRule struct {
	method, pathContains, body string
	status                     int
}

// Server is a running fake Reco API.
type Server struct {
	postureDefs          map[string]client.PostureCheckDefinition
	staleAutomationRule  *client.AutomationRule
	fwCache              map[string][]byte // nil unless CacheComplianceList was called
	controls             map[string][]client.ComplianceControl
	policyInstanceStatus map[string]map[string]string
	*httptest.Server
	posture                                                []client.PostureCheck
	frameworks                                             []client.ComplianceFramework
	roles                                                  []client.RecoRole
	exclusions                                             []client.ThreatDetectionExclusion
	automationRules                                        []client.AutomationRule
	keys                                                   []client.ApiKey
	integs                                                 []client.Integration
	policies                                               []client.ThreatDetectionPolicy
	users                                                  []client.RecoUser
	requests                                               []string
	fails                                                  []failRule
	seq, automationRuleListHides, staleAutomationRulesLeft int
	mu                                                     sync.Mutex
}

// New starts a fake API and shuts it down when the test ends.
func New(tb testing.TB) *Server {
	tb.Helper()
	s := Start()
	tb.Cleanup(s.Close)
	return s
}

// Start starts a fake API that the caller must Close. It is seeded with the two built-in system
// roles that real tenants always have.
func Start() *Server {
	s := &Server{
		roles: []client.RecoRole{
			{Name: "ROLE_SECURITY_VIEWER", Description: "Read-only security viewer", Type: "USER_ROLE_TYPE_SYSTEM", Permissions: []string{"PERM_ALERTS_READ"}},
			{Name: "ROLE_ADMIN", Description: "Administrator", Type: "USER_ROLE_TYPE_SYSTEM", Permissions: []string{"PERM_ALERTS_READ", "PERM_ADMIN"}},
		},
		frameworks: []client.ComplianceFramework{
			{ID: BuiltInFrameworkID, Title: "Built-in framework", Description: "Shipped with Reco", IsCustom: false, IsActive: true, CreatedAt: epoch, UpdatedAt: epoch},
		},
		controls: map[string][]client.ComplianceControl{},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// ProviderConfig returns a `provider "reco"` block pointing at this fake. Its attributes take
// precedence over the RECO_* environment variables, so tests never reach a real tenant even when
// those are set.
func (s *Server) ProviderConfig() string {
	return fmt.Sprintf(`
provider "reco" {
  api_key  = %q
  base_url = %q
}
`, APIKey, s.URL)
}

// FailWith makes every request with the given method whose path contains pathContains fail with
// the given status. Use 4xx statuses: the client retries 429/5xx, which slows tests down.
func (s *Server) FailWith(method, pathContains string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails = append(s.fails, failRule{method: method, pathContains: pathContains, status: status, body: body})
}

// ClearFailures removes all rules added by FailWith.
func (s *Server) ClearFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails = nil
}

// Requests returns "METHOD path" for every request served so far, excluding the query string.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// CountRequests counts requests served so far for the given method and path (without the API prefix).
func (s *Server) CountRequests(method, path string) int {
	want := method + " " + apiPrefix + path
	n := 0
	for _, r := range s.Requests() {
		if r == want {
			n++
		}
	}
	return n
}

// SeedUser adds a user and returns it with its generated ID.
func (s *Server) SeedUser(u client.RecoUser) client.RecoUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addUser(u)
}

// SeedRole adds a custom role.
func (s *Server) SeedRole(r client.RecoRole) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Type == "" {
		r.Type = "USER_ROLE_TYPE_CUSTOM"
	}
	s.roles = append(s.roles, r)
}

// SeedIntegration adds an integration; the API has no endpoint to create them.
func (s *Server) SeedIntegration(i client.Integration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.integs = append(s.integs, i)
}

// SeedPolicy adds a threat detection policy and returns its generated ID.
func (s *Server) SeedPolicy(p client.ThreatDetectionPolicy) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.ID = s.nextID("policy")
	s.policies = append(s.policies, p)
	return p.ID
}

// SeedExclusion adds a threat detection exclusion and returns its generated ID.
func (s *Server) SeedExclusion(e client.ThreatDetectionExclusion) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.ID = s.nextID("exclusion")
	if e.State == "" {
		e.State = client.ExclusionStateOnPermanent
	}
	if e.CreatedAt == nil {
		created := epoch
		e.CreatedAt = &created
		e.UpdatedAt = &created
	}
	s.exclusions = append(s.exclusions, e)
	return e.ID
}

// SeedPostureCheck adds a posture check and returns its generated ID.
func (s *Server) SeedPostureCheck(c client.PostureCheck) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ID = s.nextUUID()
	return s.addPostureCheck(c)
}

// SeedPostureCheckWithID adds a posture check with the given ID, for tests that need a specific ID.
func (s *Server) SeedPostureCheckWithID(id string, c client.PostureCheck) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ID = id
	return s.addPostureCheck(c)
}

func (s *Server) addPostureCheck(c client.PostureCheck) string {
	s.posture = append(s.posture, c)
	s.setPostureDef(c.ID, client.PostureCheckDefinition{
		Title: c.Name, Description: c.Description, DataSource: c.AppSource, ViolationRiskLevel: c.Severity, Tags: c.Tags,
	})
	return c.ID
}

// SeedAPIKey adds an API key and returns its generated ID.
func (s *Server) SeedAPIKey(k client.ApiKey) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k.ID = s.nextID("key")
	s.keys = append(s.keys, k)
	return k.ID
}

// ModifyPostureCheck changes a posture check's stored definition behind the provider's back, to simulate
// an edit made in the Reco UI.
func (s *Server) ModifyPostureCheck(id string, modify func(*client.PostureCheckDefinition)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok := s.postureDefs[id]
	if !ok {
		return false
	}
	modify(&def)
	s.postureDefs[id] = def
	return true
}

// DeleteRole removes a role behind the provider's back, to simulate out-of-band drift.
func (s *Server) DeleteRole(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remove(&s.roles, func(r client.RecoRole) bool { return r.Name == name })
}

// DeleteUser removes a user behind the provider's back.
func (s *Server) DeleteUser(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remove(&s.users, func(u client.RecoUser) bool { return u.UserID == id })
}

// DeletePostureCheck removes a posture check behind the provider's back.
func (s *Server) DeletePostureCheck(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.postureDefs, id)
	return remove(&s.posture, func(c client.PostureCheck) bool { return c.ID == id })
}

// DeletePolicy removes a threat detection policy behind the provider's back.
func (s *Server) DeletePolicy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.policyInstanceStatus, id)
	return remove(&s.policies, func(p client.ThreatDetectionPolicy) bool { return p.ID == id })
}

// ModifyAPIKey changes an API key behind the provider's back, to simulate an edit made in the Reco UI.
func (s *Server) ModifyAPIKey(id string, modify func(*client.ApiKey)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if s.keys[i].ID != id {
			continue
		}
		modify(&s.keys[i])
		return true
	}
	return false
}

// DeleteExclusion removes a threat detection exclusion behind the provider's back.
func (s *Server) DeleteExclusion(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remove(&s.exclusions, func(e client.ThreatDetectionExclusion) bool { return e.ID == id })
}

func (s *Server) PolicyInstanceStatus(id string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyStringMap(s.policyInstanceStatus[id])
}

// DeleteAPIKey removes an API key behind the provider's back.
func (s *Server) DeleteAPIKey(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remove(&s.keys, func(k client.ApiKey) bool { return k.ID == id })
}

// Users returns a copy of the current users.
func (s *Server) Users() []client.RecoUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.RecoUser(nil), s.users...)
}

// Roles returns a copy of the current roles, system roles included.
func (s *Server) Roles() []client.RecoRole {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.RecoRole(nil), s.roles...)
}

// PostureChecks returns a copy of the current posture checks, each with the compliance frameworks that map it.
func (s *Server) PostureChecks() []client.PostureCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.postureWithFrameworks()
}

// Policies returns a copy of the current threat detection policies.
func (s *Server) Policies() []client.ThreatDetectionPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.ThreatDetectionPolicy(nil), s.policies...)
}

// Exclusions returns a copy of the current threat detection exclusions.
func (s *Server) Exclusions() []client.ThreatDetectionExclusion {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.ThreatDetectionExclusion(nil), s.exclusions...)
}

// APIKeys returns a copy of the current API keys.
func (s *Server) APIKeys() []client.ApiKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.ApiKey(nil), s.keys...)
}

func remove[T any](list *[]T, match func(T) bool) bool {
	i := slices.IndexFunc(*list, match)
	if i < 0 {
		return false
	}
	*list = slices.Delete(*list, i, i+1)
	return true
}

func (s *Server) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s-%d", prefix, s.seq)
}

// nextUUID returns a UUID-shaped ID for objects the real API identifies by UUID.
func (s *Server) nextUUID() string {
	s.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.seq)
}

func (s *Server) addUser(u client.RecoUser) client.RecoUser {
	u.UserID = s.nextID("user")
	if u.EnablementStatus == "" {
		u.EnablementStatus = "enabled"
	}
	if u.Segments == nil {
		u.Segments = []string{}
	}
	if u.AuthMethods == nil {
		u.AuthMethods = []string{"password"}
	}
	created := epoch
	u.CreationTime = &created
	s.users = append(s.users, u)
	return u
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.requests = append(s.requests, r.Method+" "+r.URL.Path)

	if r.Header.Get("Authorization") != "Bearer "+APIKey {
		writeError(w, http.StatusUnauthorized, "invalid or missing bearer token")
		return
	}
	if !strings.HasPrefix(r.URL.Path, apiPrefix+"/") {
		writeError(w, http.StatusNotFound, "unknown path "+r.URL.Path)
		return
	}
	for _, f := range s.fails {
		if f.method == r.Method && strings.Contains(r.URL.Path, f.pathContains) {
			writeError(w, f.status, f.body)
			return
		}
	}

	resource, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, apiPrefix+"/"), "/")
	switch resource {
	case "reco-users":
		s.serveUsers(w, r, rest)
	case "roles":
		s.serveRoles(w, r, rest)
	case "posture-checks":
		s.servePostureChecks(w, r, rest)
	case "policies":
		s.servePolicies(w, r, rest)
	case "exclusions":
		s.serveExclusions(w, r, rest)
	case "automation-rules":
		s.serveAutomationRules(w, r, rest)
	case "api-keys":
		s.serveAPIKeys(w, r, rest)
	case "integrations":
		s.serveIntegrations(w, r, rest)
	case "compliance-frameworks":
		s.serveComplianceFrameworks(w, r, rest)
	default:
		writeError(w, http.StatusNotFound, "unknown resource "+resource)
	}
}

func (s *Server) serveUsers(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreateRecoUserRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.users {
			if s.users[i].EmailAddress == req.User.EmailAddress {
				writeError(w, http.StatusConflict, "user with this email already exists")
				return
			}
		}
		writeJSON(w, s.addUser(req.User))
	case r.Method == http.MethodGet && rest == "list":
		page, total, ok := filterAndPage(w, r, s.users, func(u client.RecoUser, field string) string {
			switch field {
			case "userId":
				return u.UserID
			case "emailAddress":
				return u.EmailAddress
			case "name":
				return u.Name
			}
			return ""
		})
		if ok {
			writeJSON(w, map[string]any{"users": nonNil(page), "total": total})
		}
	case r.Method == http.MethodPut && rest == "update":
		var req client.UpdateRecoUserRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.users {
			if s.users[i].UserID != req.User.UserID {
				continue
			}
			u := req.User
			u.CreationTime = s.users[i].CreationTime
			u.AuthMethods = s.users[i].AuthMethods
			u.EnablementStatus = s.users[i].EnablementStatus
			if req.EnablementStatus != "" {
				u.EnablementStatus = req.EnablementStatus
			}
			s.users[i] = u
			writeJSON(w, struct{}{})
			return
		}
		writeError(w, http.StatusNotFound, "user not found")
	case r.Method == http.MethodDelete:
		if !remove(&s.users, func(u client.RecoUser) bool { return u.UserID == rest }) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeJSON(w, struct{}{})
	default:
		writeError(w, http.StatusNotFound, "no such users endpoint")
	}
}

func (s *Server) serveRoles(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreateRecoCustomRoleRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.roles {
			if s.roles[i].Name == req.Role.Name {
				writeError(w, http.StatusConflict, "role already exists")
				return
			}
		}
		created := epoch
		s.roles = append(s.roles, customToRole(req.Role, "USER_ROLE_TYPE_CUSTOM", &created))
		writeJSON(w, struct{}{})
	case r.Method == http.MethodGet && rest == "list":
		matches, ok := filterOnly(w, r, s.roles, func(role client.RecoRole, field string) string {
			if field == "name" {
				return role.Name
			}
			return ""
		})
		if ok {
			writeJSON(w, map[string]any{"roles": nonNil(matches)})
		}
	case r.Method == http.MethodPut && rest == "update":
		var req client.UpdateRecoCustomRoleRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.roles {
			if s.roles[i].Name == req.OriginalName && s.roles[i].Type == "USER_ROLE_TYPE_CUSTOM" {
				s.roles[i] = customToRole(req.Role, s.roles[i].Type, s.roles[i].CreatedAt)
				writeJSON(w, struct{}{})
				return
			}
		}
		writeError(w, http.StatusNotFound, "role not found")
	case r.Method == http.MethodDelete:
		if !remove(&s.roles, func(role client.RecoRole) bool { return role.Name == rest && role.Type == "USER_ROLE_TYPE_CUSTOM" }) {
			writeError(w, http.StatusNotFound, "role not found")
			return
		}
		writeJSON(w, struct{}{})
	default:
		writeError(w, http.StatusNotFound, "no such roles endpoint")
	}
}

func customToRole(c client.RecoCustomRole, roleType string, createdAt *string) client.RecoRole {
	return client.RecoRole{
		Name:        c.Name,
		Description: c.Description,
		Permissions: c.Permissions,
		Resources:   c.Resources,
		Type:        roleType,
		CreatedAt:   createdAt,
	}
}

func (s *Server) servePostureChecks(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreatePostureCheckRequest
		if !readJSON(w, r, &req) {
			return
		}
		c := postureFromDef(&req.Definition)
		c.ID = s.nextUUID()
		s.posture = append(s.posture, c)
		s.setPostureDef(c.ID, req.Definition)
		writeJSON(w, client.CreatePostureCheckResponse{ID: c.ID})
	case r.Method == http.MethodGet && rest == "list":
		page, total, ok := filterAndPage(w, r, s.postureWithFrameworks(), func(c client.PostureCheck, field string) string {
			switch field {
			case "id":
				return c.ID
			case "name":
				return c.Name
			}
			return ""
		})
		if ok {
			writeJSON(w, map[string]any{"totalResults": total, "itemsPerPage": len(page), "postureChecks": nonNil(page)})
		}
	case r.Method == http.MethodGet:
		def, ok := s.postureDefs[rest]
		if !ok {
			writeError(w, http.StatusNotFound, "posture check not found")
			return
		}
		writeJSON(w, map[string]any{"definition": def})
	case r.Method == http.MethodPut && rest == "update":
		var req client.UpdatePostureCheckRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.posture {
			if s.posture[i].ID == req.ID {
				c := postureFromDef(&req.Definition)
				c.ID = req.ID
				s.posture[i] = c
				s.setPostureDef(req.ID, req.Definition)
				writeJSON(w, struct{}{})
				return
			}
		}
		writeError(w, http.StatusNotFound, "posture check not found")
	case r.Method == http.MethodDelete:
		if !remove(&s.posture, func(c client.PostureCheck) bool { return c.ID == rest }) {
			writeError(w, http.StatusNotFound, "posture check not found")
			return
		}
		delete(s.postureDefs, rest)
		writeJSON(w, struct{}{})
	default:
		writeError(w, http.StatusNotFound, "no such posture-checks endpoint")
	}
}

// setPostureDef stores a definition the way the real API does: a plain conditions_jsonata becomes a
// single entity, and entities are folded into conditions_jsonata (AND-ed, each in parentheses).
func (s *Server) setPostureDef(id string, def client.PostureCheckDefinition) {
	if s.postureDefs == nil {
		s.postureDefs = map[string]client.PostureCheckDefinition{}
	}
	if def.DefaultStatus == "" {
		def.DefaultStatus = "POLICY_STATUS_ON" // what the real API applies when none is given
	}
	switch {
	case len(def.Entities) == 0 && def.ConditionsJsonata != "":
		def.Entities = []client.PostureCheckEntity{{Jsonata: def.ConditionsJsonata}}
	case len(def.Entities) == 1:
		def.ConditionsJsonata = def.Entities[0].Jsonata
	case len(def.Entities) > 1:
		parts := make([]string, len(def.Entities))
		for i, e := range def.Entities {
			parts[i] = "(" + e.Jsonata + ")"
		}
		def.ConditionsJsonata = strings.Join(parts, " and ")
	}
	s.postureDefs[id] = def
}

func postureFromDef(d *client.PostureCheckDefinition) client.PostureCheck {
	return client.PostureCheck{
		Name:        d.Title,
		Description: d.Description,
		Tags:        d.Tags,
		Severity:    d.ViolationRiskLevel,
		AppSource:   d.DataSource,
		PolicyType:  "POLICY_TYPE_POSTURE",
	}
}

func (s *Server) servePolicies(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreateThreatDetectionPolicyRequest
		if !readJSON(w, r, &req) {
			return
		}
		p := policyFromDef(req.Definition)
		p.ID = s.nextID("policy")
		s.policies = append(s.policies, p)
		s.setPolicyInstanceStatus(p.ID, req.InstanceToStatus)
		writeJSON(w, client.CreateThreatDetectionPolicyResponse{ID: p.ID})
	case r.Method == http.MethodGet && rest == "list":
		page, total, ok := filterAndPage(w, r, s.policies, func(p client.ThreatDetectionPolicy, field string) string {
			switch field {
			case "id":
				return p.ID
			case "name":
				return p.Name
			}
			return ""
		})
		if ok {
			writeJSON(w, map[string]any{"totalResults": total, "itemsPerPage": len(page), "policies": nonNil(page)})
		}
	case r.Method == http.MethodPut && rest == "update":
		var req client.UpdateThreatDetectionPolicyRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.policies {
			if s.policies[i].ID == req.ID {
				p := policyFromDef(req.Definition)
				p.ID = req.ID
				s.policies[i] = p
				writeJSON(w, struct{}{})
				return
			}
		}
		writeError(w, http.StatusNotFound, "policy not found")
	case r.Method == http.MethodDelete:
		if !remove(&s.policies, func(p client.ThreatDetectionPolicy) bool { return p.ID == rest }) {
			writeError(w, http.StatusNotFound, "policy not found")
			return
		}
		delete(s.policyInstanceStatus, rest)
		writeJSON(w, struct{}{})
	default:
		writeError(w, http.StatusNotFound, "no such policies endpoint")
	}
}

func (s *Server) setPolicyInstanceStatus(id string, status map[string]string) {
	if len(status) == 0 {
		delete(s.policyInstanceStatus, id)
		return
	}
	if s.policyInstanceStatus == nil {
		s.policyInstanceStatus = map[string]map[string]string{}
	}
	s.policyInstanceStatus[id] = copyStringMap(status)
}

func copyStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	maps.Copy(out, src)
	return out
}

func policyFromDef(d client.ThreatDetectionPolicyDefinition) client.ThreatDetectionPolicy {
	created := epoch
	status := d.DefaultStatus
	if status == "" {
		status = "POLICY_STATUS_OFF"
	}
	return client.ThreatDetectionPolicy{
		Name:       d.Title,
		Apps:       []string{d.DataSource},
		Severity:   d.ViolationRiskLevel,
		Status:     status,
		Tags:       d.Tags,
		CreatedAt:  &created,
		PolicyType: "POLICY_TYPE_THREAT_DETECTION",
	}
}

func (s *Server) serveExclusions(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		s.createExclusion(w, r)
	case r.Method == http.MethodGet && rest == "list":
		s.listExclusions(w, r)
	case r.Method == http.MethodPut && rest == "update":
		s.updateExclusion(w, r)
	case r.Method == http.MethodPut && strings.HasSuffix(rest, "/state"):
		s.setExclusionState(w, r, strings.TrimSuffix(rest, "/state"))
	case r.Method == http.MethodDelete:
		s.deleteExclusion(w, rest)
	default:
		writeError(w, http.StatusNotFound, "no such exclusions endpoint")
	}
}

func (s *Server) createExclusion(w http.ResponseWriter, r *http.Request) {
	var req client.CreateThreatDetectionExclusionRequest
	if !readJSON(w, r, &req) {
		return
	}
	if msg := validateExclusionDefinition(req.Definition); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	state := req.State
	if state == "" {
		state = client.ExclusionStateOnPermanent
	}
	until, msg := normalizeExclusionState(state, req.ValidUntil)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	ex := exclusionFromDefinition(req.Definition, s.policies)
	ex.ID = s.nextID("exclusion")
	ex.State = state
	ex.ValidUntil = until
	created := epoch
	ex.CreatedAt = &created
	ex.UpdatedAt = &created
	ex.CreatedBy = "tf-test@example.com"
	s.exclusions = append(s.exclusions, ex)
	writeJSON(w, client.CreateThreatDetectionExclusionResponse{ID: ex.ID})
}

func (s *Server) listExclusions(w http.ResponseWriter, r *http.Request) {
	page, total, ok := filterAndPage(w, r, s.exclusions, func(e client.ThreatDetectionExclusion, field string) string {
		switch field {
		case "id":
			return e.ID
		case "name":
			return e.Name
		}
		return ""
	})
	if ok {
		writeJSON(w, map[string]any{"totalResults": total, "itemsPerPage": len(page), "exclusions": nonNil(page)})
	}
}

func (s *Server) updateExclusion(w http.ResponseWriter, r *http.Request) {
	var req client.UpdateThreatDetectionExclusionRequest
	if !readJSON(w, r, &req) {
		return
	}
	if msg := validateExclusionDefinition(req.Definition); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	for i := range s.exclusions {
		if s.exclusions[i].ID != req.ID {
			continue
		}
		updated := exclusionFromDefinition(req.Definition, s.policies)
		updated.ID = s.exclusions[i].ID
		updated.State = s.exclusions[i].State
		updated.ValidUntil = s.exclusions[i].ValidUntil
		updated.CreatedAt = s.exclusions[i].CreatedAt
		updated.CreatedBy = s.exclusions[i].CreatedBy
		now := time.Now().UTC().Format(time.RFC3339)
		updated.UpdatedAt = &now
		s.exclusions[i] = updated
		writeJSON(w, struct{}{})
		return
	}
	writeError(w, http.StatusNotFound, "exclusion not found")
}

func (s *Server) setExclusionState(w http.ResponseWriter, r *http.Request, id string) {
	var req client.SetThreatDetectionExclusionStateRequest
	if !readJSON(w, r, &req) {
		return
	}
	until, msg := normalizeExclusionState(req.State, req.ValidUntil)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	for i := range s.exclusions {
		if s.exclusions[i].ID != id {
			continue
		}
		s.exclusions[i].State = req.State
		s.exclusions[i].ValidUntil = until
		now := time.Now().UTC().Format(time.RFC3339)
		s.exclusions[i].UpdatedAt = &now
		writeJSON(w, struct{}{})
		return
	}
	writeError(w, http.StatusNotFound, "exclusion not found")
}

func (s *Server) deleteExclusion(w http.ResponseWriter, id string) {
	if !remove(&s.exclusions, func(e client.ThreatDetectionExclusion) bool { return e.ID == id }) {
		writeError(w, http.StatusNotFound, "exclusion not found")
		return
	}
	writeJSON(w, struct{}{})
}

func validateExclusionDefinition(def client.ThreatDetectionExclusionDefinition) string {
	switch {
	case strings.TrimSpace(def.Name) == "":
		return "name must not be empty"
	case strings.TrimSpace(def.Expression) == "":
		return "expression must not be empty"
	case def.IsGlobal && len(def.PolicyIDs) > 0:
		return "policy_ids must be empty when is_global is true"
	case def.IsGlobal && len(def.InstanceIDs) > 0:
		return "instance_ids must be empty when is_global is true"
	case !def.IsGlobal && len(def.PolicyIDs) == 0:
		return "a non-global exclusion must target at least one policy"
	default:
		return ""
	}
}

func normalizeExclusionState(state string, validUntil *string) (*string, string) {
	switch state {
	case client.ExclusionStateOnPermanent, client.ExclusionStateOff:
		return nil, ""
	case client.ExclusionStateOnTemporary:
		if validUntil == nil || strings.TrimSpace(*validUntil) == "" {
			return nil, "valid_until is required when state = ON_TEMPORARY"
		}
		parsed, err := time.Parse(time.RFC3339, *validUntil)
		if err != nil {
			return nil, "valid_until must be an RFC3339 timestamp"
		}
		formatted := parsed.UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
		return &formatted, ""
	default:
		return nil, "unsupported exclusion state " + state
	}
}

func exclusionFromDefinition(def client.ThreatDetectionExclusionDefinition, policies []client.ThreatDetectionPolicy) client.ThreatDetectionExclusion {
	ex := client.ThreatDetectionExclusion{
		Name:        def.Name,
		Description: def.Description,
		Expression:  def.Expression,
		IsGlobal:    def.IsGlobal,
		PolicyIDs:   def.PolicyIDs,
		InstanceIDs: def.InstanceIDs,
	}
	if len(def.PolicyIDs) == 1 {
		ex.PolicyID = def.PolicyIDs[0]
		for _, policy := range policies {
			if policy.ID == ex.PolicyID {
				ex.PolicyName = policy.Name
				break
			}
		}
	}
	return ex
}

// SeedAutomationRule adds a rule and returns its ID. The ID is kept when already set.
func (s *Server) SeedAutomationRule(rule client.AutomationRule) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rule.ID == "" {
		rule.ID = s.nextUUID()
	}
	if rule.Version == 0 {
		rule.Version = 1
	}
	if rule.CreatedAt == nil {
		created := epoch
		rule.CreatedAt = &created
		rule.UpdatedAt = &created
	}
	s.automationRules = append(s.automationRules, rule)
	return rule.ID
}

// AutomationRules returns a copy of the current automation rules.
func (s *Server) AutomationRules() []client.AutomationRule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.AutomationRule(nil), s.automationRules...)
}

// DeleteAutomationRule removes a rule behind the provider's back.
func (s *Server) DeleteAutomationRule(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remove(&s.automationRules, func(rule client.AutomationRule) bool { return rule.ID == id })
}

func (s *Server) serveAutomationRules(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		s.createAutomationRule(w, r)
	case r.Method == http.MethodGet && rest == "list":
		s.listAutomationRules(w, r)
	case r.Method == http.MethodPut && rest == "update":
		s.updateAutomationRule(w, r)
	case r.Method == http.MethodPut && strings.HasSuffix(rest, "/state"):
		s.setAutomationRuleState(w, r, strings.TrimSuffix(rest, "/state"))
	case r.Method == http.MethodDelete && rest != "" && !strings.Contains(rest, "/"):
		s.deleteAutomationRule(w, rest)
	default:
		writeError(w, http.StatusNotFound, "no such automation-rules endpoint")
	}
}

func (s *Server) createAutomationRule(w http.ResponseWriter, r *http.Request) {
	var req client.CreateAutomationRuleRequest
	if !readJSON(w, r, &req) {
		return
	}
	if msg := validateAutomationRuleDefinition(req.Definition); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	for i := range req.Definition.Actions {
		req.Definition.Actions[i].ID = "" // create ignores client action ids
	}
	rule, msg := s.ruleFromDefinition(req.Definition, nil)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	rule.ID = s.nextUUID()
	rule.Enabled = req.Enabled
	rule.Version = 1
	rule.Origin = "API"
	rule.TriggerLabel = automationTriggerLabel(rule.TriggerEventType)
	created := epoch
	rule.CreatedAt = &created
	rule.UpdatedAt = &created
	rule.CreatedBy = "tf-test@example.com"
	s.automationRules = append(s.automationRules, rule)
	writeJSON(w, client.AutomationRuleResponse{AutomationRule: rule})
}

// HideNextAutomationRuleLists makes the next n automation-rule list calls return no
// rows, the same way a read can miss a rule until ClickHouse catches up with Postgres.
func (s *Server) HideNextAutomationRuleLists(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.automationRuleListHides = n
}

// ShowStaleAutomationRule makes the next n list calls return rule instead of the
// current row with the same id, or include it when the current row is already gone.
func (s *Server) ShowStaleAutomationRule(rule client.AutomationRule, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleAutomationRule = &rule
	s.staleAutomationRulesLeft = n
}

func (s *Server) listAutomationRules(w http.ResponseWriter, r *http.Request) {
	if s.automationRuleListHides > 0 {
		s.automationRuleListHides--
		writeJSON(w, map[string]any{"totalResults": 0, "itemsPerPage": 0, "automationRules": []client.AutomationRule{}})
		return
	}
	page, total, ok := filterAndPage(w, r, s.automationRules, automationRuleFilterField)
	if !ok {
		return
	}
	page, total = s.overlayStaleAutomationRule(r, page, total)
	writeJSON(w, map[string]any{
		"totalResults": total, "itemsPerPage": len(page), "automationRules": nonNil(page),
	})
}

func automationRuleFilterField(rule client.AutomationRule, field string) string {
	switch field {
	case "id":
		return rule.ID
	case "name":
		return rule.Name
	default:
		return ""
	}
}

func (s *Server) overlayStaleAutomationRule(r *http.Request, page []client.AutomationRule, total int) ([]client.AutomationRule, int) {
	if s.staleAutomationRulesLeft <= 0 || s.staleAutomationRule == nil {
		return page, total
	}
	snap := *s.staleAutomationRule
	s.staleAutomationRulesLeft--
	matched, ok := filterOnly(httptest.NewRecorder(), r, []client.AutomationRule{snap}, automationRuleFilterField)
	if !ok || len(matched) == 0 {
		return page, total
	}
	for i := range page {
		if page[i].ID == snap.ID {
			page[i] = snap
			return page, total
		}
	}
	return append(page, snap), total + 1
}

func (s *Server) updateAutomationRule(w http.ResponseWriter, r *http.Request) {
	var req client.UpdateAutomationRuleRequest
	if !readJSON(w, r, &req) {
		return
	}
	current, ok := s.findAutomationRule(req.ID)
	if !ok {
		writeError(w, http.StatusNotFound, "automation rule not found")
		return
	}
	if req.Version != 0 && req.Version != current.Version {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("automation rule version %d is not the current version", req.Version))
		return
	}
	if msg := validateAutomationRuleDefinition(req.Definition); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	updated, msg := s.ruleFromDefinition(req.Definition, &current)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	updated.ID = current.ID
	updated.Enabled = current.Enabled
	updated.Version = current.Version + 1
	updated.Origin = current.Origin
	updated.CreatedAt = current.CreatedAt
	updated.CreatedBy = current.CreatedBy
	updated.CreatedByID = current.CreatedByID
	updated.TriggerLabel = automationTriggerLabel(updated.TriggerEventType)
	now := time.Now().UTC().Format(time.RFC3339)
	updated.UpdatedAt = &now
	updated.UpdatedBy = "tf-test@example.com"
	s.storeAutomationRule(updated)
	writeJSON(w, client.AutomationRuleResponse{AutomationRule: updated})
}

func (s *Server) setAutomationRuleState(w http.ResponseWriter, r *http.Request, id string) {
	var req client.SetAutomationRuleStateRequest
	if !readJSON(w, r, &req) {
		return
	}
	current, ok := s.findAutomationRule(id)
	if !ok {
		writeError(w, http.StatusNotFound, "automation rule not found")
		return
	}
	current.Enabled = req.Enabled
	current.Version++
	now := time.Now().UTC().Format(time.RFC3339)
	current.UpdatedAt = &now
	current.UpdatedBy = "tf-test@example.com"
	s.storeAutomationRule(current)
	writeJSON(w, client.AutomationRuleResponse{AutomationRule: current})
}

func (s *Server) deleteAutomationRule(w http.ResponseWriter, id string) {
	if !remove(&s.automationRules, func(rule client.AutomationRule) bool { return rule.ID == id }) {
		writeError(w, http.StatusNotFound, "automation rule not found")
		return
	}
	writeJSON(w, struct{}{})
}

func (s *Server) findAutomationRule(id string) (client.AutomationRule, bool) {
	for i := range s.automationRules {
		if s.automationRules[i].ID == id {
			return s.automationRules[i], true
		}
	}
	return client.AutomationRule{}, false
}

func (s *Server) storeAutomationRule(rule client.AutomationRule) {
	for i := range s.automationRules {
		if s.automationRules[i].ID == rule.ID {
			s.automationRules[i] = rule
			return
		}
	}
}

func (s *Server) ruleFromDefinition(def client.AutomationRuleDefinition, current *client.AutomationRule) (client.AutomationRule, string) {
	rule := client.AutomationRule{
		Name:             def.Name,
		Description:      def.Description,
		TriggerEventType: def.TriggerEventType,
		FilterExpression: def.FilterExpression,
		Actions:          append([]client.AutomationRuleAction(nil), def.Actions...),
	}
	stored := map[string]client.AutomationRuleAction{}
	if current != nil {
		for _, action := range current.Actions {
			stored[action.ID] = action
		}
	}
	for i := range rule.Actions {
		action := &rule.Actions[i]
		var previous *client.AutomationRuleAction
		if current != nil && action.ID != "" {
			found, ok := stored[action.ID]
			if !ok {
				return client.AutomationRule{}, fmt.Sprintf("actions[%d].id %q is not an action of this rule", i, action.ID)
			}
			previous = &found
		}
		s.stampAutomationAction(action, previous)
	}
	return rule, ""
}

func (s *Server) stampAutomationAction(action *client.AutomationRuleAction, stored *client.AutomationRuleAction) {
	if action.ID == "" {
		action.ID = s.nextUUID()
	}
	if action.Enabled == nil {
		enabled := true
		if stored != nil && stored.Enabled != nil {
			enabled = *stored.Enabled
		}
		action.Enabled = &enabled
	}
	if action.TemplateID != "" && action.TemplateName == "" {
		action.TemplateName = "Alert template"
	}
}

func validateAutomationRuleDefinition(def client.AutomationRuleDefinition) string {
	switch {
	case strings.TrimSpace(def.Name) == "":
		return "name must not be empty"
	case strings.TrimSpace(def.TriggerEventType) == "":
		return "triggerEventType must not be empty"
	case len(def.Actions) == 0:
		return "at least one action is required"
	}
	for i := range def.Actions {
		if msg := validateAutomationAction(i, def.Actions[i]); msg != "" {
			return msg
		}
	}
	return ""
}

func validateAutomationAction(index int, action client.AutomationRuleAction) string {
	switch action.ActionType {
	case client.AutomationActionWebhook:
		if strings.TrimSpace(action.WebhookID) == "" {
			return fmt.Sprintf("actions[%d] webhookId is required", index)
		}
	case client.AutomationActionTicket:
		if strings.TrimSpace(action.DataSourceID) == "" || strings.TrimSpace(action.InstanceID) == "" {
			return fmt.Sprintf("actions[%d] dataSourceId and instanceId are required", index)
		}
	case client.AutomationActionMessage:
		if msg := validateMessageAction(index, action); msg != "" {
			return msg
		}
	default:
		return fmt.Sprintf("actions[%d] actionType must be WEBHOOK, TICKET or MESSAGE", index)
	}
	return ""
}

func validateMessageAction(index int, action client.AutomationRuleAction) string {
	switch {
	case strings.TrimSpace(action.DataSourceID) == "":
		return fmt.Sprintf("actions[%d] dataSourceId is required", index)
	case len(action.Recipients) == 0:
		return fmt.Sprintf("actions[%d] recipients are required", index)
	case configString(action.Config, "message") == "":
		return fmt.Sprintf("actions[%d] config.message is required", index)
	case action.DataSourceID == client.DataSourceEmailNotifications && configString(action.Config, "subject") == "":
		return fmt.Sprintf("actions[%d] config.subject is required", index)
	default:
		return ""
	}
}

func configString(config map[string]any, key string) string {
	value, _ := config[key].(string)
	return strings.TrimSpace(value)
}

func automationTriggerLabel(eventType string) string {
	if eventType == "RECO_EVENT_TYPE_NEW_POLICY_ALERT_CREATED" {
		return "Alert Created"
	}
	if eventType == "" {
		return ""
	}
	return eventType
}

func (s *Server) serveAPIKeys(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreateApiKeyRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.keys {
			if s.keys[i].Name == req.Name {
				writeError(w, http.StatusConflict, "an API key with this name already exists")
				return
			}
		}
		created := time.Now().UTC().Format(time.RFC3339)
		expiration := req.Expiration
		if expiration == nil {
			// The real API reports "no expiration" as the Unix epoch.
			noExpiry := noExpiration
			expiration = &noExpiry
		}
		key := client.ApiKey{
			ID:           s.nextID("key"),
			Name:         req.Name,
			Role:         req.Role,
			CreatedBy:    "tf-test@example.com",
			State:        "APPLICATION_KEY_STATE_ACTIVE",
			PermittedIps: req.PermittedIps,
			Expiration:   expiration,
			CreatedAt:    &created,
		}
		s.keys = append(s.keys, key)
		writeJSON(w, client.CreateApiKeyResponse{Key: key, Secret: "secret-for-" + key.ID})
	case r.Method == http.MethodGet && rest == "list":
		writeJSON(w, map[string]any{"keys": nonNil(s.keys)})
	case r.Method == http.MethodPut && rest == "update":
		var req client.UpdateApiKeyRequest
		if !readJSON(w, r, &req) {
			return
		}
		for i := range s.keys {
			if s.keys[i].ID == req.ID {
				if req.State != "" && req.State != "APPLICATION_KEY_STATE_ACTIVE" && req.State != "APPLICATION_KEY_STATE_RETIRED" {
					writeError(w, http.StatusBadRequest, "invalid API key state "+req.State)
					return
				}
				s.keys[i].Name = req.Name
				s.keys[i].Role = req.Role
				s.keys[i].PermittedIps = req.PermittedIps
				if req.State != "" {
					s.keys[i].State = req.State
				}
				writeJSON(w, client.UpdateApiKeyResponse{Key: s.keys[i]})
				return
			}
		}
		writeError(w, http.StatusNotFound, "API key not found")
	case r.Method == http.MethodDelete:
		if !remove(&s.keys, func(k client.ApiKey) bool { return k.ID == rest }) {
			writeError(w, http.StatusNotFound, "API key not found")
			return
		}
		writeJSON(w, struct{}{})
	default:
		writeError(w, http.StatusNotFound, "no such api-keys endpoint")
	}
}

func (s *Server) serveIntegrations(w http.ResponseWriter, r *http.Request, rest string) {
	if r.Method != http.MethodGet || rest != "list" {
		writeError(w, http.StatusNotFound, "no such integrations endpoint")
		return
	}
	page, total, ok := filterAndPage(w, r, s.integs, func(i client.Integration, field string) string {
		if field == "app" {
			return i.App
		}
		return ""
	})
	if ok {
		writeJSON(w, map[string]any{"totalResults": total, "itemsPerPage": len(page), "integrations": nonNil(page)})
	}
}

// filterOnly applies the SCIM query parameter and returns every match.
// ListRequest binds `filters`. `filter` is accepted only when `filters` is absent.
func filterOnly[T any](w http.ResponseWriter, r *http.Request, items []T, field func(T, string) string) ([]T, bool) {
	query := r.URL.Query()
	filter := query.Get("filters")
	if filter == "" {
		filter = query.Get("filter")
	}
	if filter == "" {
		return items, true
	}
	if !filterAndRe.MatchString(filter) {
		writeError(w, http.StatusBadRequest, "unsupported filter: "+filter)
		return nil, false
	}
	unquote := strings.NewReplacer(`\\`, `\`, `\"`, `"`)
	clauses := clauseRe.FindAllStringSubmatch(filter, -1)
	var out []T
	for _, it := range items {
		matches := true
		for _, c := range clauses {
			if (field(it, c[1]) == unquote.Replace(c[3])) != (c[2] == "eq") {
				matches = false
				break
			}
		}
		if matches {
			out = append(out, it)
		}
	}
	return out, true
}

// filterAndPage applies `filters`, then `startIndex` (1-based; absent or 0 means the start) and
// `count` (absent means everything). It returns the page and the total number of matches.
func filterAndPage[T any](w http.ResponseWriter, r *http.Request, items []T, field func(T, string) string) ([]T, int, bool) {
	matches, ok := filterOnly(w, r, items, field)
	if !ok {
		return nil, 0, false
	}
	q := r.URL.Query()
	start := 0
	if v := q.Get("startIndex"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid startIndex")
			return nil, 0, false
		}
		start = max(n-1, 0)
	}
	start = min(start, len(matches))
	end := len(matches)
	if v := q.Get("count"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid count")
			return nil, 0, false
		}
		end = min(start+n, len(matches))
	}
	return matches[start:end], len(matches), true
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// postureWithFrameworks returns the posture checks with the titles of the compliance frameworks that
// map a control to each of them, as the real list does.
func (s *Server) postureWithFrameworks() []client.PostureCheck {
	out := make([]client.PostureCheck, len(s.posture))
	for i, check := range s.posture {
		check.ComplianceFrameworks = nil
		for _, fw := range s.frameworks {
			for _, control := range s.controls[fw.ID] {
				if slices.Contains(control.RelatedPolicyIDs, check.ID) && !slices.Contains(check.ComplianceFrameworks, fw.Title) {
					check.ComplianceFrameworks = append(check.ComplianceFrameworks, fw.Title)
				}
			}
		}
		out[i] = check
	}
	return out
}

// serveComplianceFrameworks mirrors the details of the real endpoints that shape the resource: the list
// has no controls, upsert replaces every control and applies is_active only when it creates the framework,
// built-in frameworks cannot be changed, related posture checks must exist and delete of a missing
// framework succeeds.
func (s *Server) serveComplianceFrameworks(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case r.Method == http.MethodPost && rest == "create":
		var req client.CreateComplianceFrameworkRequest
		if !readJSON(w, r, &req) {
			return
		}
		if req.Definition.Title == "" {
			writeError(w, http.StatusBadRequest, "title is required")
			return
		}
		fw := client.ComplianceFramework{
			ID: s.nextUUID(), Title: req.Definition.Title, Description: req.Definition.Description,
			Version: req.Definition.Version, Type: req.Definition.Type,
			IsCustom: true, IsActive: req.Definition.IsActive, CreatedAt: epoch, UpdatedAt: epoch,
		}
		s.frameworks = append(s.frameworks, fw)
		writeJSON(w, client.CreateComplianceFrameworkResponse{ID: fw.ID})
	case r.Method == http.MethodGet && rest == "list":
		if body, ok := s.fwCache[r.URL.RawQuery]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			return
		}
		sorted := append([]client.ComplianceFramework(nil), s.frameworks...)
		slices.SortFunc(sorted, func(a, b client.ComplianceFramework) int { return strings.Compare(a.Title, b.Title) })
		page, total, ok := filterAndPage(w, r, sorted, func(f client.ComplianceFramework, field string) string {
			switch field {
			case "id":
				return f.ID
			case "title":
				return f.Title
			}
			return ""
		})
		if ok {
			resp := map[string]any{"totalResults": total, "itemsPerPage": len(page), "complianceFrameworks": nonNil(page)}
			if s.fwCache != nil {
				s.fwCache[r.URL.RawQuery], _ = json.Marshal(resp)
			}
			writeJSON(w, resp)
		}
	case r.Method == http.MethodPut && rest == "upsert":
		s.upsertFramework(w, r)
	case r.Method == http.MethodDelete:
		i := slices.IndexFunc(s.frameworks, func(f client.ComplianceFramework) bool { return f.ID == rest })
		if i >= 0 && !s.frameworks[i].IsCustom {
			writeError(w, http.StatusForbidden, "built-in frameworks cannot be deleted")
			return
		}
		if i >= 0 {
			s.frameworks = slices.Delete(s.frameworks, i, i+1)
			delete(s.controls, rest)
		}
		writeJSON(w, struct{}{}) // deleting a framework that does not exist is not an error
	default:
		writeError(w, http.StatusNotFound, "no such compliance-frameworks endpoint")
	}
}

func (s *Server) upsertFramework(w http.ResponseWriter, r *http.Request) {
	var req client.UpsertComplianceFrameworkRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !tfutil.UUIDPattern.MatchString(req.Framework.ID) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("id %q is not a valid UUID", req.Framework.ID))
		return
	}
	if msg := invalidControlTree(req.Controls); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	for _, control := range req.Controls {
		for _, policyID := range control.RelatedPolicyIDs {
			if !slices.ContainsFunc(s.posture, func(c client.PostureCheck) bool { return c.ID == policyID }) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("related_policy_id %q does not exist", policyID))
				return
			}
		}
	}
	input := req.Framework
	i := slices.IndexFunc(s.frameworks, func(f client.ComplianceFramework) bool { return f.ID == input.ID })
	switch {
	case i >= 0 && !s.frameworks[i].IsCustom:
		writeError(w, http.StatusForbidden, "built-in frameworks cannot be edited")
		return
	case i >= 0:
		fw := &s.frameworks[i] // is_active is not applied to an existing framework
		fw.Title, fw.Description, fw.Version, fw.Type = input.Title, input.Description, input.Version, input.Type
		fw.UpdatedAt = updatedEpoch
	default:
		s.frameworks = append(s.frameworks, client.ComplianceFramework{
			ID: input.ID, Title: input.Title, Description: input.Description, Version: input.Version, Type: input.Type,
			IsCustom: true, IsActive: input.IsActive, CreatedAt: epoch, UpdatedAt: epoch,
		})
	}
	s.controls[input.ID] = req.Controls
	writeJSON(w, struct{}{})
}

// SeedComplianceFramework adds a custom compliance framework with its controls and returns its ID.
func (s *Server) SeedComplianceFramework(f client.ComplianceFramework, controls []client.ComplianceControl) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f.ID = s.nextUUID()
	f.IsCustom = true
	f.CreatedAt, f.UpdatedAt = epoch, epoch
	s.frameworks = append(s.frameworks, f)
	s.controls[f.ID] = controls
	return f.ID
}

// ComplianceFrameworks returns a copy of the current compliance frameworks, the built-in one included.
func (s *Server) ComplianceFrameworks() []client.ComplianceFramework {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.ComplianceFramework(nil), s.frameworks...)
}

// ComplianceControls returns a copy of a framework's controls. The API has no endpoint that does.
func (s *Server) ComplianceControls(frameworkID string) []client.ComplianceControl {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]client.ComplianceControl(nil), s.controls[frameworkID]...)
}

// ModifyComplianceFramework changes a framework behind the provider's back, to simulate an edit made in
// the Reco UI.
func (s *Server) ModifyComplianceFramework(id string, modify func(*client.ComplianceFramework)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.frameworks, func(f client.ComplianceFramework) bool { return f.ID == id })
	if i < 0 {
		return false
	}
	modify(&s.frameworks[i])
	return true
}

// DeleteComplianceFramework removes a framework behind the provider's back.
func (s *Server) DeleteComplianceFramework(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.controls, id)
	return remove(&s.frameworks, func(f client.ComplianceFramework) bool { return f.ID == id })
}

// CacheComplianceList makes the compliance framework list serve repeated queries from a cache that writes never
// invalidate, like the real API.
func (s *Server) CacheComplianceList() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fwCache = map[string][]byte{}
}

// invalidControlTree applies the API's rules for a framework's controls: unique IDs, and parents that exist,
// are not the control itself and do not form a cycle. It returns the reason a request is rejected, or "".
func invalidControlTree(controls []client.ComplianceControl) string {
	parents := make(map[string]string, len(controls))
	for _, control := range controls {
		if _, dup := parents[control.ControlID]; dup {
			return fmt.Sprintf("duplicate control_id %q", control.ControlID)
		}
		parents[control.ControlID] = control.ParentControlID
	}
	for id, parent := range parents {
		if parent == "" {
			continue
		}
		if parent == id {
			return fmt.Sprintf("control %q is its own parent", id)
		}
		if _, ok := parents[parent]; !ok {
			return fmt.Sprintf("control %q has unknown parent %q", id, parent)
		}
	}
	for id := range parents {
		seen := map[string]bool{id: true}
		for cur := parents[id]; cur != ""; cur = parents[cur] {
			if seen[cur] {
				return fmt.Sprintf("control %q is part of a parent cycle", id)
			}
			seen[cur] = true
		}
	}
	return ""
}

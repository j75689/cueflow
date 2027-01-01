package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/crew"
	"github.com/j75689/cueflow/internal/domain"
	"github.com/j75689/cueflow/internal/store"
)

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	org, err := s.ReqOrg(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	as, err := s.Store.ListAgents(r.Context(), org.ID)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, as)
}

func (s *Server) getAgent(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	a, err := s.Store.GetAgent(r.Context(), id)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, a)
}

type agentBody struct {
	Name               *string      `json:"name"`
	Slug               *string      `json:"slug"`
	Avatar             *string      `json:"avatar"`
	Role               *string      `json:"role"`
	Description        *string      `json:"description"`
	Instructions       *string      `json:"instructions"`
	Capabilities       *[]string    `json:"capabilities"`
	LLMConnectorID     NullableID   `json:"llm_connector_id"`
	SearchConnectorID  NullableID   `json:"search_connector_id"`
	RuntimeConnectorID NullableID   `json:"runtime_connector_id"`
	SourceConnectorIDs *[]uuid.UUID `json:"source_connector_ids"`
	ToolConnectorIDs   *[]uuid.UUID `json:"tool_connector_ids"`
	ActionConnectorIDs *[]uuid.UUID `json:"action_connector_ids"`
	Language           *string      `json:"language"`
	Effort             *string      `json:"effort"`
	Platforms          *[]string    `json:"platforms"`
	MaxTurns           *int         `json:"max_turns"`
	AutoHandOff        *bool        `json:"auto_handoff"`
	AutoRecover        *int         `json:"auto_recover"`
	IsActive           *bool        `json:"is_active"`
}

func (b *agentBody) apply(a *store.Agent) {
	for _, f := range []struct {
		dst *string
		src *string
	}{{&a.Name, b.Name}, {&a.Slug, b.Slug}, {&a.Avatar, b.Avatar}, {&a.Role, b.Role}, {&a.Description, b.Description},
		{&a.Instructions, b.Instructions}, {&a.Language, b.Language}, {&a.Effort, b.Effort}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	if b.Capabilities != nil {
		a.Capabilities = *b.Capabilities
	}
	if b.SourceConnectorIDs != nil {
		a.SourceConnectorIDs = *b.SourceConnectorIDs
	}
	if b.ToolConnectorIDs != nil {
		a.ToolConnectorIDs = *b.ToolConnectorIDs
	}
	if b.ActionConnectorIDs != nil {
		a.ActionConnectorIDs = *b.ActionConnectorIDs
	}
	if b.Platforms != nil {
		a.Platforms = *b.Platforms
	}
	if b.MaxTurns != nil {
		a.MaxTurns = *b.MaxTurns
	}
	if b.AutoHandOff != nil {
		a.AutoHandOff = *b.AutoHandOff
	}
	if b.AutoRecover != nil {
		a.AutoRecover = *b.AutoRecover
	}
	if b.IsActive != nil {
		a.IsActive = *b.IsActive
	}
	if b.LLMConnectorID.Set {
		a.LLMConnectorID = b.LLMConnectorID.Value
	}
	if b.SearchConnectorID.Set {
		a.SearchConnectorID = b.SearchConnectorID.Value
	}
	if b.RuntimeConnectorID.Set {
		a.RuntimeConnectorID = b.RuntimeConnectorID.Value
	}
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	var body agentBody
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	org, err := s.ReqOrg(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	a := &store.Agent{OrgID: org.ID, IsActive: true, Language: "en", MaxTurns: 12}
	body.apply(a)
	if err := s.checkToolServers(r.Context(), a.ToolConnectorIDs); err != nil {
		s.Fail(w, err)
		return
	}
	if err := s.checkActions(r.Context(), a.ActionConnectorIDs); err != nil {
		s.Fail(w, err)
		return
	}
	out, err := s.Store.CreateAgent(r.Context(), a)
	if err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.Publish(out.OrgID, "agent.updated", map[string]any{"id": out.ID})
	WriteJSON(w, http.StatusCreated, out)
}

// importTeam applies a team template file to the org; slugs the org already has are skipped.
func (s *Server) importTeam(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		s.Fail(w, err)
		return
	}
	team, err := crew.ParseTeam(body)
	if err != nil {
		s.Fail(w, err)
		return
	}
	org, err := s.ReqOrg(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	created, skipped, err := crew.ApplyTeam(r.Context(), s.Store, org.ID, team)
	for _, a := range created {
		s.Broker.Publish(a.OrgID, "agent.updated", map[string]any{"id": a.ID})
	}
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"created": created, "skipped": skipped})
}

// exportTeam is the org's agents as a team template file.
func (s *Server) exportTeam(w http.ResponseWriter, r *http.Request) {
	org, err := s.ReqOrg(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	agents, err := s.Store.ListAgents(r.Context(), org.ID)
	if err != nil {
		s.Fail(w, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+store.Slugify(org.Name)+`-team.json"`)
	WriteJSON(w, http.StatusOK, crew.TeamFromAgents(org.Name, agents))
}

func (s *Server) updateAgent(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	var body agentBody
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	a, err := s.Store.GetAgent(r.Context(), id)
	if err != nil {
		s.Fail(w, err)
		return
	}
	body.apply(a)
	if err := s.checkToolServers(r.Context(), a.ToolConnectorIDs); err != nil {
		s.Fail(w, err)
		return
	}
	// Only a list the body sends: a stored one may name a connector since deleted or renamed, and
	// that must not block unrelated updates such as pausing the agent.
	if body.ActionConnectorIDs != nil {
		if err := s.checkActions(r.Context(), a.ActionConnectorIDs); err != nil {
			s.Fail(w, err)
			return
		}
	}
	out, err := s.Store.UpdateAgent(r.Context(), a)
	if err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.Publish(out.OrgID, "agent.updated", map[string]any{"id": out.ID})
	s.Crew.Wake() // an agent may have been re-enabled with TODO work waiting
	WriteJSON(w, http.StatusOK, out)
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	// Stop anything it is running; its tasks become unassigned (FK ON DELETE SET NULL).
	if tasks, err := s.Store.ListTasks(r.Context(), store.TaskFilter{AssigneeID: &id, Statuses: []store.TaskStatus{store.TaskInProgress}}); err == nil {
		for _, t := range tasks {
			s.Crew.Cancel(t.ID)
		}
	}
	org := uuid.Nil
	if a, err := s.Store.GetAgent(r.Context(), id); err == nil {
		org = a.OrgID
	}
	if err := s.Store.DeleteAgent(r.Context(), id); err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.Publish(org, "agent.updated", map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	ms, err := s.Store.Memories(r.Context(), id, r.URL.Query().Get("q"), QueryInt(r, "limit", 100))
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, ms)
}

func (s *Server) addMemory(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	m, err := s.Store.AddMemory(r.Context(), id, body.Content)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, m)
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	mid, err := uuid.Parse(chi.URLParam(r, "memoryId"))
	if err != nil {
		s.Fail(w, domain.ErrNotFound)
		return
	}
	if err := s.Store.DeleteMemory(r.Context(), id, mid); err != nil {
		s.Fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkToolServers ensures every id names an MCP tool server connector.
func (s *Server) checkToolServers(ctx context.Context, ids []uuid.UUID) error {
	for _, id := range ids {
		c, err := s.Store.GetConnector(ctx, id)
		if err != nil || c.Kind != connector.KindTools {
			return &store.ValidationError{Msg: fmt.Sprintf("connector %s is not an MCP tool server", id)}
		}
	}
	return nil
}

// checkActions refuses ids that are not action connectors, and two with the same name: the agent
// picks one by name.
func (s *Server) checkActions(ctx context.Context, ids []uuid.UUID) error {
	names, seen := map[string]bool{}, map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] {
			return &store.ValidationError{Msg: fmt.Sprintf("connector %s is listed twice", id)}
		}
		seen[id] = true
		c, err := s.Store.GetConnector(ctx, id)
		if err != nil || c.Kind != connector.KindAction {
			return &store.ValidationError{Msg: fmt.Sprintf("connector %s is not an action connector", id)}
		}
		name := strings.ToLower(strings.TrimSpace(c.Name))
		if names[name] {
			return &store.ValidationError{Msg: "action connectors must have distinct names"}
		}
		names[name] = true
	}
	return nil
}

// --- agent tokens (self-driven external agents) ---

func (s *Server) listAgentTokens(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	tokens, err := s.Store.ListAgentTokens(r.Context(), id)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, tokens)
}

func (s *Server) createAgentToken(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	t, plain, err := s.Store.CreateAgentToken(r.Context(), id, body.Name)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"id": t.ID, "name": t.Name, "token": plain, "created_at": t.CreatedAt,
		"mcp_url": strings.TrimRight(s.machineURL(), "/") + MCPPath})
}

func (s *Server) revokeAgentToken(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	tid, err := uuid.Parse(chi.URLParam(r, "tokenId"))
	if err != nil {
		s.Fail(w, &store.ValidationError{Msg: "bad token id"})
		return
	}
	if err := s.Store.RevokeAgentToken(r.Context(), id, tid); err != nil {
		s.Fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

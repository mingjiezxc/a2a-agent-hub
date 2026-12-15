package kagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// SyncResult reports one discovery run. Errors are per-agent display/refresh
// problems, not a failed source (list errors are returned as the Go error).
type SyncResult struct {
	Scanned     int      `json:"scanned"`
	Created     int      `json:"created"`
	Adopted     int      `json:"adopted"`
	Updated     int      `json:"updated"`
	Missing     int      `json:"missing"`
	Refreshed   int      `json:"refreshed"`
	URLChanged  int      `json:"url_changed"`
	AuthCleared int      `json:"auth_cleared"`
	Warnings    []string `json:"warnings,omitempty"`
	Errors      []string `json:"errors,omitempty"`
}

func (r SyncResult) changed() bool {
	return r.Created+r.Adopted+r.Updated+r.Missing+r.URLChanged+r.AuthCleared > 0
}

// discovered is one Agent CR normalized for reconciliation.
type discovered struct {
	ref       string
	name      string
	namespace string
	url       string
	metaJSON  string
	meta      domain.KagentMeta
}

// syncSource lists the kagent catalog and reconciles the hub agents. It always
// writes the source status/last_synced, even when the list call fails.
func (s *Service) syncSource(ctx context.Context, src domain.AgentSource, actor agents.Actor, auditAlways bool) (SyncResult, error) {
	res := SyncResult{}
	now := s.now()

	client, err := s.newClient(ctx, src.ClusterID, src.Namespace)
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}
	agentItems, err := client.List(ctx, "agents")
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}
	templateItems, err := client.List(ctx, "agenttemplates")
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}
	modelItems, err := client.List(ctx, "modelconfigs")
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}
	mcpItems, err := client.List(ctx, "remotemcpservers")
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}

	agentCRs, warnings := parseList[agentCR](agentItems, "Agent")
	res.Warnings = append(res.Warnings, warnings...)
	templates, warnings := parseList[templateCR](templateItems, "AgentTemplate")
	res.Warnings = append(res.Warnings, warnings...)
	models, warnings := parseList[modelConfigCR](modelItems, "ModelConfig")
	res.Warnings = append(res.Warnings, warnings...)
	mcpServers, warnings := parseList[mcpServerCR](mcpItems, "RemoteMCPServer")
	res.Warnings = append(res.Warnings, warnings...)

	catalog := resources{
		templates:    make(map[string]templateCR, len(templates)),
		modelConfigs: make(map[string]modelConfigCR, len(models)),
		mcpServers:   make(map[string]mcpServerCR, len(mcpServers)),
	}
	for _, t := range templates {
		catalog.templates[t.Metadata.Name] = t
	}
	for _, m := range models {
		catalog.modelConfigs[m.Metadata.Name] = m
	}
	for _, m := range mcpServers {
		catalog.mcpServers[m.Metadata.Name] = m
	}

	items := make([]discovered, 0, len(agentCRs))
	for _, cr := range agentCRs {
		name := strings.TrimSpace(cr.Metadata.Name)
		ns := strings.TrimSpace(cr.Metadata.Namespace)
		if ns == "" {
			ns = src.Namespace
		}
		if name == "" || ns == "" {
			res.Warnings = append(res.Warnings, "跳过缺少 name/namespace 的 Agent")
			continue
		}
		meta := buildMeta(cr, catalog)
		raw, err := json.Marshal(meta)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("序列化 %s/%s 的元数据失败: %v", ns, name, err))
			continue
		}
		items = append(items, discovered{
			ref:       domain.AgentSourceKindKagent + "/" + ns + "/" + name,
			name:      name,
			namespace: ns,
			url:       strings.TrimRight(src.ControllerURL, "/") + "/agents/" + ns + "/" + name,
			metaJSON:  string(raw),
			meta:      meta,
		})
	}
	res.Scanned = len(items)

	hubAgents, err := s.agents.List(ctx)
	if err != nil {
		s.markSource(ctx, src, err, now)
		return res, err
	}
	linkedByRef := make(map[string]domain.Agent, len(hubAgents))
	byURL := make(map[string]domain.Agent, len(hubAgents))
	unlinkedBySuffix := make(map[string]domain.Agent, len(hubAgents))
	for _, agent := range hubAgents {
		if agent.SourceID == src.ID && agent.SourceRef != "" {
			linkedByRef[agent.SourceRef] = agent
		}
		if agent.URL != "" {
			byURL[agent.URL] = agent
		}
		if agent.SourceID == "" {
			if suffix := agentSuffix(agent.URL); suffix != "" {
				unlinkedBySuffix[suffix] = agent
			}
		}
	}

	discoveredRefs := make(map[string]struct{}, len(items))
	refreshIDs := make(map[string]struct{})
	var sourceErr error
	for _, item := range items {
		discoveredRefs[item.ref] = struct{}{}
		existing, found := linkedByRef[item.ref]
		if !found {
			existing, found = byURL[item.url]
		}
		if !found {
			// The .svc fallback is for rows seeded behind the gateway in the
			// Hub's own cluster. Never use suffix adoption for an external
			// cluster: two clusters can share a namespace/name/ingress host and
			// a wrong adoption would silently repoint another cluster's agent.
			if src.ClusterID == domain.KubeClusterBuiltInID {
				if candidate, ok := unlinkedBySuffix[item.namespace+"/"+item.name]; ok && adoptableURL(candidate.URL, item.url) {
					existing, found = candidate, true
				}
			}
		}
		if found && existing.SourceID != "" && existing.SourceID != src.ID {
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("%s 已属于其他关联，跳过", item.ref))
			continue
		}
		if found {
			adopted := existing.SourceID == ""
			urlChanged := existing.URL != item.url
			authCleared := existing.AuthType != domain.AuthTypeNone || existing.AuthSecretEnc != "" || existing.AuthHeaderName != ""
			wasMissing := existing.SourceState == domain.AgentSourceStateMissing
			updated, changed, linkErr := s.agents.LinkSource(ctx, actor, existing.ID, agents.LinkPatch{
				SourceID:    src.ID,
				SourceRef:   item.ref,
				SourceState: domain.AgentSourceStateActive,
				SourceMeta:  item.metaJSON,
				Description: item.meta.Description,
				URL:         item.url,
				ClearAuth:   true,
			})
			if linkErr != nil {
				if errors.Is(linkErr, agents.ErrSourceConflict) {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s 已属于其他关联，跳过", item.ref))
					continue
				}
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", item.ref, linkErr))
				if sourceErr == nil {
					sourceErr = linkErr
				}
				continue
			}
			if adopted {
				res.Adopted++
			}
			if changed {
				res.Updated++
			}
			if urlChanged {
				res.URLChanged++
			}
			if authCleared {
				res.AuthCleared++
			}
			if adopted || urlChanged || wasMissing || staleCard(existing.LastCheckedAt, now) {
				refreshIDs[updated.ID] = struct{}{}
			}
			linkedByRef[item.ref] = *updated
			byURL[item.url] = *updated
			continue
		}

		created, wasCreated, importErr := s.agents.Import(ctx, actor, agents.ImportInput{
			Name:        item.name,
			Description: item.meta.Description,
			URL:         item.url,
			AccessMode:  src.DefaultAccessMode,
			SourceID:    src.ID,
			SourceRef:   item.ref,
			SourceState: domain.AgentSourceStateActive,
			SourceMeta:  item.metaJSON,
		})
		if importErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", item.ref, importErr))
			if sourceErr == nil {
				sourceErr = importErr
			}
			continue
		}
		if wasCreated {
			res.Created++
			refreshIDs[created.ID] = struct{}{}
			linkedByRef[item.ref] = *created
			byURL[item.url] = *created
			continue
		}
		if created.SourceID != "" && created.SourceID != src.ID {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s 已属于其他关联，跳过", item.ref))
			continue
		}
		// A concurrent writer registered the URL between List and Import;
		// converge it like any other adopted row.
		updated, changed, linkErr := s.agents.LinkSource(ctx, actor, created.ID, agents.LinkPatch{
			SourceID:    src.ID,
			SourceRef:   item.ref,
			SourceState: domain.AgentSourceStateActive,
			SourceMeta:  item.metaJSON,
			Description: item.meta.Description,
			URL:         item.url,
			ClearAuth:   true,
		})
		if linkErr != nil {
			if errors.Is(linkErr, agents.ErrSourceConflict) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s 已属于其他关联，跳过", item.ref))
				continue
			}
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", item.ref, linkErr))
			if sourceErr == nil {
				sourceErr = linkErr
			}
			continue
		}
		res.Adopted++
		if changed {
			res.Updated++
		}
		refreshIDs[updated.ID] = struct{}{}
	}

	// Upstream deletions keep the row and its history; only the state changes.
	for _, agent := range hubAgents {
		if agent.SourceID != src.ID || agent.SourceRef == "" {
			continue
		}
		if _, ok := discoveredRefs[agent.SourceRef]; ok {
			continue
		}
		changed, missErr := s.agents.MarkSourceMissing(ctx, actor, agent.ID,
			"kagent 源端已不存在（保留会话与访问控制）")
		if missErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", agent.SourceRef, missErr))
			if sourceErr == nil {
				sourceErr = missErr
			}
			continue
		}
		if changed {
			res.Missing++
		}
	}

	refreshed, cardErrors := s.refreshCards(ctx, refreshIDs, &res)
	res.Refreshed = refreshed

	status := domain.AgentSourceStatusOK
	detail := ""
	if sourceErr != nil {
		status = domain.AgentSourceStatusError
		detail = truncate(sourceErr.Error(), 500)
	}
	s.finishSource(ctx, src, status, detail, now, cardErrors)
	if auditAlways || res.changed() || sourceErr != nil {
		outcome := domain.AuditOutcomeSuccess
		reason := ""
		if sourceErr != nil {
			outcome = domain.AuditOutcomeFailure
			reason = detail
		}
		s.record(actor, audit.ActionAgentSourceSync, src.ID, outcome, reason, map[string]any{
			"cluster_id":   src.ClusterID,
			"scanned":      res.Scanned,
			"created":      res.Created,
			"adopted":      res.Adopted,
			"updated":      res.Updated,
			"missing":      res.Missing,
			"refreshed":    res.Refreshed,
			"url_changed":  res.URLChanged,
			"auth_cleared": res.AuthCleared,
			"warnings":     len(res.Warnings),
			"errors":       len(res.Errors),
		})
	}
	if sourceErr != nil {
		return res, sourceErr
	}
	return res, nil
}

// refreshCards refreshes at most four cards concurrently. Failures are
// per-agent diagnostics and never abort the sync.
func (s *Service) refreshCards(ctx context.Context, ids map[string]struct{}, res *SyncResult) (refreshed, cardErrors int) {
	if len(ids) == 0 {
		return 0, 0
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(agentID string) {
			defer wg.Done()
			defer func() { <-sem }()
			cardCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			if _, err := s.agents.RefreshCard(cardCtx, agentID); err != nil {
				mu.Lock()
				res.Errors = append(res.Errors, fmt.Sprintf("刷新卡片 %s: %v", agentID, err))
				cardErrors++
				mu.Unlock()
				return
			}
			mu.Lock()
			refreshed++
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return refreshed, cardErrors
}

func (s *Service) markSource(ctx context.Context, src domain.AgentSource, cause error, now time.Time) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := db.UpdateAgentSourceSyncState(writeCtx, s.db, src.ID,
		domain.AgentSourceStatusError, truncate(cause.Error(), 500), now, now); err != nil {
		s.log.Warn("record kagent source error failed", "source", src.ID, "err", err)
	}
	s.log.Warn("kagent source sync failed", "source", src.ID, "err", cause)
}

func (s *Service) finishSource(ctx context.Context, src domain.AgentSource, status, detail string, now time.Time, cardErrors int) {
	if cardErrors > 0 && status == domain.AgentSourceStatusOK {
		detail = fmt.Sprintf("%d 个 Agent 的卡片或元数据未完全刷新", cardErrors)
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := db.UpdateAgentSourceSyncState(writeCtx, s.db, src.ID, status, detail, now, now); err != nil {
		s.log.Warn("record kagent source status failed", "source", src.ID, "err", err)
	}
}

// agentSuffix extracts "<ns>/<name>" from a kagent-style A2A URL.
func agentSuffix(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	index := strings.LastIndex(path, "/agents/")
	if index < 0 {
		return ""
	}
	rest := strings.TrimPrefix(path[index+len("/agents/"):], "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

func staleCard(last *time.Time, now time.Time) bool {
	if last == nil || last.IsZero() {
		return true
	}
	return now.Sub(*last) > 15*time.Minute
}

// adoptableURL guards the URL-suffix adoption fallback. A candidate is adopted
// only when it points at the same host as the source, or uses a Kubernetes
// service DNS name (.svc[.cluster.local]) — the shape of the seed rows behind
// the gateway. A public ingress URL is not silently re-pointed at another
// cluster's controller.
func adoptableURL(candidate, source string) bool {
	cu, err := url.Parse(strings.TrimSpace(candidate))
	if err != nil || cu.Host == "" {
		return false
	}
	su, err := url.Parse(strings.TrimSpace(source))
	if err != nil || su.Host == "" {
		return false
	}
	if strings.EqualFold(cu.Host, su.Host) {
		return true
	}
	host := strings.ToLower(cu.Hostname())
	return strings.Contains(host, ".svc.") || strings.HasSuffix(host, ".svc")
}

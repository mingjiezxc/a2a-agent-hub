package wiring

import (
	"context"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// AgentCatalog adapts *agents.Service to the value-returning narrow interfaces
// used by the Lark bot and the MCP gateway.
type AgentCatalog struct {
	Agents *agents.Service
}

func (c AgentCatalog) Get(ctx context.Context, id string) (domain.Agent, error) {
	a, err := c.Agents.Get(ctx, id)
	if err != nil {
		return domain.Agent{}, err
	}
	return *a, nil
}

func (c AgentCatalog) List(ctx context.Context) ([]domain.Agent, error) {
	return c.Agents.List(ctx)
}

func (c AgentCatalog) DefaultAgent(ctx context.Context) (domain.Agent, error) {
	a, err := c.Agents.DefaultAgent(ctx)
	if err != nil {
		return domain.Agent{}, err
	}
	return *a, nil
}

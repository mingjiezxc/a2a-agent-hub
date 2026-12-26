import { AlertTriangle, Boxes, Cpu, GitBranch, Server, Sparkles, Workflow } from 'lucide-react'
import type { AgentDetail } from '../../lib/schemas'
import { Badge } from '../ui/Badge'
import { KeyValue, SectionHeader, TableWrap } from '../ui/Surface'

type KagentMeta = NonNullable<AgentDetail['kagent']>

/** Admin-only kagent snapshot panel shown on the agent detail page. */
export function KagentPanel({ meta }: { meta: KagentMeta }) {
  return (
    <div className="space-y-4">
      <section className="surface-card p-4">
        <SectionHeader
          title="运行时"
          description="来自 Agent 的 status 与 Harness 配置。"
          icon={Cpu}
        />
        <div className="mt-3 grid gap-3 sm:grid-cols-2">
          <KeyValue label="Kagent Agent">
            <span className="font-mono text-xs">{`${meta.namespace}/${meta.name}`}</span>
          </KeyValue>
          <KeyValue label="模板">
            <span className="text-xs">{meta.inline_template ? '内联模板' : meta.template || '—'}</span>
          </KeyValue>
          <KeyValue label="Harness">
            <span className="text-xs">{meta.harness || '—'}</span>
          </KeyValue>
          <KeyValue label="就绪">
            {meta.ready ? (
              <Badge variant="success">Ready</Badge>
            ) : (
              <Badge variant="warning">未就绪</Badge>
            )}
          </KeyValue>
          <KeyValue label="期望 revision">
            <span className="block break-all font-mono text-xs text-muted">
              {meta.desired_revision || '—'}
            </span>
          </KeyValue>
          <KeyValue label="成功 revision">
            <span className="block break-all font-mono text-xs text-muted">
              {meta.latest_successful_revision || '—'}
            </span>
          </KeyValue>
        </div>
        {meta.workload_image ? (
          <div className="mt-3 border-t border-line pt-3">
            <KeyValue label="Workload image">
              <span className="block break-all font-mono text-xs text-muted">{meta.workload_image}</span>
            </KeyValue>
          </div>
        ) : null}
        {meta.conditions.length ? (
          <div className="mt-3 border-t border-line pt-3">
            <p className="mb-2 text-xs font-medium text-ink">Status 条件</p>
            <TableWrap label="Kagent 状态条件">
              <table className="table-shell">
                <thead>
                  <tr>
                    <th scope="col">类型</th>
                    <th scope="col">状态</th>
                    <th scope="col">原因</th>
                    <th scope="col">说明</th>
                  </tr>
                </thead>
                <tbody>
                  {meta.conditions.map((condition) => (
                    <tr key={condition.type}>
                      <td className="text-xs">{condition.type}</td>
                      <td>
                        <Badge variant={condition.status === 'True' ? 'success' : 'warning'}>
                          {condition.status}
                        </Badge>
                      </td>
                      <td className="text-xs text-muted">{condition.reason || '—'}</td>
                      <td className="max-w-80 text-xs text-muted">
                        <span className="line-clamp-2" title={condition.message}>
                          {condition.message || '—'}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </TableWrap>
          </div>
        ) : null}
        {meta.warnings.length ? (
          <div className="mt-3 rounded-lg border border-warning/40 bg-warning-soft/40 p-3">
            <p className="flex items-center gap-1.5 text-xs font-medium text-warning">
              <AlertTriangle aria-hidden className="h-3.5 w-3.5" />
              Controller 警告
            </p>
            <ul className="mt-1.5 space-y-1">
              {meta.warnings.map((warning) => (
                <li key={warning} className="text-xs leading-5 text-muted">
                  {warning}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
      </section>

      <div className="grid gap-4 lg:grid-cols-2">
        <section className="surface-card p-4">
          <SectionHeader title="模型" description="模板引用的 ModelConfig。" icon={Cpu} />
          {meta.model ? (
            <div className="mt-3 space-y-2">
              <KeyValue label="ModelConfig">
                <span className="font-mono text-xs">{meta.model.config || '—'}</span>
              </KeyValue>
              <KeyValue label="Provider">
                <span className="text-xs">{meta.model.provider || '—'}</span>
              </KeyValue>
              <KeyValue label="模型">
                <span className="text-xs">{meta.model.model || '—'}</span>
              </KeyValue>
            </div>
          ) : (
            <p className="mt-3 text-xs text-subtle">模板未声明 modelConfig。</p>
          )}
        </section>

        <section className="surface-card p-4">
          <SectionHeader title="技能" description="模板声明的 OCI/Git 技能包。" icon={Sparkles} />
          {meta.skills.length ? (
            <ul className="mt-3 space-y-2">
              {meta.skills.map((skill) => (
                <li key={`${skill.name}-${skill.source}`} className="rounded-lg border border-line p-2.5">
                  <p className="text-sm font-medium text-ink">{skill.name || '未命名技能'}</p>
                  {skill.source ? (
                    <p className="mt-0.5 break-all font-mono text-xs text-subtle">{skill.source}</p>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : (
            <p className="mt-3 text-xs text-subtle">模板未声明技能。</p>
          )}
        </section>
      </div>

      <section className="surface-card p-4">
        <SectionHeader
          title="MCP 工具"
          description="模板绑定的 RemoteMCPServer 与工具选择（不影响 Hub 自己的 MCP 网关）。"
          icon={Server}
        />
        {meta.tools.length ? (
          <div className="mt-3 space-y-3">
            {meta.tools.map((server) => (
              <div key={`${server.namespace}-${server.server}`} className="rounded-lg border border-line p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="font-mono text-sm text-ink">{server.server}</p>
                  {server.accepted ? (
                    <Badge variant="success">Accepted</Badge>
                  ) : (
                    <Badge variant="warning">未接受</Badge>
                  )}
                  {server.require_approval ? <Badge variant="warning">需审批</Badge> : null}
                  <span className="text-xs text-subtle">
                    已发现 {server.discovered_count} 个工具
                  </span>
                </div>
                {server.url ? (
                  <p className="mt-1 break-all font-mono text-xs text-subtle">
                    {server.protocol ? `${server.protocol} · ` : ''}
                    {server.url}
                  </p>
                ) : null}
                {server.tools.length ? (
                  <div className="mt-2 flex flex-wrap gap-1">
                    {server.tools.map((tool) => (
                      <Badge key={tool} variant="outline">
                        {tool}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <p className="mt-2 text-xs text-subtle">模板未限制工具（暴露该 server 的全部工具）。</p>
                )}
              </div>
            ))}
          </div>
        ) : (
          <p className="mt-3 text-xs text-subtle">模板未绑定 MCP 工具。</p>
        )}
      </section>

      {meta.sub_agents.length ? (
        <section className="surface-card p-4">
          <SectionHeader title="子 Agent" description="模板中的 subAgent 工具绑定。" icon={Workflow} />
          <ul className="mt-3 space-y-2">
            {meta.sub_agents.map((sub) => (
              <li key={sub.name} className="rounded-lg border border-line p-2.5">
                <p className="text-sm font-medium text-ink">{sub.name}</p>
                {sub.description ? (
                  <p className="mt-0.5 text-xs leading-5 text-muted">{sub.description}</p>
                ) : null}
                {sub.template ? (
                  <p className="mt-1 flex items-center gap-1 font-mono text-xs text-subtle">
                    <GitBranch aria-hidden className="h-3 w-3" />
                    {sub.template}
                  </p>
                ) : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      <p className="flex items-center gap-1.5 text-xs text-subtle">
        <Boxes aria-hidden className="h-3.5 w-3.5" />
        快照由 Kube Admin 的 Kagent 关联同步写入；systemPrompt、环境变量与 Secret 引用不会离开 kagent 集群。
      </p>
    </div>
  )
}

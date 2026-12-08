import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { AuditFilterBar } from './AuditFilterBar'
import { EMPTY_AUDIT_FILTERS, type AuditFilterValues } from '../../lib/audit'

function Harness() {
  const [filters, setFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS)
  return (
    <div>
      <AuditFilterBar
        value={filters}
        onApply={(values) => setFilters(values)}
        onReset={() => setFilters(EMPTY_AUDIT_FILTERS)}
      />
      <output data-testid="applied-filters">{JSON.stringify(filters)}</output>
    </div>
  )
}

describe('AuditFilterBar', () => {
  it('keeps draft state and applies all filters together', () => {
    render(<Harness />)

    fireEvent.change(screen.getByLabelText('动作'), {
      target: { value: 'agent.create' },
    })
    fireEvent.change(screen.getByLabelText('结果'), {
      target: { value: 'failure' },
    })
    fireEvent.change(screen.getByLabelText('操作者'), {
      target: { value: ' 张三 ' },
    })
    fireEvent.change(screen.getByLabelText('开始日期'), {
      target: { value: '2026-12-01' },
    })
    fireEvent.change(screen.getByLabelText('结束日期'), {
      target: { value: '2026-12-02' },
    })

    expect(screen.getByTestId('applied-filters')).toHaveTextContent(
      JSON.stringify(EMPTY_AUDIT_FILTERS),
    )

    fireEvent.click(screen.getByRole('button', { name: /查询/ }))

    expect(screen.getByTestId('applied-filters')).toHaveTextContent(
      JSON.stringify({
        action: 'agent.create',
        outcome: 'failure',
        actor: ' 张三 ',
        from: '2026-12-01',
        to: '2026-12-02',
      }),
    )
    expect(screen.getByText('已应用筛选条件')).toBeInTheDocument()
  })

  it('resets back to the empty filter state', () => {
    render(<Harness />)

    fireEvent.change(screen.getByLabelText('结果'), { target: { value: 'failure' } })
    fireEvent.click(screen.getByRole('button', { name: /查询/ }))
    expect(screen.getByTestId('applied-filters')).toHaveTextContent('"outcome":"failure"')

    fireEvent.click(screen.getByRole('button', { name: /重置/ }))
    expect(screen.getByTestId('applied-filters')).toHaveTextContent(
      JSON.stringify(EMPTY_AUDIT_FILTERS),
    )
    expect(screen.getByText('当前显示全部审计事件')).toBeInTheDocument()
    expect(screen.getByLabelText('结果')).toHaveValue('all')
  })
})

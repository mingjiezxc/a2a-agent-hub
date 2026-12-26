import { useState } from 'react'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { Combobox, type ComboboxOption } from './Combobox'

function Harness({
  options,
  initial = '',
  loading = false,
  onSelect,
  onCommit,
}: {
  options: ComboboxOption[]
  initial?: string
  loading?: boolean
  onSelect?: (value: string) => void
  onCommit?: (value: string) => void
}) {
  const [value, setValue] = useState(initial)
  return (
    <div>
      <Combobox
        aria-label="ConfigMap 名称"
        value={value}
        onChange={setValue}
        options={options}
        loading={loading}
        onSelect={onSelect}
        onCommit={onCommit}
      />
    </div>
  )
}

describe('Combobox', () => {
  it('shows candidates on focus, filters as the user types, and keeps free text', async () => {
    const user = userEvent.setup()
    render(<Harness options={[{ value: 'alpha' }, { value: 'beta' }, { value: 'gamma' }]} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    expect(screen.getAllByRole('option').map((option) => option.textContent)).toEqual([
      'alpha',
      'beta',
      'gamma',
    ])
    expect(input.getAttribute('aria-expanded')).toBe('true')
    expect(input.getAttribute('aria-controls')).toBe(screen.getByRole('listbox').getAttribute('id'))
    expect(input.getAttribute('aria-activedescendant')).toBeNull()
    await user.keyboard('{ArrowDown}')
    expect(input.getAttribute('aria-activedescendant')).toContain('option-0')

    await user.type(input, 'be')
    expect(input).toHaveValue('be')
    expect(screen.getAllByRole('option').map((option) => option.textContent)).toEqual(['beta'])

    await user.clear(input)
    await user.type(input, 'custom-name')
    expect(input).toHaveValue('custom-name')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(screen.getByRole('status')).toHaveTextContent('没有匹配项，可直接输入')
  })

  it('supports arrow navigation, selection, and Escape without touching the value', async () => {
    const user = userEvent.setup()
    const onSelect = vi.fn()
    render(<Harness options={[{ value: 'alpha' }, { value: 'beta' }]} onSelect={onSelect} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.keyboard('{ArrowDown}{ArrowDown}{Enter}')
    expect(input).toHaveValue('beta')
    expect(onSelect).toHaveBeenCalledWith('beta')
    expect(screen.queryByRole('listbox')).toBeNull()

    await user.click(input)
    expect(screen.getByRole('listbox')).toBeDefined()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(input).toHaveValue('beta')
  })

  it('closes candidates on Tab while preserving the typed value', async () => {
    const user = userEvent.setup()
    render(<Harness options={[{ value: 'alpha' }]} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.type(input, 'custom')
    await user.tab()
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(input).toHaveValue('custom')
  })

  it('shows loading and empty states without blocking input', async () => {
    const user = userEvent.setup()
    const { rerender } = render(<Harness options={[]} loading />)
    const first = screen.getByRole('combobox', { name: 'ConfigMap 名称' })
    await user.click(first)
    expect(screen.getByRole('status')).toHaveTextContent('正在加载候选…')
    await user.type(first, 'manual')
    expect(first).toHaveValue('manual')

    rerender(<Harness options={[]} />)
    const second = screen.getByRole('combobox', { name: 'ConfigMap 名称' })
    await user.click(second)
    expect(screen.getByRole('status')).toHaveTextContent('没有候选，可直接输入')
  })

  it('commits a custom value on Enter when no candidate matches', async () => {
    const user = userEvent.setup()
    const onCommit = vi.fn()
    render(<Harness options={[{ value: 'alpha' }]} onCommit={onCommit} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.type(input, 'manual-key{Enter}')
    expect(onCommit).toHaveBeenCalledWith('manual-key')
    expect(input).toHaveValue('manual-key')
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('commits typed text on Enter instead of selecting a partial match', async () => {
    const user = userEvent.setup()
    const onCommit = vi.fn()
    render(<Harness options={[{ value: 'my-new-2' }]} onCommit={onCommit} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.type(input, 'my-new{Enter}')
    expect(onCommit).toHaveBeenCalledWith('my-new')
    expect(input).toHaveValue('my-new')
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('ignores Enter and Escape while an IME composition is active', async () => {
    const user = userEvent.setup()
    const onCommit = vi.fn()
    render(<Harness options={[{ value: 'alpha' }]} onCommit={onCommit} />)
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.type(input, 'al')
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    expect(onCommit).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeDefined()
    // Safari can deliver the confirming Enter with keyCode 229 and isComposing false.
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })
    expect(onCommit).not.toHaveBeenCalled()
    expect(screen.getByRole('listbox')).toBeDefined()
    fireEvent.keyDown(input, { key: 'Escape', isComposing: true })
    expect(screen.getByRole('listbox')).toBeDefined()
  })

  it('does not treat pointer hover as a keyboard selection for Enter', async () => {
    const user = userEvent.setup()
    const onSelect = vi.fn()
    const onCommit = vi.fn()
    render(
      <Harness
        options={[{ value: 'alpha' }, { value: 'beta' }]}
        onSelect={onSelect}
        onCommit={onCommit}
      />,
    )
    const input = screen.getByRole('combobox', { name: 'ConfigMap 名称' })

    await user.click(input)
    await user.type(input, 'al')
    fireEvent.mouseEnter(await screen.findByRole('option', { name: 'alpha' }))
    await user.keyboard('{Enter}')
    expect(onCommit).toHaveBeenCalledWith('al')
    expect(onSelect).not.toHaveBeenCalled()
    expect(input).toHaveValue('al')
  })
})

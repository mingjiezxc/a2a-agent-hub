import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import App from './App'

describe('App shell', () => {
  it('renders the console title', () => {
    render(<App />)
    expect(screen.getByRole('heading', { name: '管理你的 A2A Agent' })).toBeInTheDocument()
  })
})

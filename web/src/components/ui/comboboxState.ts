let openComboboxes = 0

/** Register an open combobox so modal Escape handling can yield to it. */
export function registerOpenCombobox() {
  openComboboxes += 1
  return () => {
    openComboboxes = Math.max(0, openComboboxes - 1)
  }
}

export function hasOpenCombobox() {
  return openComboboxes > 0
}

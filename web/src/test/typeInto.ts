import { fireEvent } from '@testing-library/react'

export function typeInto(element: HTMLInputElement, text: string): string {
  element.focus()
  let typed = ''
  for (const char of text) {
    typed += char
    fireEvent.change(element, { target: { value: typed } })
  }
  return typed
}

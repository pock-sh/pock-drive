import { describe, expect, it } from 'vitest'
import { slugExample } from './LinkEditDialog'

describe('the address example', () => {
  it('is the item’s own name as an address', () => {
    expect(slugExample('Avengers Tower')).toBe('avengers-tower')
    expect(slugExample('Avengers Tower – structural.pdf')).toBe('avengers-tower-structural')
    expect(slugExample('Café Mjölnir')).toBe('cafe-mjolnir')
  })

  it('is a generic one when the name gives no usable address, and never a token’s length', () => {
    expect(slugExample(undefined)).toBe('project-name')
    expect(slugExample('文档')).toBe('project-name')
    expect(slugExample('x'.repeat(40)).length).toBeLessThan(32)
  })
})

import { describe, expect, it } from 'vitest'
import { describeEvent, EVENT_TYPES } from './format'
import { filterForTag, filterGroup, filterValueText, filtersFromParams, formatTag, goTrim, groupByNamespace, isTagError, parseFilter, parseTag, rangeFilter, rangeOf, tagHref, withFilters } from './tags'

describe('parseTag', () => {
  it('lower-cases and trims a label', () => {
    expect(parseTag('  Model.Category.Chair ')).toEqual({ name: 'model.category.chair' })
    expect(parseTag('a_b-1.x9')).toEqual({ name: 'a_b-1.x9' })
  })

  it('splits on the first colon only, keeping the value as typed', () => {
    expect(parseTag('Maker: Herman Miller ')).toEqual({ name: 'maker', value: 'Herman Miller' })
    expect(parseTag('ref:a:b')).toEqual({ name: 'ref', value: 'a:b' })
    expect(parseTag('model.size:1.5')).toEqual({ name: 'model.size', value: '1.5' })
  })

  it('refuses what the server refuses', () => {
    const bad = ['', '   ', '.a', 'a.', 'a..b', '-a', '_a', 'a b', 'a/b', 'é', 'a:', 'a:   ', 'a:x\u0007y', ':v']
    for (const s of bad) expect(isTagError(parseTag(s)), s).toBe(true)
    expect(isTagError(parseTag('a.b.c.d.e.f.g.h'))).toBe(false)
    expect(isTagError(parseTag('a.b.c.d.e.f.g.h.i'))).toBe(true)
    expect(isTagError(parseTag('a'.repeat(40)))).toBe(false)
    expect(isTagError(parseTag('a'.repeat(41)))).toBe(true)
    // 3 × 40 + 2 dots = 122 > 120
    expect(isTagError(parseTag(['a'.repeat(40), 'b'.repeat(40), 'c'.repeat(40)].join('.')))).toBe(true)
    expect(isTagError(parseTag(`a:${'v'.repeat(200)}`))).toBe(false)
    expect(isTagError(parseTag(`a:${'v'.repeat(201)}`))).toBe(true)
    // Characters, not UTF-16 units: 200 emoji is fine.
    expect(isTagError(parseTag(`a:${'😀'.repeat(200)}`))).toBe(false)
  })

  it('trims as Go’s strings.TrimSpace does, and keeps names ASCII', () => {
    expect(goTrim('\u0085\u00a0\u3000 a b\t\n\u2028')).toBe('a b')
    // U+FEFF isn't white space to Go: it stays, so the name is refused rather than silently cleaned.
    expect(goTrim('\ufeffa')).toBe('\ufeffa')
    expect(isTagError(parseTag('\ufeffa'))).toBe(true)
    expect(parseTag('\u0085status\u0085:\u0085 draft \u0085')).toEqual({ name: 'status', value: 'draft' })
    expect(parseTag('a:\ufeffx')).toEqual({ name: 'a', value: '\ufeffx' })
    // `İ`.toLowerCase() is "i̇" in JS: refused plainly, before lower-casing.
    expect(parseTag('İstanbul')).toEqual({ error: 'tag name segments use a-z, 0-9, _ and - and start with a letter or digit' })
    expect(isTagError(parseTag('\u212a'))).toBe(true) // Kelvin sign
    expect(parseTag('MODEL.Size')).toEqual({ name: 'model.size' })
  })

  it('says why in words', () => {
    expect(parseTag('a b')).toEqual({ error: 'tag name segments use a-z, 0-9, _ and - and start with a letter or digit' })
    expect(parseTag('a:')).toEqual({ error: 'tag value is empty' })
  })
})

describe('formatTag', () => {
  it('formats the canonical string', () => {
    expect(formatTag({ name: 'model.category.chair' })).toBe('model.category.chair')
    expect(formatTag({ name: 'maker', value: 'Herman Miller' })).toBe('maker:Herman Miller')
  })
})

describe('groupByNamespace', () => {
  it('groups by the first segment, namespaces A–Z, plain one-word labels last', () => {
    const tags = [{ name: 'model.size' }, { name: 'status' }, { name: 'asset.kind' }, { name: 'model.category.chair' }, { name: 'urgent' }]
    expect(groupByNamespace(tags)).toEqual([
      ['asset', [{ name: 'asset.kind' }]],
      ['model', [{ name: 'model.size' }, { name: 'model.category.chair' }]],
      ['', [{ name: 'status' }, { name: 'urgent' }]],
    ])
    expect(groupByNamespace([])).toEqual([])
  })

  it('gives a one-word property its own namespace, and puts own tags before inherited ones', () => {
    const tags = [
      { name: 'model.maker', value: 'Vitra', inherited_from: { id: 'p' } },
      { name: 'status', value: 'review' },
      { name: 'model.size', value: '2' },
    ]
    expect(groupByNamespace(tags)).toEqual([
      ['model', [{ name: 'model.size', value: '2' }, { name: 'model.maker', value: 'Vitra', inherited_from: { id: 'p' } }]],
      ['status', [{ name: 'status', value: 'review' }]],
    ])
  })
})

describe('filters in the URL', () => {
  it('round-trips values with &, =, spaces and colons', () => {
    const f = 'ref:a&b=c d:e'
    const p = withFilters(new URLSearchParams('view=grid'), ['model.category.chair', f])
    const back = new URLSearchParams(p.toString())
    expect(filtersFromParams(back)).toEqual(['model.category.chair', f])
    expect(back.get('view')).toBe('grid')
    // Taking one off leaves the other exactly as it was, and the other params.
    const off = withFilters(back, [f])
    expect(filtersFromParams(off)).toEqual([f])
    expect(off.get('view')).toBe('grid')
    // The input is left alone.
    expect(filtersFromParams(back)).toHaveLength(2)
  })

  it('filters for exactly a tag, escaping values the filter syntax would read as patterns', () => {
    expect(filterForTag('model.category.chair')).toBe('model.category.chair')
    expect(filterForTag('maker:Herman Miller')).toBe('maker:Herman Miller')
    expect(filterForTag('ref:a:b')).toBe('ref:a:b')
    expect(filterForTag('size:1.5')).toBe('size:1.5')
    expect(filterForTag('spec:>5')).toBe('spec:=>5')
    expect(filterForTag('spec:<=5')).toBe('spec:=<=5')
    expect(filterForTag('spec:=x')).toBe('spec:==x')
    expect(filterForTag('glob:*')).toBe('glob:=*')
    expect(filterForTag('glob:*x')).toBe('glob:*x')
    expect(filterForTag('span:1..2')).toBe('span:=1..2')
    expect(filterForTag('span:-1.5..x')).toBe('span:=-1.5..x')
    expect(filterForTag('ver:v1..2')).toBe('ver:v1..2')
    expect(tagHref('spec:>5')).toBe(`/?${new URLSearchParams([['tag', 'spec:=>5']])}`)
  })

  it('links a tag to the drive filtered by it, at the root or in a folder', () => {
    expect(tagHref('model.category.chair')).toBe('/?tag=model.category.chair')
    const href = tagHref('maker:Herman & Miller', 'f1')
    expect(href.startsWith('/f/f1?')).toBe(true)
    expect(filtersFromParams(new URLSearchParams(href.split('?')[1]))).toEqual(['maker:Herman & Miller'])
  })
})

describe('tag activity', () => {
  it('describes tagging and the admin clean-ups', () => {
    expect(describeEvent({ type: 'node.tagged', data: { tags: ['model.category.chair'] }, node_name: 'Chair.glb' }, { withNode: true })).toBe(
      'tagged Chair.glb “model.category.chair”',
    )
    expect(describeEvent({ type: 'node.tagged', data: { tags: ['a', 'b', 'c', 'd', 'e'] }, node_name: 'X' })).toBe('tagged this “a”, “b”, “c” and 2 more')
    expect(describeEvent({ type: 'node.untagged', data: { tags: ['status:draft'] }, node_name: 'Plan.pdf' }, { withNode: true })).toBe(
      'removed “status:draft” from Plan.pdf',
    )
    expect(describeEvent({ type: 'tags.renamed', data: { from: 'model.maker', to: 'model.constructor', changed: 12 }, node_name: null })).toBe(
      'renamed tag “model.maker” to “model.constructor” (12 items)',
    )
    expect(describeEvent({ type: 'tags.deleted', data: { name: 'status', value: 'draft', changed: 1 }, node_name: null })).toBe('deleted tag “status:draft” (1 item)')
    expect(describeEvent({ type: 'tags.deleted', data: { name: 'old', value: null, changed: 3 }, node_name: null })).toBe('deleted tag “old” (3 items)')
    expect(describeEvent({ type: 'tag_rule.changed', data: { prefix: 'model', deleted: false }, node_name: null })).toBe('set the tag rule for “model”')
    expect(describeEvent({ type: 'tag_rule.changed', data: { prefix: 'model', deleted: true }, node_name: null })).toBe('removed the tag rule for “model”')
    for (const t of ['node.tagged', 'node.untagged', 'tags.renamed', 'tags.deleted', 'tag_rule.changed']) expect(EVENT_TYPES).toContain(t)
  })
})

describe('filters read as the server reads them', () => {
  it('parses each form, with `=` escaping and the first colon splitting', () => {
    expect(parseFilter('model.category.furniture')).toEqual({ neg: false, name: 'model.category.furniture', op: 'under' })
    expect(parseFilter('-Status:Draft')).toEqual({ neg: true, name: 'status', op: 'eq', value: 'Draft' })
    expect(parseFilter('ref:a:b')).toEqual({ neg: false, name: 'ref', op: 'eq', value: 'a:b' })
    expect(parseFilter('spec:=>5')).toEqual({ neg: false, name: 'spec', op: 'eq', value: '>5' })
    expect(parseFilter('maker:*')).toEqual({ neg: false, name: 'maker', op: 'any' })
    expect(parseFilter('w:>=10')).toEqual({ neg: false, name: 'w', op: 'ge', a: 10 })
    expect(parseFilter('w:20..10')).toEqual({ neg: false, name: 'w', op: 'range', a: 10, b: 20 })
    expect(parseFilter('v:v1..2')).toEqual({ neg: false, name: 'v', op: 'eq', value: 'v1..2' })
    expect(parseFilter('w:1..x')).toBeNull()
    expect(parseFilter('w:>x')).toBeNull()
    expect(parseFilter('Bad Name')).toBeNull()
  })

  it('groups a label by its parent and a property by its name', () => {
    expect(filterGroup(parseFilter('model.category.furniture')!)).toBe('model.category')
    expect(filterGroup(parseFilter('project')!)).toBe('project')
    expect(filterGroup(parseFilter('-model.constructor:vitra')!)).toBe('model.constructor')
  })

  it('makes a range, or one bound, and reads it back', () => {
    expect(rangeFilter('w', 10, 20)).toBe('w:10..20')
    expect(rangeFilter('w', 20, 10)).toBe('w:10..20')
    expect(rangeFilter('w', 10, null)).toBe('w:>=10')
    expect(rangeFilter('w', null, 20)).toBe('w:<=20')
    expect(rangeFilter('w', null, null)).toBeNull()
    expect(rangeOf(parseFilter('w:>=1.5')!)).toEqual({ min: 1.5, max: null })
    expect(filterValueText(parseFilter('w:10..20')!)).toBe('10–20')
    expect(filterValueText(parseFilter('model.category.chair')!)).toBe('chair')
  })

  it('replaces every filter in the URL and keeps the rest', () => {
    const p = withFilters(new URLSearchParams('q=x&tag=a&sel=1&tag=b'), ['c', 'maker:Herman & Miller'])
    expect(p.get('q')).toBe('x')
    expect(p.get('sel')).toBe('1')
    expect(p.getAll('tag')).toEqual(['c', 'maker:Herman & Miller'])
  })
})

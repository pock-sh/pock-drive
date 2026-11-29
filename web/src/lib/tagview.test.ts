import { afterEach, describe, expect, it } from 'vitest'
import type { DriveNode, Tag } from '../api/types'
import { NO_NUMERIC, groupByTag, isSingle, numericColumns, patchTags, planMove, propertyNames, readColumns, sortByTag, valuesOf, writeColumns } from './tagview'

const t = (name: string, value?: string, from?: { name?: string }): Tag => ({
  tag: value === undefined ? name : `${name}:${value}`,
  name,
  value,
  num: value !== undefined && value.trim() && Number.isFinite(Number(value)) ? Number(value) : undefined,
  source: 'person',
  at: '',
  inherited_from: from,
})
const n = (id: string, tags: Tag[]) => ({ id, name: id, tags }) as unknown as DriveNode

describe('tag view helpers', () => {
  afterEach(() => localStorage.clear())

  it('sorts numbers numerically before text, and keeps nodes without the property last both ways', () => {
    const list = [n('none', []), n('ten', [t('w', '10')]), n('two', [t('w', '2')]), n('txt', [t('w', 'wide')])]
    expect(sortByTag(list, 'w', 'asc').map((x) => x.id)).toEqual(['two', 'ten', 'txt', 'none'])
    expect(sortByTag(list, 'w', 'desc').map((x) => x.id)).toEqual(['txt', 'ten', 'two', 'none'])
  })

  it('groups by value, case-insensitively, a multi-value node under each, with extra empty values and “No value” last', () => {
    const list = [n('a', [t('s', 'Draft')]), n('b', [t('s', 'draft')]), n('c', [t('s', 'done'), t('s', 'zz')]), n('d', [t('label')])]
    const groups = groupByTag(list, 's', ['review', 'DONE'])
    expect(groups.map((g) => [g.value, g.nodes.map((x) => x.id)])).toEqual([
      ['done', ['c']],
      ['Draft', ['a', 'b']],
      ['review', []],
      ['zz', ['c']],
      [null, ['d']],
    ])
  })

  it('plans a board move by what the node holds and the rule', () => {
    const many = n('m', [t('s', 'A'), t('s', 'B')])
    // Several own values: only the moved one changes.
    expect(planMove(many, 's', 'a', 'C', false)).toEqual({ body: { remove: ['s:A'], add: ['s:C'] } })
    // Onto a value it already has: the moved copy just comes off.
    expect(planMove(many, 's', 'a', 'b', false)).toEqual({ body: { remove: ['s:A'] } })
    // A single-valued rule always sets.
    expect(planMove(many, 's', 'a', 'C', true)).toEqual({ body: { set: ['s:C'] } })
    // One own value sets; "No value" removes it; the same column does nothing.
    const one = n('o', [t('s', 'A')])
    expect(planMove(one, 's', 'a', 'C', false)).toEqual({ body: { set: ['s:C'] } })
    expect(planMove(one, 's', 'a', null, false)).toEqual({ body: { remove: ['s:A'] } })
    expect(planMove(one, 's', 'a', 'A', false)).toBeNull()
    // Inherited: set an own value; "No value" is refused, naming the folder.
    const inh = n('i', [t('s', 'A', { name: 'P' })])
    expect(planMove(inh, 's', 'a', 'C', false)).toEqual({ body: { set: ['s:C'] } })
    expect(planMove(inh, 's', 'a', null, false)).toEqual({ inheritedFrom: { name: 'P' } })
    // From "No value" onto a value adds it by setting.
    expect(planMove(n('z', []), 's', '', 'C', false)).toEqual({ body: { set: ['s:C'] } })
  })

  it('finds the governing rule by longest prefix', () => {
    const rule = (prefix: string, single: boolean) => ({ prefix, single, write: 'anyone', service_id: null, description: '' }) as never
    const rules = [rule('status', true), rule('model', false), rule('model.kind', true)]
    expect(isSingle(rules, 'status')).toBe(true)
    expect(isSingle(rules, 'model.width')).toBe(false)
    expect(isSingle(rules, 'model.kind')).toBe(true)
    expect(isSingle(rules, 'model.kinds')).toBe(false)
    expect(isSingle(rules, 'other')).toBe(false)
  })

  it('lists property names only (labels make no column)', () => {
    expect(propertyNames([n('a', [t('s', 'x'), t('label'), t('m.w', '3')])])).toEqual(['m.w', 's'])
  })

  it('sets an own value that replaces an inherited one, and removes own values', () => {
    const x = n('a', [t('s', 'draft', { name: 'P' }), t('other', '1')])
    const set = patchTags(x, 's', { set: ['s:done'] })
    expect(set.tags!.map((v) => [v.tag, !!v.inherited_from])).toEqual([
      ['s:done', false],
      ['other:1', false],
    ])
    expect(patchTags(set, 's', { remove: valuesOf(set, 's').map((v) => v.tag) }).tags!.map((v) => v.tag)).toEqual(['other:1'])
  })

  it('numeric columns: the same empty set whenever there are no tag columns, so memoised rows keep still', () => {
    const a = [n('a', [t('m.w', '3')])]
    const b = [n('b', [t('m.w', 'x')])]
    expect(numericColumns(a, [])).toBe(NO_NUMERIC)
    expect(numericColumns(b, [])).toBe(numericColumns(a, []))
    expect([...numericColumns(a, ['m.w'])]).toEqual(['m.w'])
    expect([...numericColumns(b, ['m.w'])]).toEqual([])
  })

  it('remembers columns per scope and survives bad storage', () => {
    writeColumns('f1', ['a', 'b'])
    expect(readColumns('f1')).toEqual(['a', 'b'])
    expect(readColumns('f2')).toEqual([])
    localStorage.setItem('drive.cols.f3', '{not json')
    expect(readColumns('f3')).toEqual([])
    writeColumns('f1', [])
    expect(localStorage.getItem('drive.cols.f1')).toBeNull()
  })
})

import { describe, expect, it } from 'vitest'
import type { Provider } from '../api/transforms'
import {
  allowedCount,
  allows,
  controlledSettings,
  exampleUnlisted,
  paramProblems,
  parseValues,
  placeholders,
  presetNames,
  serverParamProblems,
  settingChoices,
  syncParams,
} from './folderParams'
import { schemaFields } from './schemaForm'
import { operationsById } from './transformGraph'

const size = { setting: 'resize.max_px', min: 64, max: 2048, step: 64, presets: [256, 1024] }

describe('folder name parameters', () => {
  it('finds placeholders once each, in order', () => {
    expect(placeholders('preview-{size}')).toEqual(['size'])
    expect(placeholders('{fmt}-{size}-{fmt}')).toEqual(['fmt', 'size'])
    expect(placeholders('preview')).toEqual([])
  })

  it('keeps one entry per placeholder, bringing back what was removed while typing', () => {
    expect(syncParams('preview-{size}', {})).toEqual({ size: { setting: '' } })
    expect(syncParams('preview', { size })).toEqual({})
    expect(syncParams('p-{size}', {}, { size })).toEqual({ size })
  })

  it('counts and checks allowed values of a range and a list', () => {
    expect(allowedCount(size)).toBe(32)
    expect(allows(size, 640)).toBe(true)
    expect(allows(size, 650)).toBe(false)
    expect(allows(size, 4096)).toBe(false)
    expect(allowedCount({ setting: 'a.b', values: ['jpg', 'png'] })).toBe(2)
    expect(allows({ setting: 'a.b', values: ['jpg', 'png'] }, 'PNG')).toBe(true)
    expect(allowedCount({ setting: 'a.b', min: 5, max: 1 })).toBeNull()
  })

  it('lists the presets combined, and an unlisted name that opens by path', () => {
    expect(presetNames('preview-{size}', { size }).names).toEqual(['preview-256', 'preview-1024'])
    const two = { size, fmt: { setting: 'resize.format', values: ['jpg', 'png'], presets: ['jpg', 'png'] } }
    expect(presetNames('{fmt}-{size}', two).names).toEqual(['jpg-256', 'jpg-1024', 'png-256', 'png-1024'])
    expect(presetNames('preview-{size}', { size: { ...size, presets: undefined } }).names).toEqual([])
    const other = exampleUnlisted('preview-{size}', { size })!
    expect(other).toMatch(/^preview-\d+$/)
    expect(['preview-256', 'preview-1024']).not.toContain(other)
    expect(exampleUnlisted('p-{f}', { f: { setting: 'a.b', values: ['jpg'], presets: ['jpg'] } })).toBeNull()
  })

  it('parses typed values as the setting’s type', () => {
    const [intField] = schemaFields({ properties: { n: { type: 'integer' } } })
    expect(parseValues('256, 1024', intField)).toEqual({ values: [256, 1024] })
    expect(parseValues('256, big', intField)).toEqual({ error: '“big” isn’t a whole number.' })
    expect(parseValues('jpg,png', undefined)).toEqual({ values: ['jpg', 'png'] })
  })

  it('says what is wrong before asking the server', () => {
    const [field] = schemaFields({ properties: { max_px: { type: 'integer', minimum: 16, maximum: 8192 } } })
    expect(paramProblems({ setting: '' }, undefined)).toContain('Choose the setting it controls.')
    // Worded as the server words the same mistake, so the two show as one.
    expect(paramProblems({ ...size, max: 9000 }, field)).toContain('The maximum value is 8192.')
    expect(paramProblems({ ...size, min: 8 }, field)).toContain('The minimum value is 16.')
    expect(paramProblems({ ...size, presets: [250] }, field)).toContain('250 is not between 64 and 2048 in steps of 64')
    expect(paramProblems({ ...size, step: 1, presets: [4096] }, field)).toContain('4096 is not between 64 and 2048')
    expect(paramProblems({ ...size, presets: [256, 256] }, field)).toContain('256 is listed twice')
    expect(paramProblems({ setting: 'resize.max_px', values: [1, 2], presets: [3] }, undefined)).toContain('3 is not one of the values')
    expect(paramProblems({ ...size, min: 64256 }, field)).toContain('The lowest value (64256) is above the highest (2048)')
    expect(paramProblems({ setting: 'resize.max_px', max: 2048 }, field)).toContain('Enter the lowest value as a whole number')
    expect(paramProblems({ setting: 'resize.max_px', min: 64 }, field)).toContain('Enter the highest value as a whole number')
    expect(paramProblems({ ...size, step: 0 }, field)).toContain('The step must be a whole number above 0')
    expect(paramProblems(size, field)).toEqual([])
  })

  it('places the server’s problems on the parameter they name', () => {
    expect(serverParamProblems([{ path: 'params.size', message: 'max_px: The maximum value is 8192.' }], 'size')).toEqual(['The maximum value is 8192.'])
    const presets = [{ path: 'params.size.presets', message: '250 is not between 64 and 2048 in steps of 64' }]
    expect(serverParamProblems(presets, 'size')).toEqual(['250 is not between 64 and 2048 in steps of 64'])
    expect(serverParamProblems(presets, 'fmt')).toEqual([])
    expect(serverParamProblems([{ path: 'params.sizes', message: 'x' }], 'size')).toEqual([])
  })

  it('offers the scalar settings of each step, and knows which ones a name controls', () => {
    const providers: Provider[] = [
      {
        id: 'magick',
        available: true,
        digest: 'd',
        operations: [
          { id: 'magick.resize', inputs: [], outputs: [], class: 'inline', timeout_seconds: 1, memory_mb: 1, deterministic: true, settings: { properties: { max_px: { type: 'integer' }, extra: { type: 'object' } } } },
        ],
      },
    ]
    const choices = settingChoices({ nodes: [{ id: 'resize', op: 'magick.resize' }] }, operationsById(providers))
    expect(choices.map((c) => c.path)).toEqual(['resize.max_px'])
    expect(choices[0]!.label).toBe('Step 1 · resize › Max px')
    expect(controlledSettings({ size }).get('resize')?.get('max_px')).toBe('size')
  })
})

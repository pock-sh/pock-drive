import { describe, expect, it } from 'vitest'
import type { JsonSchema } from '../api/transforms'
import { describeField, extraKeys, fieldText, humanize, isOpenSchema, parseFieldValue, schemaFields, settingKeyOf, settingMessage } from './schemaForm'

const resize: JsonSchema = {
  type: 'object',
  properties: {
    quality: { type: 'integer', minimum: 1, maximum: 100, default: 85 },
    format: { type: 'string', enum: ['jpg', 'png', 'webp'] },
    max_px: { type: 'integer', minimum: 16, maximum: 8192 },
    strip: { type: 'boolean', title: 'Strip metadata' },
    note: { type: 'string', description: 'Free text.' },
    ratio: { type: 'number', minimum: 0 },
    crop: { type: 'object' },
  },
  required: ['format', 'max_px'],
  additionalProperties: false,
}

describe('schemaFields', () => {
  it('puts required fields first and types each one', () => {
    const fields = schemaFields(resize)
    expect(fields.map((f) => f.key)).toEqual(['format', 'max_px', 'quality', 'strip', 'note', 'ratio', 'crop'])
    expect(fields.map((f) => f.kind)).toEqual(['enum', 'integer', 'integer', 'boolean', 'string', 'number', 'json'])
    const [format, maxPx, quality, strip] = fields
    expect(format).toMatchObject({ required: true, options: ['jpg', 'png', 'webp'], label: 'Format' })
    expect(maxPx).toMatchObject({ required: true, min: 16, max: 8192, label: 'Max px' })
    expect(quality).toMatchObject({ required: false, default: 85 })
    expect(strip!.label).toBe('Strip metadata')
  })

  it('has no fields without a schema', () => {
    expect(schemaFields(null)).toEqual([])
    expect(schemaFields({ type: 'object' })).toEqual([])
  })

  it('knows open schemas', () => {
    expect(isOpenSchema(resize)).toBe(false)
    expect(isOpenSchema({ type: 'object' })).toBe(true)
    expect(isOpenSchema({ properties: {}, additionalProperties: true })).toBe(true)
    expect(isOpenSchema(undefined)).toBe(true)
  })

  it('humanizes keys', () => {
    expect(humanize('max_px')).toBe('Max px')
    expect(humanize('keep-alpha')).toBe('Keep alpha')
  })
})

describe('describeField', () => {
  const by = (k: string) => schemaFields(resize).find((f) => f.key === k)!
  it('says what each field takes in plain words', () => {
    expect(describeField(by('format'))).toBe('One of jpg, png, webp. Required.')
    expect(describeField(by('max_px'))).toBe('Whole number, 16 to 8192. Required.')
    expect(describeField(by('max_px'), { required: false })).toBe('Whole number, 16 to 8192.')
    expect(describeField(by('quality'))).toBe('Whole number, 1 to 100. Default 85.')
    expect(describeField(by('strip'))).toBe('Yes or no.')
    expect(describeField(by('ratio'))).toBe('Number, at least 0.')
    expect(describeField(by('note'))).toBe('Text.')
    expect(describeField(by('crop'))).toBe('JSON value.')
  })
})

describe('parseFieldValue / fieldText', () => {
  const by = (k: string) => schemaFields(resize).find((f) => f.key === k)!
  it('treats empty as not set', () => {
    expect(parseFieldValue(by('quality'), '  ')).toEqual({ empty: true })
  })
  it('parses numbers, keeping out-of-range values with a warning', () => {
    expect(parseFieldValue(by('max_px'), '1024')).toEqual({ value: 1024 })
    expect(parseFieldValue(by('max_px'), '9000')).toEqual({ value: 9000, warning: 'At most 8192' })
    expect(parseFieldValue(by('max_px'), '8')).toEqual({ value: 8, warning: 'At least 16' })
    expect(parseFieldValue(by('max_px'), '1.5')).toEqual({ error: 'Enter a whole number' })
    expect(parseFieldValue(by('ratio'), '1.5')).toEqual({ value: 1.5 })
    expect(parseFieldValue(by('ratio'), 'abc')).toEqual({ error: 'Enter a number' })
  })
  it('parses enums, booleans, text and JSON', () => {
    expect(parseFieldValue(by('format'), 'png')).toEqual({ value: 'png' })
    expect(parseFieldValue(by('format'), 'gif')).toHaveProperty('error')
    expect(parseFieldValue(by('strip'), 'yes')).toEqual({ value: true })
    expect(parseFieldValue(by('strip'), 'false')).toEqual({ value: false })
    expect(parseFieldValue(by('note'), ' keep spaces ')).toEqual({ value: ' keep spaces ' })
    expect(parseFieldValue(by('crop'), '{"x":1}')).toEqual({ value: { x: 1 } })
    expect(parseFieldValue(by('crop'), '{x')).toEqual({ error: 'Not valid JSON' })
  })
  it('round-trips stored values through their text', () => {
    for (const [k, v] of [
      ['max_px', 512],
      ['format', 'webp'],
      ['strip', true],
      ['crop', { x: 1, y: [2] }],
    ] as const) {
      const f = by(k)
      expect(parseFieldValue(f, fieldText(f, v))).toEqual({ value: v })
    }
    expect(fieldText(by('quality'), undefined)).toBe('')
  })
})

describe('extraKeys', () => {
  it('lists keys the schema does not declare', () => {
    expect(extraKeys(resize, { format: 'jpg', legacy: 1 })).toEqual(['legacy'])
    expect(extraKeys(resize, undefined)).toEqual([])
  })
})

describe('settings problems', () => {
  it('finds the key a message names', () => {
    expect(settingKeyOf('settings.max_px violates maximum 8192')).toBe('max_px')
    expect(settingKeyOf('node resize: settings.format is not in enum')).toBe('format')
    expect(settingKeyOf('unknown operation "x.y"')).toBeNull()
  })
  it('rewords messages for the field they sit next to', () => {
    expect(settingMessage('settings.max_px violates maximum 8192')).toBe('At most 8192')
    expect(settingMessage('settings.quality violates minimum 1')).toBe('At least 1')
    expect(settingMessage('settings.format is required')).toBe('Required')
    expect(settingMessage('settings.format is not in enum')).toBe('Not one of the allowed values')
    expect(settingMessage('settings.zoom is an unknown setting')).toBe('Not a setting of this operation')
    expect(settingMessage('settings.max_px must be an integer')).toBe('Must be an integer')
    expect(settingMessage('something else')).toBe('something else')
  })
})

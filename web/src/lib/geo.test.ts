import { describe, expect, it } from 'vitest'
import { bounds, formatLatLon, formatModelSize, normHeading, parseLocation, placementSummary, plainLatLon, shortLabel, unitOf } from './geo'

const near = (got: { lat: number; lon: number } | null, lat: number, lon: number) => {
  expect(got).not.toBeNull()
  expect(got!.lat).toBeCloseTo(lat, 4)
  expect(got!.lon).toBeCloseTo(lon, 4)
}

describe('parseLocation', () => {
  it('reads plain coordinates', () => {
    near(parseLocation('-33.8688, 151.1956'), -33.8688, 151.1956)
    near(parseLocation('  -33.8688 151.1956 '), -33.8688, 151.1956)
    near(parseLocation('(51.5007,-0.1246)'), 51.5007, -0.1246)
    near(parseLocation('-33.8688;151.1956'), -33.8688, 151.1956)
  })

  it('reads degrees, minutes and seconds, either order', () => {
    near(parseLocation(`33°52'07.7"S 151°11'44.2"E`), -33.86881, 151.19561)
    near(parseLocation('151°11′44.2″E, 33°52′07.7″S'), -33.86881, 151.19561)
    near(parseLocation('51° 30′ N 0° 7′ W'), 51.5, -0.11667)
    expect(parseLocation('33°S 151°S')).toBeNull()
  })

  it('reads map links', () => {
    // A Google place: the pin, not the view.
    near(parseLocation('https://www.google.com/maps/place/100+Harris+St/@-33.8690,151.1940,17z/data=!3m1!4b1!4m6!3m5!1s0x0:0x0!8m2!3d-33.8688!4d151.1956'), -33.8688, 151.1956)
    near(parseLocation('https://www.google.com/maps/@-33.8690,151.1940,17z'), -33.869, 151.194)
    near(parseLocation('https://www.google.com/maps/search/?api=1&query=-33.8688,151.1956'), -33.8688, 151.1956)
    near(parseLocation('https://maps.google.com/?q=-33.8688,151.1956'), -33.8688, 151.1956)
    near(parseLocation('https://maps.apple.com/?ll=-33.8688,151.1956&q=Pin'), -33.8688, 151.1956)
    near(parseLocation('https://www.openstreetmap.org/?mlat=-33.8688&mlon=151.1956#map=17/-33.8688/151.1956'), -33.8688, 151.1956)
    near(parseLocation('https://www.openstreetmap.org/#map=17/-33.86880/151.19560'), -33.8688, 151.1956)
  })

  it('leaves addresses and nonsense alone', () => {
    expect(parseLocation('100 Harris St, Pyrmont')).toBeNull()
    expect(parseLocation('')).toBeNull()
    expect(parseLocation('91, 10')).toBeNull()
    expect(parseLocation('10, 181')).toBeNull()
    expect(parseLocation('https://maps.app.goo.gl/AbCdEf')).toBeNull() // short links need a lookup: search instead
  })
})

describe('formatting', () => {
  it('says hemispheres', () => {
    expect(formatLatLon({ lat: -33.8688, lon: 151.1956 })).toBe('33.86880° S, 151.19560° E')
    expect(formatLatLon({ lat: 51.5, lon: -0.12 }, 2)).toBe('51.50° N, 0.12° W')
    expect(plainLatLon({ lat: -33.8688, lon: 151.1956 })).toBe('-33.868800, 151.195600')
  })

  it('boxes points', () => {
    expect(bounds([])).toBeNull()
    expect(bounds([{ lat: 1, lon: 2 }, { lat: -3, lon: 5 }])).toEqual([-3, 2, 1, 5])
  })
})

describe('shortLabel', () => {
  it('keeps the street and suburb of an address search answer', () => {
    expect(shortLabel('100, Harris Street, Pyrmont, Sydney, Council of the City of Sydney, New South Wales, 2009, Australia')).toBe('100 Harris Street, Pyrmont')
    expect(shortLabel('Sydney Opera House, Bennelong Point, Sydney')).toBe('Sydney Opera House, Bennelong Point')
    expect(shortLabel('Pyrmont')).toBe('Pyrmont')
    expect(shortLabel('WeWork, 100, Harris Street, Pyrmont, Sydney, New South Wales, 2009, Australia')).toBe('WeWork, 100 Harris Street')
  })
})

describe('placing models', () => {
  it('names units and wraps headings', () => {
    expect(unitOf(undefined)).toBe('m')
    expect(unitOf(0.001)).toBe('mm')
    expect(unitOf(2)).toBe('custom')
    expect(normHeading(-90)).toBe(270)
    expect(normHeading(359.99)).toBe(0)
    expect(normHeading(725)).toBe(5)
  })

  it('sums up a placement, and the size it comes to', () => {
    expect(placementSummary({ source: 'manual', heading: 270, scale: 0.001, alt: 2.5 })).toBe('Faces 270° · In millimetres · 2.5 m up')
    expect(placementSummary({ source: 'manual' })).toBe('')
    expect(placementSummary({ source: 'ifc', heading: 3 })).toBe('')
    expect(formatModelSize([68.139, 215.7, 65.912])).toBe('68.1 × 65.9 m, 216 m tall')
    expect(formatModelSize([3.5, 2.25, 4])).toBe('3.5 × 4 m, 2.25 m tall')
  })
})

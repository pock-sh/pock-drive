import { describe, expect, it } from 'vitest'
import { Box3, Vector3 } from 'three'
import { MercatorCoordinate } from 'maplibre-gl'
import { anchorOffset, placementMatrix, zoomToFit } from './mapModels'

const at = { lat: -33.8688, lon: 151.1956 }

/** Where a point of the model (glTF: metres, Y up) lands: metres east, north, up of the pin. */
function lands(p: Parameters<typeof placementMatrix>[0], point: [number, number, number], offset?: Vector3) {
  const w = new Vector3(...point).applyMatrix4(placementMatrix(p, offset))
  const origin = MercatorCoordinate.fromLngLat([p.lon, p.lat], 0)
  const m = origin.meterInMercatorCoordinateUnits()
  return [(w.x - origin.x) / m, -(w.y - origin.y) / m, w.z / m].map((v) => Math.round(v * 1000) / 1000 + 0)
}

describe('placementMatrix', () => {
  it('puts the model’s front (-Z) to the north and Y up, in metres', () => {
    expect(lands(at, [0, 0, -10])).toEqual([0, 10, 0])
    expect(lands(at, [3, 0, 0])).toEqual([3, 0, 0])
    expect(lands(at, [0, 5, 0])).toEqual([0, 0, 5])
  })

  it('turns clockwise by heading, scales, and raises', () => {
    expect(lands({ ...at, heading: 90 }, [0, 0, -10])).toEqual([10, 0, 0])
    expect(lands({ ...at, heading: 180 }, [0, 0, -10])).toEqual([0, -10, 0])
    expect(lands({ ...at, scale: 0.001 }, [0, 0, -10000])).toEqual([0, 10, 0])
    expect(lands({ ...at, alt: 2 }, [0, 0, 0])).toEqual([0, 0, 2])
  })

  it('anchors the middle of the base, or the model’s own origin', () => {
    const box = new Box3(new Vector3(100, 10, 200), new Vector3(120, 50, 260))
    const off = anchorOffset(box, 'center')
    expect(lands(at, [110, 10, 230], off)).toEqual([0, 0, 0])
    expect(lands({ ...at, scale: 2 }, [110, 30, 230], off)).toEqual([0, 0, 40])
    expect(anchorOffset(box, 'origin').toArray()).toEqual([0, 0, 0])
  })
})

describe('zoomToFit', () => {
  it('zooms in close for a house and out for a precinct, within limits', () => {
    const house = zoomToFit(at.lat, 20, 800)
    const precinct = zoomToFit(at.lat, 2000, 800)
    expect(house).toBeGreaterThan(precinct)
    expect(house).toBeLessThanOrEqual(19.5)
    expect(precinct).toBeGreaterThanOrEqual(13)
  })
})

// The material previewer's lighting: each environment is an image-based light (PMREM-filtered) and a background, both
// built in the page from lib/materialPreview.ts's radiance (nothing downloaded): a studio cyc with soft boxes, a clear
// sky (its sun is the key light, drawn in the background only), an overcast dome. Each also has a key light
// (materialPreview keyLight) that the viewer adds as a shadow-casting directional light. A real lat-long image (.hdr,
// .exr) drops in through imageEnvironment, the 3D viewer's dome-light loader (lib/stageLights.ts domeTexture).
// Browser only: loaded with components/MaterialViewer.tsx.

import { DataTexture, DataUtils, EquirectangularReflectionMapping, HalfFloatType, LinearFilter, LinearSRGBColorSpace, PMREMGenerator, RGBAFormat, type Texture } from 'three/webgpu'
import { domeTexture } from './stageLights'
import { envRadiance, equirectPixels, type EnvId, type Vec3 } from './materialPreview'

export interface BuiltEnvironment {
  /** scene.environment: prefiltered for roughness. */
  environment: Texture
  /** scene.background when it's shown (blurred by scene.backgroundBlurriness). */
  background: Texture
  dispose(): void
}

/** Lat-long size of the backgrounds: enough for the sun's disc and a sharp horizon. The light needs less. */
const BACKGROUND_W = 1024
const LIGHT_W = 512

/** A turn of the event loop (a frame can paint, input is handled) between the slow parts. */
const yieldToPage = () => new Promise<void>((r) => setTimeout(r, 0))

/**
 * One environment, made in the page (~100–250 ms of maths for each lat-long): built only when it's chosen, in steps
 * with the page let go between them, so the viewer's first frame and its controls aren't held up. The caller keeps it
 * (one per renderer). `alive` false (the viewer closed): stops, frees what it made, and returns null.
 */
export async function buildEnvironment(id: EnvId, pmrem: PMREMGenerator, alive: () => boolean = () => true): Promise<BuiltEnvironment | null> {
  await yieldToPage()
  if (!alive()) return null
  const light = latLong(envRadiance(id, 'light'), LIGHT_W)
  light.mapping = EquirectangularReflectionMapping
  await yieldToPage()
  if (!alive()) {
    light.dispose()
    return null
  }
  const target = pmrem.fromEquirectangular(light)
  await yieldToPage()
  if (!alive()) {
    target.dispose()
    light.dispose()
    return null
  }
  const background = latLong(envRadiance(id, 'background'), BACKGROUND_W)
  background.mapping = EquirectangularReflectionMapping
  return {
    environment: target.texture,
    background,
    dispose: () => {
      target.dispose()
      light.dispose()
      background.dispose()
    },
  }
}

/**
 * A lat-long image as an environment, as the 3D viewer reads a stage's DomeLight: `.hdr`, `.exr` or an 8-bit image.
 * Not offered in the picker yet; this is where a bundled or chosen HDRI goes (it would need its own key light and
 * calibration, materialPreview CALIBRATION).
 */
export async function imageEnvironment(bytes: Uint8Array, file: string, pmrem: PMREMGenerator): Promise<BuiltEnvironment> {
  const tex = await domeTexture(bytes, file)
  tex.mapping = EquirectangularReflectionMapping
  const target = pmrem.fromEquirectangular(tex)
  return {
    environment: target.texture,
    background: tex,
    dispose: () => {
      target.dispose()
      tex.dispose()
    },
  }
}

function latLong(radiance: (d: Vec3) => Vec3, width: number): DataTexture {
  const height = width / 2
  const px = equirectPixels(width, height, radiance)
  const half = new Uint16Array(px.length)
  for (let i = 0; i < px.length; i++) half[i] = DataUtils.toHalfFloat(Math.min(px[i]!, 65000))
  const tex = new DataTexture(half, width, height, RGBAFormat, HalfFloatType)
  tex.colorSpace = LinearSRGBColorSpace
  tex.magFilter = LinearFilter
  tex.minFilter = LinearFilter
  tex.generateMipmaps = false
  tex.needsUpdate = true
  return tex
}

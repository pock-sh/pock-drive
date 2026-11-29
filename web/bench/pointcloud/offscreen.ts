// Diagnostic only: exercise the same viewer through a readable render target when
// SwiftShader's canvas presentation is unavailable. Never used by drive's Preview.
import { RenderTarget, WebGPURenderer } from 'three/webgpu'

export function captureOffscreen() {
  const targets = new WeakMap<WebGPURenderer, RenderTarget>()
  let active: WebGPURenderer | undefined
  const init = WebGPURenderer.prototype.init
  const setSize = WebGPURenderer.prototype.setSize
  const dispose = WebGPURenderer.prototype.dispose
  WebGPURenderer.prototype.init = async function () {
    await init.call(this)
    if (targets.has(this)) return this
    const target = new RenderTarget(this.domElement.width, this.domElement.height)
    targets.set(this, target); active = this; this.setRenderTarget(target)
    return this
  }
  WebGPURenderer.prototype.setSize = function (width, height, updateStyle) {
    setSize.call(this, width, height, updateStyle)
    targets.get(this)?.setSize(this.domElement.width, this.domElement.height)
  }
  WebGPURenderer.prototype.dispose = async function () {
    targets.get(this)?.dispose(); targets.delete(this)
    if (active === this) active = undefined
    await dispose.call(this)
  }
  const page = window as unknown as { pointCloudOffscreenPixels: () => Promise<number> }
  page.pointCloudOffscreenPixels = async () => {
    const renderer = active!, target = targets.get(renderer)!
    const pixels = await renderer.readRenderTargetPixelsAsync(target, 0, 0, target.width, target.height)
    let count = 0
    for (let i = 0; i < pixels.length; i += 4) if (pixels[i] > 50 || pixels[i + 1] > 55 || pixels[i + 2] > 60) count++
    return count
  }
}

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// The image runs npm ci before copying the rest of web/, so every file: dependency must already be copied.
describe('the image build', () => {
  it('copies every vendored dependency before npm ci', () => {
    const dockerfile = readFileSync(`${process.cwd()}/../api/Dockerfile`, 'utf8')
    const web = dockerfile.slice(dockerfile.indexOf(' AS web'))
    const beforeInstall = web.slice(0, web.indexOf('RUN npm ci'))
    const copied = [...beforeInstall.matchAll(/^COPY web\/(\S+)/gm)].map(m => m[1].replace(/\/$/, ''))
    const pkg = JSON.parse(readFileSync(`${process.cwd()}/package.json`, 'utf8'))
    const local = Object.values({ ...pkg.dependencies, ...pkg.devDependencies })
      .filter((spec): spec is string => typeof spec === 'string' && spec.startsWith('file:'))
      .map(spec => spec.slice('file:'.length))
    expect(local.length).toBeGreaterThan(0)
    for (const path of local) expect(copied.some(dir => path === dir || path.startsWith(`${dir}/`)), path).toBe(true)
  })
})

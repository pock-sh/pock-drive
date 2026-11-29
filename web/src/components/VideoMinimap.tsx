import { useEffect, useMemo, useRef, useState } from 'react'
import { cameraPose, type CameraPath, type Plan } from '../lib/minimap'

function projection(path: CameraPath, plan?: Plan) {
  let left = 0, bottom = 0, width = 1, height = 1
  if (plan) { width = plan.width; height = plan.height }
  else {
    let right = -Infinity, top = -Infinity
    left = bottom = Infinity
    for (const row of path.rows) {
      left = Math.min(left, row[path.x]); right = Math.max(right, row[path.x])
      bottom = Math.min(bottom, row[path.y]); top = Math.max(top, row[path.y])
    }
    width = Math.max(1, right - left); height = Math.max(1, top - bottom)
  }
  const scale = Math.min(178 / width, 118 / height)
  const w = width * scale, h = height * scale, dx = (200 - w) / 2, dy = (140 - h) / 2
  const point = (x: number, y: number) => {
    const m = plan?.m
    return [dx + scale * (m ? m[0]*x + m[1]*y + m[2] : x - left),
      dy + scale * (m ? m[3]*x + m[4]*y + m[5] : height - (y - bottom))]
  }
  const stride = Math.max(1, Math.ceil(path.rows.length / 650))
  let route = '', pen = false
  for (let i = 0; i < path.rows.length; i++) {
    const row = path.rows[i], z = row[path.z]
    if (plan && ((plan.height_min !== null && z < plan.height_min) || (plan.height_max !== null && z >= plan.height_max))) { pen = false; continue }
    if (pen && i % stride && i !== path.rows.length - 1) continue
    const [px, py] = point(row[path.x], row[path.y])
    route += `${pen ? 'L' : 'M'}${px.toFixed(1)} ${py.toFixed(1)} `
    pen = true
  }
  return { point, route, w, h, dx, dy }
}

export function VideoMinimap({ path, time }: { path: CameraPath; time: number }) {
  const root = useRef<HTMLElement>(null)
  const [nativeTime, setNativeTime] = useState<number | null>(null)
  useEffect(() => {
    const video = root.current?.closest('.review-player')?.querySelector('video')
    if (!video?.requestVideoFrameCallback) return
    let handle = 0
    const tick: VideoFrameRequestCallback = (_, frame) => {
      setNativeTime(frame.mediaTime)
      handle = video.requestVideoFrameCallback(tick)
    }
    handle = video.requestVideoFrameCallback(tick)
    return () => video.cancelVideoFrameCallback(handle)
  }, [])
  const pose = cameraPose(path, nativeTime ?? time)
  const plan = pose.plan
  const [picture, setPicture] = useState<{ plan: Plan; url: string } | null>(null)
  useEffect(() => {
    if (!plan) return
    const c = new AbortController()
    let url: string | undefined
    path.image(plan, c.signal).then(blob => {
      if (c.signal.aborted) return
      url = URL.createObjectURL(blob)
      setPicture({ plan, url })
    }).catch(() => {})
    return () => { c.abort(); if (url) URL.revokeObjectURL(url) }
  }, [path, plan])
  const image = picture && picture.plan === plan ? picture.url : undefined
  const g = useMemo(() => projection(path, image ? plan : undefined), [path, image, plan])
  const [x,y] = g.point(pose.x, pose.y)
  const a = pose.heading * Math.PI / 180
  const [fx,fy] = g.point(pose.x + Math.cos(a), pose.y + Math.sin(a))
  const angle = Math.atan2(fy-y, fx-x) * 180 / Math.PI
  return <aside className="review-minimap" ref={root} aria-label="Camera minimap">
    <svg viewBox="0 0 200 140" role="img" aria-label="Camera position on the render path">
      {image && <image href={image} x={g.dx} y={g.dy} width={g.w} height={g.h} onError={() => setPicture(null)} />}
      <path d={g.route} fill="none" stroke="#152223" strokeWidth="4" />
      <path d={g.route} fill="none" stroke="#a1e3cd" strokeWidth="2" />
      <g transform={`translate(${x} ${y})`}>
        {Number.isFinite(angle) && <path transform={`rotate(${angle})`} d="M13 0 -1 -5 -1 5Z" fill="#fff" stroke="#182e2a" strokeWidth="1.5" />}
        <circle r="4" fill="#a1e3cd" stroke="#182e2a" strokeWidth="2" />
      </g>
    </svg>
    <span>{image ? plan?.name : 'Camera path'}</span>
  </aside>
}

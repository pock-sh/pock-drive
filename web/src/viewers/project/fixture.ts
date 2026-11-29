// A synthetic Avengers Tower project page as project.sql returns it (the
// fictional example project; no real project data). Tests only.

export const MODEL_ID = '01a1ee0b-0e07-7000-8000-000000000001'
export const MODEL_V2 = '01a1ee5d-5074-7000-8000-000000000002'
export const PLAN_ID = '01a1ee0b-0e07-7000-8000-000000000003'
export const SECRET_ID = '01a1ee0b-0e07-7000-8000-000000000004'
export const RENDER_ID = '01a1ee0b-0e07-7000-8000-000000000005'
export const FOLDER_ID = '01a1ee06-5500-7000-8000-000000000006'

export function avengersPage(over: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    manifest: { revision: 2, updated_at: '2026-11-20T09:12:00Z' },
    project: {
      id: 'avengers-tower',
      name: 'Avengers Tower',
      description: 'A fictional tower used as the example project.',
      grade: 'A',
      area_sqm: 38400,
      address: ['200 Park Avenue', null, 'New York', 'NY', '10166', 'US'],
      pin: [40.7528, -73.9772],
      tags: ['example', 'tower'],
    },
    folder_id: FOLDER_ID,
    model: { storage: 'drive', node_id: MODEL_ID, version_id: MODEL_V2, uri: null, sha256: 'abc123' },
    floors: [
      { id: 'at-ground', name: 'Ground', number: 0, sort: 0, position: 0, elevation_m: 0, nla: 900, gfa: 1200 },
      { id: 'at-l41', name: 'Level 41 Hangar', number: 41, sort: 41, position: 1, elevation_m: 150.9, nla: 1000, gfa: 1074 },
      { id: 'at-l42', name: 'Level 42 Penthouse', number: 42, sort: 42, position: 2, elevation_m: 154.2, nla: 800, gfa: 900 },
    ],
    bands: [
      { floor_id: 'at-ground', min_y: 0, max_y: 7.2 },
      { floor_id: 'at-l41', min_y: 150.9, max_y: 154.2 },
    ],
    spaces: [
      { id: 'at-lobby', name: 'Grand Lobby', position: 0, nla: 600, floors: ['at-ground'] },
      { id: 'at-lab', name: 'Research Lab', position: 1, nla: 700, floors: ['at-l41'] },
      { id: 'at-command', name: 'Command Deck', position: 2, nla: 300, floors: ['at-l41'] },
      { id: 'at-penthouse', name: 'Penthouse Suite', position: 3, nla: 800, floors: ['at-l42'] },
    ],
    deliverables: [
      { id: 'd-lobby', name: 'Lobby look', kind: 'still', purpose: 'look', state: 'ready', position: 0, space_id: 'at-lobby' },
      { id: 'd-lab', name: 'Lab look', kind: 'still', purpose: 'look', state: 'pendingCamera', position: 1, space_id: 'at-lab' },
    ],
    media: [{ id: 'm1', deliverable_id: 'd-lobby', role: 'still', created_at: '2026-11-19T10:00:00Z', storage: 'drive', node_id: RENDER_ID, version_id: null }],
    reviews: [{ media_version_id: 'm1', stage: 'firstLook', decision: null }],
    references: [
      { key: 'r1', role: 'floorPlan', name: 'Level 41 plan', storage: 'drive', position: 0, node_id: PLAN_ID, version_id: null, uri: null, floors: ['at-l41'], spaces: [] },
      { key: 'r2', role: 'cutaway', name: 'Penthouse cutaway', storage: 'drive', position: 1, node_id: SECRET_ID, version_id: null, uri: null, floors: [], spaces: ['at-penthouse'] },
      { key: 'r3', role: 'survey', name: 'Site survey', storage: 's3', position: 2, node_id: null, version_id: null, uri: 's3://bucket/survey.e57', floors: [], spaces: [] },
    ],
    changes: [{ revision: 2, type: 'updated', collection: 'spaces', at: '2026-11-20T09:12:00Z' }],
    ...over,
  }
}

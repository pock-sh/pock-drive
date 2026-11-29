// SPDX-License-Identifier: MIT
import { AnimationClip, VectorKeyframeTrack, QuaternionKeyframeTrack,
  InterpolateDiscrete, InterpolateLinear, Matrix4, Vector3, Quaternion } from "three";

class DropTrack extends Error {}

/** Assemble bounded matrix segments into ordinary three.js TRS tracks. A track
 * the adapter cannot use is dropped and reported (`report(code, message)`):
 * its node keeps its static transform; the rest of the scene is unaffected. */
export class TransformTracks {
  constructor(report) { this.report = report; this.pending = new Map(); this.completed = new Set(); this.rejected = new Set(); this.tracks = []; }
  add(chunk, nodes) {
    if (this.rejected.has(chunk.nodeId)) return;
    // A second complete track for a node: the first is kept.
    if (this.completed.has(chunk.nodeId)) { this.report("adapter.animation_invalid", `${chunk.nodeId}: duplicate completed transform track; the first is kept`); return; }
    try { this._add(chunk, nodes); }
    catch (error) {
      if (!(error instanceof DropTrack)) throw error;
      this.pending.delete(chunk.nodeId); this.rejected.add(chunk.nodeId);
      this.report("adapter.animation_invalid", `${chunk.nodeId}: ${error.message}; track dropped, the node draws static`);
    }
  }
  _add(chunk, nodes) {
    const fail = message => { throw new DropTrack(message); };
    const node = nodes.get(chunk.nodeId);
    const { times, matrices } = chunk.arrays ?? {};
    if (!node || !(times instanceof Float64Array) || !(matrices instanceof Float64Array)
      || !times.length || matrices.length !== times.length * 16
      || !Number.isSafeInteger(chunk.totalSamples) || chunk.totalSamples < 1
      || !["linear", "held"].includes(chunk.interpolation)
      || !Number.isFinite(chunk.timeCodesPerSecond) || chunk.timeCodesPerSecond <= 0
      || !Number.isFinite(chunk.timeCodeOrigin)) fail("invalid transform record");
    let track = this.pending.get(chunk.nodeId);
    const timing = JSON.stringify([chunk.totalSamples, chunk.timeCodesPerSecond, chunk.timeCodeOrigin, chunk.interpolation]);
    if (!track) {
      if (chunk.sampleOffset !== 0) fail("track must begin at sampleOffset 0");
      track = { count: 0, timing, times: [], positions: [], rotations: [], scales: [], previous: null };
      this.pending.set(chunk.nodeId, track);
    }
    if (track.timing !== timing || chunk.sampleOffset !== track.count || track.count + times.length > chunk.totalSamples) fail("unordered or inconsistent track segments");
    const matrix = new Matrix4(), p = new Vector3(), q = new Quaternion(), s = new Vector3(), rebuilt = new Matrix4();
    for (let i = 0; i < times.length; i++) {
      const seconds = Math.fround((times[i] - chunk.timeCodeOrigin) / chunk.timeCodesPerSecond);
      if (!Number.isFinite(seconds) || seconds < 0 || (track.times.length && seconds <= track.times.at(-1))) fail("times overflow or collapse in float32 seconds");
      matrix.fromArray(matrices, i * 16);
      if (matrix.elements.some(v => !Number.isFinite(v)) || matrix.elements[3] !== 0 || matrix.elements[7] !== 0 || matrix.elements[11] !== 0 || matrix.elements[15] !== 1) fail("non-affine matrix sample");
      matrix.decompose(p, q, s);
      if ([s.x, s.y, s.z].some(v => Math.abs(v) <= 1e-15)) fail("singular xformOp sample has no stable TRS decomposition");
      if ([...p, ...q, ...s].some(v => !Number.isFinite(Math.fround(v)))) fail("xformOp sample exceeds finite float32 TRS representation");
      q.normalize(); rebuilt.compose(p, q, s);
      if (matrix.elements.some((v, j) => Math.abs(v - rebuilt.elements[j]) > 1e-6 * Math.max(1, Math.abs(v)))) fail("sheared xformOp sample cannot be represented as TRS");
      if (track.previous && q.dot(track.previous) < 0) q.set(-q.x, -q.y, -q.z, -q.w);
      track.previous = q.clone();
      track.times.push(seconds); track.positions.push(...p); track.rotations.push(...q); track.scales.push(...s);
    }
    track.count += times.length;
    if (track.count !== chunk.totalSamples) return;
    const interpolation = chunk.interpolation === "held" ? InterpolateDiscrete : InterpolateLinear;
    node.matrix.decompose(node.position, node.quaternion, node.scale); node.matrixAutoUpdate = true;
    this.tracks.push(new VectorKeyframeTrack(`${node.uuid}.position`, track.times, track.positions, interpolation),
      new QuaternionKeyframeTrack(`${node.uuid}.quaternion`, track.times, track.rotations, interpolation),
      new VectorKeyframeTrack(`${node.uuid}.scale`, track.times, track.scales, interpolation));
    this.pending.delete(chunk.nodeId); this.completed.add(chunk.nodeId);
  }
  finish(additionalTracks = []) {
    for (const nodeId of this.pending.keys()) this.report("adapter.animation_incomplete", `${nodeId}: transform stream ended inside the track; track dropped, the node draws static`);
    this.pending.clear();
    const tracks = [...this.tracks, ...additionalTracks];
    return tracks.length ? [new AnimationClip("Transform animation", -1, tracks)] : [];
  }
  clear() { this.pending.clear(); this.completed.clear(); this.rejected.clear(); this.tracks.length = 0; }
}

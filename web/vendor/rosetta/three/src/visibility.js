// SPDX-License-Identifier: MIT
import { Group, VectorKeyframeTrack, InterpolateDiscrete } from "three";

class DropTrack extends Error {}

/** Effective visibility affects this node's geometry, never its transform children.
 * A track the adapter cannot use is dropped and reported; the node stays visible. */
export class VisibilityTracks {
  constructor(report) { this.report = report; this.wrappers = new Map(); this.pending = new Map(); this.completed = new Set(); this.rejected = new Set(); this.tracks = []; }
  add(chunk, nodes) {
    if (this.rejected.has(chunk.nodeId)) return;
    if (this.completed.has(chunk.nodeId)) { this.report("adapter.visibility_invalid", `${chunk.nodeId}: duplicate completed visibility track; the first is kept`); return; }
    try { this._add(chunk, nodes); }
    catch (error) {
      if (!(error instanceof DropTrack)) throw error;
      this.pending.delete(chunk.nodeId); this.rejected.add(chunk.nodeId);
      this.wrappers.get(chunk.nodeId)?.scale.setScalar(1);
      this.report("adapter.visibility_invalid", `${chunk.nodeId}: ${error.message}; track dropped, the node stays visible`);
    }
  }
  _add(chunk, nodes) {
    const fail = message => { throw new DropTrack(message); };
    const node = nodes.get(chunk.nodeId), {times, visible} = chunk.arrays ?? {};
    if (!node || !(times instanceof Float64Array)
      || !(visible instanceof Uint32Array) || !times.length || visible.length !== times.length
      || !Number.isSafeInteger(chunk.totalSamples) || chunk.totalSamples < 1
      || chunk.interpolation !== "held" || !Number.isFinite(chunk.timeCodeOrigin)
      || !Number.isFinite(chunk.timeCodesPerSecond) || chunk.timeCodesPerSecond <= 0) fail("invalid visibility record");
    const timing = JSON.stringify([chunk.totalSamples,chunk.timeCodeOrigin,chunk.timeCodesPerSecond]);
    let track = this.pending.get(chunk.nodeId);
    if (!track) {
      if (chunk.sampleOffset !== 0) fail("track must start at sampleOffset 0");
      track = {timing,times:[],scales:[]}; this.pending.set(chunk.nodeId,track);
      const wrapper = new Group(); wrapper.name = `${node.name} visibility`;
      wrapper.userData.visibilityTarget = chunk.nodeId;
      node.add(wrapper); this.wrappers.set(chunk.nodeId,wrapper);
    }
    if (track.timing !== timing || chunk.sampleOffset !== track.times.length
      || track.times.length+times.length > chunk.totalSamples) fail("unordered or inconsistent visibility segments");
    for (let i=0;i<times.length;i++) {
      const seconds = Math.fround((times[i]-chunk.timeCodeOrigin)/chunk.timeCodesPerSecond);
      if (!Number.isFinite(seconds) || seconds < 0 || (track.times.length && seconds <= track.times.at(-1))) fail("visibility times overflow or collapse in float32 seconds");
      if (visible[i] !== 0 && visible[i] !== 1) fail("visibility must be 0 or 1");
      if (!track.times.length) this.wrappers.get(chunk.nodeId).scale.setScalar(visible[i]);
      track.times.push(seconds); track.scales.push(visible[i],visible[i],visible[i]);
    }
    if (track.times.length !== chunk.totalSamples) return;
    this.tracks.push(new VectorKeyframeTrack(`${this.wrappers.get(chunk.nodeId).uuid}.scale`,track.times,track.scales,InterpolateDiscrete));
    this.pending.delete(chunk.nodeId); this.completed.add(chunk.nodeId);
  }
  finish() {
    for (const nodeId of this.pending.keys()) {
      this.wrappers.get(nodeId)?.scale.setScalar(1);
      this.report("adapter.visibility_incomplete", `${nodeId}: visibility stream ended inside the track; track dropped, the node stays visible`);
    }
    this.pending.clear();
    return this.tracks;
  }
  clear() { this.wrappers.clear(); this.pending.clear(); this.completed.clear(); this.rejected.clear(); this.tracks.length=0; }
}

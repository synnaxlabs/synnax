// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { GLBufferController } from "@synnaxlabs/x";
import * as z from "zod";

import { type RenderReason, renderReasonZ } from "@/vis/render/controller";
import type { GPUTimer } from "@/vis/render/gpu";

/** The number of drawn frames that stats keep: ten seconds at 60 frames a second. */
const FRAMES = 600;

const REASON_BITS: Record<RenderReason, number> = { layout: 1, data: 2, tool: 4 };

export const passStatsZ = z.object({
  /** The number of times the pass drew. */
  renders: z.number(),
  /** The CPU time of the pass, in milliseconds. */
  cpu: z.number(),
  /** The number of 2D text draws. */
  text: z.number(),
});
export type PassStats = z.infer<typeof passStatsZ>;

export const requestStatsZ = z.object({
  /** The number of times the request drew. */
  renders: z.number(),
  /** The CPU time of the renders, in milliseconds. */
  cpu: z.number(),
  /** The number of GL draw calls. */
  draws: z.number(),
  /** The number of vertices that the draw calls processed, over all instances. */
  vertices: z.number(),
  /** The number of GL buffer uploads. An allocation of a size with no data counts. */
  uploads: z.number(),
  /** The number of bytes that the uploads sent to or allocated on the GPU. */
  bytes: z.number(),
  /** The number of GL buffers created. */
  created: z.number(),
  /** The number of GL buffers deleted. */
  deleted: z.number(),
  /** The number of 2D text draws. */
  text: z.number(),
  /** The totals of each pass that the request drew, by pass key. */
  passes: z.record(z.string(), passStatsZ),
});
export type RequestStats = z.infer<typeof requestStatsZ>;

const createRequestStats = (): RequestStats => ({
  renders: 0,
  cpu: 0,
  draws: 0,
  vertices: 0,
  uploads: 0,
  bytes: 0,
  created: 0,
  deleted: 0,
  text: 0,
  passes: {},
});

const copyRequestStats = (s: RequestStats): RequestStats => ({
  ...s,
  passes: Object.fromEntries(
    Object.entries(s.passes).map(([key, p]) => [key, { ...p }]),
  ),
});

export const frameStatsZ = z.object({
  /** The time the frame started, in milliseconds on the loop's clock. */
  start: z.number(),
  /** The CPU time of the frame's clears and renders, in milliseconds. */
  cpu: z.number(),
  /** The number of requests that the frame drew. */
  requests: z.number(),
  /** The number of requests that the frame left for a later frame. */
  deferred: z.number(),
  /** The reasons of the requests that the frame drew. */
  reasons: z.array(renderReasonZ),
  /** True when the GPU timer timed the frame. */
  gpuTimed: z.boolean(),
  /** The GPU time of the frame in milliseconds. Null until the timed result arrives. */
  gpu: z.number().nullable(),
});
export type FrameStats = z.infer<typeof frameStatsZ>;

export const statsReportZ = z.object({
  enabled: z.boolean(),
  /** The number of loop frames that drew nothing. */
  idleFrames: z.number(),
  /** The last frames that drew, oldest first. */
  frames: z.array(frameStatsZ),
  /** The totals of each request, by request key. */
  requests: z.record(z.string(), requestStatsZ),
  /** The counts made outside every request, such as buffers deleted between frames. */
  outside: requestStatsZ,
});
export type StatsReport = z.infer<typeof statsReportZ>;

/**
 * Records what each frame of the render loop draws. Every count is a no-op while stats
 * are off.
 */
export class Stats {
  /** Times the GPU work of some frames. Null when stats are off or GL cannot time. */
  gpu: GPUTimer | null = null;
  private drawn = 0;
  private first = 0;
  private idle = 0;
  private frameStart = 0;
  private frameTimed = false;
  private reasons = 0;
  /** The reasons of each request key that no frame has drawn yet. */
  private readonly pending = new Map<string, number>();
  private _enabled = false;
  private readonly starts = new Float64Array(FRAMES);
  private readonly cpus = new Float64Array(FRAMES);
  private readonly requestCounts = new Uint32Array(FRAMES);
  private readonly deferredCounts = new Uint32Array(FRAMES);
  private readonly frameReasons = new Uint8Array(FRAMES);
  private readonly timed = new Uint8Array(FRAMES);
  private readonly gpuTimes = new Float64Array(FRAMES);
  private readonly requests = new Map<string, RequestStats>();
  private outside = createRequestStats();
  private current = this.outside;
  private pass: PassStats | null = null;
  private passStart = 0;
  private readonly now: () => number;

  /** @param now - The clock that times each pass, in milliseconds. */
  constructor(now: () => number = () => performance.now()) {
    this.now = now;
  }

  /** While false, stats count nothing. */
  get enabled(): boolean {
    return this._enabled;
  }

  set enabled(enabled: boolean) {
    // A frame drawn after a toggle must not report a reason noted before it.
    this.pending.clear();
    this._enabled = enabled;
  }

  /** Notes why the request of key asks to draw. The frame that draws it records it. */
  addReason(key: string, reason: RenderReason): void {
    this.pending.set(key, (this.pending.get(key) ?? 0) | REASON_BITS[reason]);
  }

  /** Counts a loop frame that drew nothing. */
  idleFrame(): void {
    this.idle++;
    this.pollGPU();
  }

  /** Starts a frame that draws. */
  beginFrame(start: number): void {
    this.pollGPU();
    this.frameStart = start;
    this.frameTimed = this.gpu != null && this.gpu.begin(this.drawn);
  }

  /** Sends the counts made from now until {@link endRequest} to the request of key. */
  beginRequest(key: string): void {
    let s = this.requests.get(key);
    if (s == null) {
      s = createRequestStats();
      this.requests.set(key, s);
    }
    s.renders++;
    this.current = s;
    const reasons = this.pending.get(key);
    if (reasons == null) return;
    this.reasons |= reasons;
    this.pending.delete(key);
  }

  /** Ends the request that {@link beginRequest} started, which took `cpu` ms. */
  endRequest(cpu: number): void {
    this.current.cpu += cpu;
    this.current = this.outside;
  }

  /**
   * Sends the text draws made from now until {@link endPass} to the pass of key, in the
   * current request, and starts its clock.
   */
  beginPass(key: string): void {
    if (!this._enabled) return;
    let s = this.current.passes[key];
    if (s == null) {
      s = { renders: 0, cpu: 0, text: 0 };
      this.current.passes[key] = s;
    }
    s.renders++;
    this.pass = s;
    this.passStart = this.now();
  }

  /** Ends the pass that {@link beginPass} started. */
  endPass(): void {
    if (this.pass == null) return;
    this.pass.cpu += this.now() - this.passStart;
    this.pass = null;
  }

  /**
   * Ends the frame that {@link beginFrame} started, which drew the given number of
   * requests and left the deferred number for a later frame.
   */
  endFrame(end: number, requests: number, deferred: number): void {
    if (this.frameTimed) this.gpu?.end();
    const i = this.drawn % FRAMES;
    this.starts[i] = this.frameStart;
    this.cpus[i] = end - this.frameStart;
    this.requestCounts[i] = requests;
    this.deferredCounts[i] = deferred;
    this.frameReasons[i] = this.reasons;
    this.timed[i] = this.frameTimed ? 1 : 0;
    this.gpuTimes[i] = NaN;
    this.reasons = 0;
    this.drawn++;
  }

  /** Counts a GL draw call that processed the given vertices over all instances. */
  addDraw(vertices: number): void {
    if (!this._enabled) return;
    this.current.draws++;
    this.current.vertices += vertices;
  }

  /** Counts a GL buffer upload of the given bytes. */
  addUpload(bytes: number): void {
    if (!this._enabled) return;
    this.current.uploads++;
    this.current.bytes += bytes;
  }

  /** Counts a GL buffer created. */
  addCreate(): void {
    if (this._enabled) this.current.created++;
  }

  /** Counts a GL buffer deleted. */
  addDelete(): void {
    if (this._enabled) this.current.deleted++;
  }

  /** Counts a 2D text draw. */
  addText(): void {
    if (!this._enabled) return;
    this.current.text++;
    if (this.pass != null) this.pass.text++;
  }

  /**
   * @param reset - Clears the counts and the frames after the read, so the next read
   * holds only what happened after this one.
   * @returns the stats recorded since the last reset.
   */
  read(reset: boolean = false): StatsReport {
    this.pollGPU();
    const frames: FrameStats[] = [];
    for (let f = Math.max(this.first, this.drawn - FRAMES); f < this.drawn; f++) {
      const i = f % FRAMES;
      const gpu = this.gpuTimes[i];
      frames.push({
        start: this.starts[i],
        cpu: this.cpus[i],
        requests: this.requestCounts[i],
        deferred: this.deferredCounts[i],
        reasons: renderReasonZ.options.filter(
          (r) => (this.frameReasons[i] & REASON_BITS[r]) !== 0,
        ),
        gpuTimed: this.timed[i] === 1,
        gpu: Number.isNaN(gpu) ? null : gpu,
      });
    }
    const report: StatsReport = {
      enabled: this._enabled,
      idleFrames: this.idle,
      frames,
      requests: Object.fromEntries(
        [...this.requests].map(([key, s]) => [key, copyRequestStats(s)]),
      ),
      outside: copyRequestStats(this.outside),
    };
    if (reset) this.reset();
    return report;
  }

  private reset(): void {
    this.requests.clear();
    this.outside = createRequestStats();
    this.current = this.outside;
    this.pass = null;
    this.idle = 0;
    this.first = this.drawn;
  }

  private readonly reportGPU = (frame: number, ms: number): void => {
    if (frame < this.first || frame < this.drawn - FRAMES) return;
    this.gpuTimes[frame % FRAMES] = ms;
  };

  private pollGPU(): void {
    this.gpu?.poll(this.reportGPU);
  }
}

/**
 * Wraps gl in a buffer controller that counts each buffer it creates, uploads to, and
 * deletes in stats.
 * @param generation - Returns the generation of the context that owns gl.
 */
export const createBufferController = (
  stats: Stats,
  gl: WebGL2RenderingContext,
  generation: () => number,
): GLBufferController => ({
  gl: {
    createBuffer: () => {
      stats.addCreate();
      return gl.createBuffer();
    },
    bufferData: (
      target: number,
      data: AllowSharedBufferSource | number,
      usage: number,
    ): void => {
      if (typeof data === "number") {
        stats.addUpload(data);
        gl.bufferData(target, data, usage);
        return;
      }
      stats.addUpload(data.byteLength);
      gl.bufferData(target, data, usage);
    },
    bufferSubData: (target, offset, data) => {
      stats.addUpload(data.byteLength);
      gl.bufferSubData(target, offset, data);
    },
    bindBuffer: (target, buffer) => gl.bindBuffer(target, buffer),
    deleteBuffer: (buffer) => {
      stats.addDelete();
      gl.deleteBuffer(buffer);
    },
    ARRAY_BUFFER: gl.ARRAY_BUFFER,
    STATIC_DRAW: gl.STATIC_DRAW,
    DYNAMIC_DRAW: gl.DYNAMIC_DRAW,
  },
  get generation() {
    return generation();
  },
});

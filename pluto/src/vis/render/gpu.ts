// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** The timer times one frame in this many. */
const PERIOD = 60;
/** The most queries that wait for a result at once. */
const MAX_PENDING = 4;
const EXTENSION = "EXT_disjoint_timer_query_webgl2";

interface TimerExtension {
  TIME_ELAPSED_EXT: number;
  GPU_DISJOINT_EXT: number;
}

interface Query {
  query: WebGLQuery;
  frame: number;
}

/**
 * Times the GPU work of one frame in each period with a timer query. A result arrives
 * some frames after its frame.
 */
export class GPUTimer {
  private readonly gl: WebGL2RenderingContext;
  private readonly ext: TimerExtension;
  private readonly pending: Query[] = [];
  private active: Query | null = null;
  private frames = 0;

  private constructor(gl: WebGL2RenderingContext, ext: TimerExtension) {
    this.gl = gl;
    this.ext = ext;
  }

  /** @returns a timer, or null when gl has no timer query extension. */
  static create(gl: WebGL2RenderingContext): GPUTimer | null {
    const ext: TimerExtension | null = gl.getExtension(EXTENSION);
    if (ext == null) return null;
    return new GPUTimer(gl, ext);
  }

  /**
   * Starts a query when the frame is the first of a period and fewer than the maximum
   * queries wait for a result. Call {@link end} after the frame's draws.
   * @returns true when the timer times the frame.
   */
  begin(frame: number): boolean {
    const due = this.frames % PERIOD === 0;
    this.frames++;
    if (!due || this.active != null || this.pending.length >= MAX_PENDING) return false;
    const query = this.gl.createQuery();
    if (query == null) return false;
    this.gl.beginQuery(this.ext.TIME_ELAPSED_EXT, query);
    this.active = { query, frame };
    return true;
  }

  /** Ends the query that {@link begin} started. */
  end(): void {
    if (this.active == null) return;
    this.gl.endQuery(this.ext.TIME_ELAPSED_EXT);
    this.pending.push(this.active);
    this.active = null;
  }

  /**
   * Calls report with the frame and the GPU milliseconds of each query with a result,
   * oldest first. A disjoint operation, such as a change of GPU clock, makes every
   * waiting result wrong, so the timer drops them.
   */
  poll(report: (frame: number, ms: number) => void): void {
    if (this.pending.length === 0) return;
    const { gl } = this;
    if (gl.getParameter(this.ext.GPU_DISJOINT_EXT) === true) {
      this.dropPending();
      return;
    }
    while (this.pending.length > 0) {
      const { query, frame } = this.pending[0];
      if (gl.getQueryParameter(query, gl.QUERY_RESULT_AVAILABLE) !== true) return;
      const ns: number = gl.getQueryParameter(query, gl.QUERY_RESULT);
      gl.deleteQuery(query);
      this.pending.shift();
      report(frame, ns / 1e6);
    }
  }

  /** Deletes every query. */
  delete(): void {
    this.dropPending();
    if (this.active == null) return;
    this.gl.endQuery(this.ext.TIME_ELAPSED_EXT);
    this.gl.deleteQuery(this.active.query);
    this.active = null;
  }

  private dropPending(): void {
    for (const { query } of this.pending) this.gl.deleteQuery(query);
    this.pending.length = 0;
  }
}

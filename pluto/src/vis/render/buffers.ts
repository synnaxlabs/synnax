// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, type NumberArray, type numeric, type Series } from "@synnaxlabs/x";

/** The part of a WebGL context that makes, fills, and deletes buffers. */
export interface BufferGL {
  createBuffer: () => WebGLBuffer | null;
  bufferData: ((target: number, data: AllowSharedBufferSource, usage: number) => void) &
    ((target: number, size: number, usage: number) => void);
  bufferSubData: (
    target: number,
    offset: number,
    data: AllowSharedBufferSource,
  ) => void;
  bindBuffer: (target: number, buffer: WebGLBuffer | null) => void;
  deleteBuffer: (buffer: WebGLBuffer | null) => void;
  readonly ARRAY_BUFFER: number;
  readonly STATIC_DRAW: number;
}

/**
 * @returns the data type of series on the GPU: UINT8 for a UINT8 series, and FLOAT32
 * for every other numeric type.
 */
export const glDataType = (series: Series): DataType =>
  series.dataType.equals(DataType.UINT8) ? DataType.UINT8 : DataType.FLOAT32;

/**
 * @returns the value that the GL data of series holds each sample relative to. A bigint
 * series counts from its first sample, so its samples fit a float32.
 */
export const glOffset = (series: Series): numeric.Value => {
  if (!series.dataType.usesBigInt || series.length === 0) return series.sampleOffset;
  return series.at(0, true) as numeric.Value;
};

interface Copy {
  data: Float32Array<ArrayBuffer>;
  /** The number of samples converted into data. */
  copied: number;
}

/**
 * Holds the samples of each series relative to {@link glOffset}, as JS numbers. A
 * bigint series gets a float32 copy, which grows as the series is written and drops
 * when the last reference to the series is released.
 */
export class GLData {
  private readonly copies = new WeakMap<Series, Copy>();

  /** @returns the GL data of series. Every series but a bigint one returns its data. */
  of(series: Series): NumberArray {
    if (!series.dataType.usesBigInt) return series.data as NumberArray;
    let copy = this.copies.get(series);
    if (copy == null) {
      copy = { data: new Float32Array(series.capacity), copied: 0 };
      this.copies.set(series, copy);
      series.onRelease(() => this.copies.delete(series));
    }
    const { length } = series;
    const data = series.data as BigInt64Array | BigUint64Array;
    const base = data[0] ?? 0n;
    for (let i = copy.copied; i < length; i++) copy.data[i] = Number(data[i]! - base);
    copy.copied = length;
    return copy.data.subarray(0, length);
  }
}

interface State {
  buffer: WebGLBuffer | null;
  /** The generation of the context that made the buffer. */
  generation: number;
  /** The number of samples on the GPU. */
  uploaded: number;
  /** Whether the buffer has storage. */
  sized: boolean;
}

/**
 * Buffers series on one WebGL context. A series that is not yet full gets a buffer of
 * its capacity, and each update uploads only the samples written since the last one. A
 * full series gets a buffer of its samples. Every buffer is static, because each sample
 * uploads once. The buffer of a series is deleted when the last reference to the series
 * is released.
 */
export class Buffers {
  /** The context that makes each buffer. */
  readonly gl: BufferGL;
  private readonly generation: () => number;
  private readonly data: GLData;
  private readonly states = new WeakMap<Series, State>();

  /**
   * @param generation - Returns the generation of gl's context. A restore of the
   * context increments it and destroys every buffer made before.
   * @param data - Converts each series to its GL data.
   */
  constructor(gl: BufferGL, generation: () => number, data: GLData) {
    this.gl = gl;
    this.generation = generation;
    this.data = data;
  }

  /**
   * Uploads the samples of series that its buffer does not hold yet. The whole series
   * uploads again when the context was restored after the last upload.
   * @throws if series has a variable length data type.
   */
  update(series: Series): void {
    if (series.dataType.isVariable)
      throw new Error("variable length series cannot be used in WebGL");
    const { gl } = this;
    const generation = this.generation();
    let state = this.states.get(series);
    if (state == null) {
      state = { buffer: null, generation, uploaded: 0, sized: false };
      this.states.set(series, state);
      series.onRelease(() => this.delete(series));
    }
    if (state.generation !== generation) {
      state.buffer = null;
      state.uploaded = 0;
      state.sized = false;
    }
    if (state.buffer == null) {
      state.buffer = gl.createBuffer();
      state.generation = generation;
    }
    const { length, capacity } = series;
    const full = length === capacity;
    if (state.uploaded === length && (state.sized || !full)) return;
    gl.bindBuffer(gl.ARRAY_BUFFER, state.buffer);
    if (!state.sized && full)
      gl.bufferData(gl.ARRAY_BUFFER, this.slice(series, 0, length), gl.STATIC_DRAW);
    else {
      const { density } = glDataType(series);
      if (!state.sized)
        gl.bufferData(
          gl.ARRAY_BUFFER,
          density.size(capacity).valueOf(),
          gl.STATIC_DRAW,
        );
      gl.bufferSubData(
        gl.ARRAY_BUFFER,
        density.size(state.uploaded).valueOf(),
        this.slice(series, state.uploaded, length),
      );
    }
    state.sized = true;
    state.uploaded = length;
  }

  /**
   * @returns the buffer of series.
   * @throws if series has no buffer: {@link update} never ran for it, or its last
   * reference was released after.
   */
  get(series: Series): WebGLBuffer {
    const state = this.states.get(series);
    if (state?.buffer == null) throw new Error("gl buffer not initialized");
    if (state.uploaded !== series.length) console.warn("buffer not updated");
    return state.buffer;
  }

  private delete(series: Series): void {
    const state = this.states.get(series);
    if (state == null) return;
    this.states.delete(series);
    // The restore of the context already destroyed a buffer from an earlier generation.
    if (state.buffer != null && state.generation === this.generation())
      this.gl.deleteBuffer(state.buffer);
  }

  // Returns samples [start, end) as the GL data type. Only a series of another data
  // type allocates.
  private slice(series: Series, start: number, end: number): AllowSharedBufferSource {
    const data = this.data.of(series).subarray(start, end);
    if (series.dataType.usesBigInt || series.dataType.equals(glDataType(series)))
      return data;
    return new Float32Array(data);
  }
}

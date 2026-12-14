// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, type Mock, vi } from "vitest";

import { render } from "@/vis/render";

const viewBytes = (data: AllowSharedBufferSource): Uint8Array =>
  ArrayBuffer.isView(data)
    ? new Uint8Array(data.buffer, data.byteOffset, data.byteLength)
    : new Uint8Array(data);

/** A GL context that keeps the bytes of each buffer in memory. */
class MemoryGL implements render.BufferGL {
  readonly ARRAY_BUFFER = 1;
  readonly STATIC_DRAW = 2;
  readonly DYNAMIC_DRAW = 3;
  generation = 0;
  readonly buffers: Record<number, ArrayBuffer> = {};
  private readonly targets: Record<number, number> = {};
  private counter = 0;

  readonly createBufferMock: Mock<() => void> = vi.fn();
  readonly bufferDataMock: Mock<(t: number, d: unknown, u: number) => void> = vi.fn();
  readonly bufferSubDataMock: Mock<(t: number, o: number, d: unknown) => void> =
    vi.fn();
  readonly bindBufferMock: Mock<(t: number, b: unknown) => void> = vi.fn();
  readonly deleteBufferMock: Mock<(b: unknown) => void> = vi.fn();

  createBuffer(): WebGLBuffer | null {
    this.createBufferMock();
    const key = ++this.counter;
    this.buffers[key] = new ArrayBuffer(0);
    return key as unknown as WebGLBuffer;
  }

  deleteBuffer(buffer: WebGLBuffer | null): void {
    if (buffer != null) delete this.buffers[buffer as number];
    this.deleteBufferMock(buffer);
  }

  bindBuffer(target: number, buffer: WebGLBuffer | null): void {
    this.targets[target] = buffer as number;
    this.bindBufferMock(target, buffer);
  }

  bufferData(target: number, data: AllowSharedBufferSource | number, usage: number) {
    this.buffers[this.targets[target]] =
      typeof data === "number" ? new ArrayBuffer(data) : viewBytes(data).slice().buffer;
    this.bufferDataMock(target, data, usage);
  }

  bufferSubData(target: number, offset: number, data: AllowSharedBufferSource): void {
    new Uint8Array(this.buffers[this.targets[target]]).set(viewBytes(data), offset);
    this.bufferSubDataMock(target, offset, data);
  }

  /** @returns the bytes of buffer. */
  bytes(buffer: WebGLBuffer): ArrayBuffer {
    const bytes = this.buffers[buffer as number];
    if (bytes == null) throw new Error(`no buffer ${String(buffer)}`);
    return bytes;
  }
}

const setup = (): { gl: MemoryGL; buffers: render.Buffers } => {
  const gl = new MemoryGL();
  const buffers = new render.Buffers(gl, () => gl.generation, new render.GLData());
  return { gl, buffers };
};

describe("Buffers", () => {
  describe("update", () => {
    it("should upload a full series to a static buffer", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float32Array([1, 2, 3]));
      buffers.update(series);
      expect(gl.createBufferMock).toHaveBeenCalledOnce();
      expect(gl.bufferDataMock).toHaveBeenCalledOnce();
      expect(gl.bufferDataMock.mock.calls[0][2]).toEqual(gl.STATIC_DRAW);
      expect(gl.bufferSubDataMock).not.toHaveBeenCalled();
      expect(gl.bytes(buffers.get(series))).toEqual(new Float32Array([1, 2, 3]).buffer);
    });

    it("should not upload a full series again", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float32Array([1, 2, 3]));
      buffers.update(series);
      buffers.update(series);
      expect(gl.bufferDataMock).toHaveBeenCalledOnce();
      expect(gl.bindBufferMock).toHaveBeenCalledOnce();
    });

    it("should upload only the samples written since the last update", () => {
      const { gl, buffers } = setup();
      const series = Series.alloc({ capacity: 10, dataType: DataType.FLOAT32 });
      buffers.update(series);
      expect(gl.createBufferMock).toHaveBeenCalledOnce();
      expect(gl.bindBufferMock).not.toHaveBeenCalled();
      series.write(new Series(new Float32Array([1])));
      buffers.update(series);
      expect(gl.bufferDataMock).toHaveBeenCalledOnce();
      expect(gl.bufferDataMock.mock.calls[0]).toEqual([
        gl.ARRAY_BUFFER,
        40,
        gl.DYNAMIC_DRAW,
      ]);
      series.write(new Series(new Float32Array([2, 3])));
      buffers.update(series);
      expect(gl.bufferDataMock).toHaveBeenCalledOnce();
      expect(gl.bufferSubDataMock).toHaveBeenCalledTimes(2);
      expect(gl.bufferSubDataMock.mock.calls[1][1]).toEqual(4);
      const bytes = gl.bytes(buffers.get(series));
      expect(bytes.byteLength).toEqual(40);
      expect(new Float32Array(bytes).subarray(0, 3)).toEqual(
        new Float32Array([1, 2, 3]),
      );
    });

    it("should upload a float64 series as float32", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float64Array([1.5, 2.5, 3.5]));
      buffers.update(series);
      expect(new Float32Array(gl.bytes(buffers.get(series)))).toEqual(
        new Float32Array([1.5, 2.5, 3.5]),
      );
    });

    it("should upload a bigint series relative to its first sample", () => {
      const { gl, buffers } = setup();
      const first = TimeStamp.seconds(1_750_000_000).valueOf();
      const series = new Series({
        data: new BigInt64Array([first, first + 1000n, first + 2000n]),
        dataType: DataType.TIMESTAMP,
      });
      buffers.update(series);
      expect(new Float32Array(gl.bytes(buffers.get(series)))).toEqual(
        new Float32Array([0, 1000, 2000]),
      );
    });

    it("should upload the new samples of a growing bigint series", () => {
      const { gl, buffers } = setup();
      const series = Series.alloc({ capacity: 10, dataType: DataType.INT64 });
      series.write(new Series(new BigInt64Array([100n, 101n])));
      buffers.update(series);
      series.write(new Series(new BigInt64Array([105n])));
      buffers.update(series);
      expect(gl.bufferSubDataMock).toHaveBeenCalledTimes(2);
      expect(gl.bufferSubDataMock.mock.calls[1][1]).toEqual(8);
      expect(new Float32Array(gl.bytes(buffers.get(series))).subarray(0, 3)).toEqual(
        new Float32Array([0, 1, 5]),
      );
    });

    it("should throw for a variable length series", () => {
      const { buffers } = setup();
      expect(() => buffers.update(new Series(["a", "b"]))).toThrow(
        "variable length series cannot be used in WebGL",
      );
    });

    it("should keep a separate buffer for each series", () => {
      const { buffers } = setup();
      const a = new Series(new Float32Array([1]));
      const b = new Series(new Float32Array([2]));
      buffers.update(a);
      buffers.update(b);
      expect(buffers.get(a)).not.toEqual(buffers.get(b));
    });
  });

  describe("after the context is restored", () => {
    it("should upload every written sample to a new buffer", () => {
      const { gl, buffers } = setup();
      const series = Series.alloc({ capacity: 4, dataType: DataType.FLOAT32 });
      series.write(new Series(new Float32Array([1, 2])));
      buffers.update(series);
      const lost = buffers.get(series);
      gl.generation++;
      buffers.update(series);
      expect(gl.createBufferMock).toHaveBeenCalledTimes(2);
      expect(buffers.get(series)).not.toEqual(lost);
      expect(new Float32Array(gl.bytes(buffers.get(series)))).toEqual(
        new Float32Array([1, 2, 0, 0]),
      );
    });

    it("should not delete a buffer made before the restore", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float32Array([1, 2, 3]));
      series.acquire();
      buffers.update(series);
      gl.generation++;
      series.release();
      expect(gl.deleteBufferMock).not.toHaveBeenCalled();
      expect(() => buffers.get(series)).toThrow("gl buffer not initialized");
    });
  });

  describe("release", () => {
    it("should delete the buffer when the last reference is released", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float32Array([1, 2, 3]));
      series.acquire();
      series.acquire();
      buffers.update(series);
      series.release();
      expect(gl.deleteBufferMock).not.toHaveBeenCalled();
      series.release();
      expect(gl.deleteBufferMock).toHaveBeenCalledOnce();
      expect(Object.keys(gl.buffers)).toHaveLength(0);
      expect(() => buffers.get(series)).toThrow("gl buffer not initialized");
    });

    it("should make a new buffer for a series acquired again", () => {
      const { gl, buffers } = setup();
      const series = new Series(new Float32Array([1, 2, 3]));
      series.acquire();
      buffers.update(series);
      series.release();
      series.acquire();
      buffers.update(series);
      expect(gl.createBufferMock).toHaveBeenCalledTimes(2);
      expect(gl.bytes(buffers.get(series)).byteLength).toEqual(12);
    });
  });

  describe("get", () => {
    it("should throw for a series that was never updated", () => {
      const { buffers } = setup();
      expect(() => buffers.get(new Series(new Float32Array([1])))).toThrow(
        "gl buffer not initialized",
      );
    });
  });
});

describe("glDataType", () => {
  it("should be UINT8 for a UINT8 series", () => {
    expect(render.glDataType(new Series(new Uint8Array([1])))).toEqual(DataType.UINT8);
  });

  it("should be FLOAT32 for every other numeric series", () => {
    [DataType.FLOAT64, DataType.INT16, DataType.BOOLEAN, DataType.INT64].forEach(
      (dataType) =>
        expect(render.glDataType(new Series({ data: [1], dataType }))).toEqual(
          DataType.FLOAT32,
        ),
    );
  });
});

describe("glOffset", () => {
  it("should be the sample offset of a series that does not use bigints", () => {
    const series = new Series({ data: new Int32Array([1, 2]), sampleOffset: 3 });
    expect(render.glOffset(series)).toEqual(3);
  });

  it("should be the first sample of a bigint series", () => {
    expect(render.glOffset(new Series(new BigUint64Array([7n, 9n])))).toEqual(7n);
  });

  it("should add the sample offset of a bigint series", () => {
    const series = new Series({ data: new BigInt64Array([7n, 9n]), sampleOffset: 3n });
    expect(render.glOffset(series)).toEqual(10n);
  });

  it("should be the sample offset of an empty bigint series", () => {
    const series = Series.alloc({ capacity: 2, dataType: DataType.INT64 });
    expect(render.glOffset(series)).toEqual(0);
  });
});

describe("GLData", () => {
  it("should return the data of a series that does not use bigints", () => {
    const series = new Series(new Int32Array([1, 2]));
    expect(new render.GLData().of(series)).toBe(series.data);
  });

  it("should return a float32 copy of a bigint series", () => {
    const series = new Series(new BigUint64Array([7n, 9n]));
    expect(new render.GLData().of(series)).toEqual(new Float32Array([0, 2]));
  });

  it("should grow the copy as the series is written", () => {
    const data = new render.GLData();
    const series = Series.alloc({ capacity: 4, dataType: DataType.INT64 });
    series.write(new Series(new BigInt64Array([7n])));
    expect(data.of(series)).toEqual(new Float32Array([0]));
    series.write(new Series(new BigInt64Array([9n, 12n])));
    expect(data.of(series)).toEqual(new Float32Array([0, 2, 5]));
  });

  it("should keep the copy until the last reference is released", () => {
    const data = new render.GLData();
    const series = new Series(new BigInt64Array([7n, 9n]));
    series.acquire();
    const copy = data.of(series).buffer;
    expect(data.of(series).buffer).toBe(copy);
    series.release();
    expect(data.of(series).buffer).not.toBe(copy);
  });
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { array } from "@/array";
import { binary } from "@/binary";
import type { destructor } from "@/destructor";
import { id } from "@/id";
import { math } from "@/math";
import type { numeric } from "@/numeric";
import { primitive } from "@/primitive";
import { bounds } from "@/spatial";
import { strings } from "@/strings";
import { type CrudeDataType, DataType } from "@/telem/dataType";
import { Size } from "@/telem/size";
import { type CrudeTimeStamp, TimeRange, TimeSpan, TimeStamp } from "@/telem/time";
import type { TypedArray } from "@/telem/typedArray";
import type { TelemValue } from "@/telem/value";
import { uuid } from "@/uuid";
import { zod } from "@/zod";

/** A condensed set of information describing the layout of a series. */
export interface SeriesDigest {
  key: string;
  dataType: string;
  sampleOffset: numeric.Value;
  alignment: {
    lower: AlignmentDigest;
    upper: AlignmentDigest;
    multiple: bigint;
  };
  timeRange?: string;
  length: number;
  capacity: number;
}

interface BaseSeriesParams {
  dataType?: CrudeDataType;
  timeRange?: TimeRange;
  sampleOffset?: numeric.Value;
  alignment?: bigint;
  alignmentMultiple?: bigint;
  clock?: number;
  unitKey?: number;
  unit?: string;
  targetUnit?: string;
  scope?: symbol;
  key?: string;
}

/**
 * A value or set of values that a series can be constructed from. For a STRING, JSON,
 * or BYTES series, a Uint8Array or an ArrayBuffer holds samples that are already
 * encoded, each after its length as a little-endian uint32. To give one BYTES sample,
 * wrap it in a list: `[sample]`.
 */
export type CrudeSeries =
  | Series
  | ArrayBuffer
  | TypedArray
  | string[]
  | number[]
  | boolean[]
  | unknown[]
  | TimeStamp[]
  | Date[]
  | TelemValue;

/** Arguments for constructing a {@link Series}. */
export interface SeriesParams extends BaseSeriesParams {
  data?: CrudeSeries | null;
  /**
   * True when data comes from the Core or from another series, so the constructor does
   * not scan an encoded variable length buffer to check it.
   * @default false
   */
  trusted?: boolean;
}

// A UUID sample spans several elements of its typed array. Variable types count bytes.
const elementsPerSample = (dt: DataType): number =>
  dt.isVariable ? 1 : dt.density.valueOf() / dt.Array.BYTES_PER_ELEMENT;

/** Arguments for allocating a {@link Series} with a given capacity and data type. */
interface SeriesAllocParams extends BaseSeriesParams {
  capacity: number;
  dataType: CrudeDataType;
}

const FULL_BUFFER = -1;
const EMPTY_RANGES: readonly bounds.Bounds[] = [];
/** Samples summarized per cached min/max block in boundsFor. */
const BOUNDS_BLOCK_SIZE = 4096;

const stringArrayZ = z.string().transform((s) => binary.decodeBase64(s).buffer);

const nullArrayZ = z
  .union([z.null(), z.undefined()])
  .transform(() => new Uint8Array().buffer);

const UINT32_SIZE = 4;

const decoder = new TextDecoder();

type JSType = "string" | "number" | "bigint" | "boolean";

// A sample of these types is a Uint8Array.
const isBinary = (dt: DataType): boolean => dt.matches(DataType.BYTES, DataType.VIDEO);

const checkAsType = (jsType: JSType, dataType: DataType) => {
  if (jsType === "string" && isBinary(dataType))
    throw new Error(`cannot convert series of type ${dataType.toString()} to string`);
  if (jsType === "number" && !dataType.isNumeric)
    throw new Error(`cannot convert series of type ${dataType.toString()} to number`);
  if (jsType === "bigint" && !dataType.usesBigInt)
    throw new Error(`cannot convert series of type ${dataType.toString()} to bigint`);
  if (jsType === "boolean" && !dataType.equals(DataType.BOOLEAN))
    throw new Error(`cannot convert series of type ${dataType.toString()} to boolean`);
};

const SERIES_DISCRIMINATOR = "sy_x_telem_series";

// Checks the tag instead of instanceof, which fails for an ArrayBuffer from another
// realm, such as the buffer of a BigInt64Array under jsdom.
const isArrayBuffer = (value: unknown): value is ArrayBuffer =>
  Object.prototype.toString.call(value) === "[object ArrayBuffer]";

const isUint8Array = (value: unknown): value is Uint8Array<ArrayBuffer> =>
  Object.prototype.toString.call(value) === "[object Uint8Array]";

/** @throws RangeError when the length prefixes do not cover the bytes exactly. */
const checkEncoding = (dataType: DataType, data: ArrayBuffer | TypedArray): void => {
  const { byteLength } = data;
  const view = isArrayBuffer(data)
    ? new DataView(data)
    : new DataView(data.buffer, data.byteOffset, byteLength);
  let offset = 0;
  while (offset + UINT32_SIZE <= byteLength)
    offset += UINT32_SIZE + view.getUint32(offset, true);
  if (offset !== byteLength)
    throw new RangeError(
      `cannot construct a ${dataType.toString()} Series from ${byteLength} bytes: the length prefixes of the samples do not cover the bytes exactly`,
    );
};

/** Joins the samples into one buffer, each after its length as a uint32. */
const encodeVariable = (samples: Uint8Array[]): ArrayBuffer => {
  const totalBytes = samples.reduce((acc, e) => acc + UINT32_SIZE + e.byteLength, 0);
  const buf = new ArrayBuffer(totalBytes);
  const view = new DataView(buf);
  const bytes = new Uint8Array(buf);
  let offset = 0;
  for (const e of samples) {
    view.setUint32(offset, e.byteLength, true);
    offset += UINT32_SIZE;
    bytes.set(e, offset);
    offset += e.byteLength;
  }
  return buf;
};

/**
 * Series is a strongly typed array of telemetry samples backed by an underlying binary
 * buffer.
 */
export class Series<T extends TelemValue = TelemValue> {
  /**
   * A unique identifier for the series. If specified by the user, it is their
   * responsibility to ensure that it is unique. If not specified, a new ID will be
   * generated.
   */
  key: string;
  /** Identifies series instances even when bundlers mangle the class name. */
  discriminator: string = SERIES_DISCRIMINATOR;
  /** The data type of the series. */
  readonly dataType: DataType;
  /**
   * A sample offset that can be used to shift the values of all samples upwards or
   * downwards. Useful to convert series to lower precision data types while preserving
   * the relative range of actual values.
   */
  sampleOffset: numeric.Value;
  /** The underlying data. A typed array always matches the data type. */
  private readonly _data: ArrayBuffer | TypedArray;
  /** The time range occupied by the series' data. */
  readonly timeRange: TimeRange = TimeRange.ZERO;
  /**
   * Alignment defines the location of the series relative to other series in a logical
   * group. Useful for defining the position of the series within a channel's data.
   */
  readonly alignment: bigint = 0n;
  /**
   * Alignment multiple defines the number of alignment steps taken per sample. This is
   * useful for when the samples in a series represent a partial view of the raw data
   * i.e. decimation or averaging.
   */
  readonly alignmentMultiple: bigint = 1n;
  /** The key of the clock that timed the samples. Zero means no clock. */
  readonly clock: number = 0;
  /**
   * The key of the unit of the samples, among the units of their channel. Zero is the
   * unit of samples from before their channel had one.
   */
  readonly unitKey: number = 0;
  /** The unit of the samples, such as psi. Empty means no unit. No payload holds it. */
  unit: string = "";
  /**
   * The unit that a read asked for, set only when the samples do not convert to it. No
   * payload holds it.
   */
  targetUnit?: string;
  /**
   * Names the frame that the alignments hold in. Undefined when they name the same
   * samples in every frame. No payload holds it.
   */
  scope?: symbol;
  private cachedMin?: numeric.Value;
  private cachedMax?: numeric.Value;
  /** Cached per-block minimums for boundsFor. Blocks are append-only. */
  private blockMins?: number[];
  /** Cached per-block maximums for boundsFor. Blocks are append-only. */
  private blockMaxs?: number[];
  /** Cached index ranges of non-finite samples, scanned up to nonFiniteScanned. */
  private nonFinite?: bounds.Bounds[];
  private nonFiniteScanned: number = 0;
  private writePos: number = FULL_BUFFER;
  /** Tracks the number of entities currently using this array. */
  private _refCount: number = 0;
  /** Called once when the last reference is released. */
  private releaseHandlers?: Set<() => void>;
  /** Caches the length of the array for variable length data types. */
  private cachedLength?: number;
  /** Caches the indexes of the array for variable length data types. */
  private _cachedIndexes?: number[];
  /** Caches the full typed-array view of the backing store. */
  private cachedUnderlyingView?: TypedArray;
  /** Caches the partial view returned by data while the series is filling. */
  private cachedDataView?: TypedArray;
  /** The write position cachedDataView was built at. */
  private cachedDataViewWritePos: number = FULL_BUFFER;
  /** Caches alignmentBounds, which only change with the write position. */
  private cachedAlignmentBounds?: bounds.Bounds<bigint>;
  /** The write position cachedAlignmentBounds was built at. */
  private cachedAlignmentBoundsWritePos: number = FULL_BUFFER;

  /** Validates a value that the Series constructor accepts. */
  static readonly crudeZ = z.object({
    timeRange: TimeRange.z.optional(),
    dataType: DataType.z,
    alignment: z.coerce.bigint().optional(),
    alignmentMultiple: z.coerce.bigint().optional(),
    clock: z.number().optional(),
    unitKey: z.number().optional(),
    data: z
      .union([
        stringArrayZ,
        nullArrayZ,
        z.instanceof(ArrayBuffer),
        z.instanceof(Uint8Array).transform((b) => b.slice().buffer),
      ])
      .default(() => new Uint8Array().buffer),
  });

  /** Validates and constructs a series from its crude representation. */
  static readonly z = Series.crudeZ.transform((props) => new Series(props));
  /**
   * Constructs a series from a {@link SeriesParams} object or a crude value: a typed
   * array, a JS array of numbers, strings, byte arrays, or objects, a single value, an
   * ArrayBuffer, or another Series (whose properties are copied). See
   * {@link CrudeSeries} for how to give one BYTES sample.
   *
   * @example new Series(new Float32Array([1, 2, 3]))
   * @example new Series({ data: [1, 2, 3], dataType: DataType.FLOAT32 })
   * @example new Series({ data: buf, timeRange: new TimeRange(1, 2), alignment: 1n })
   *
   * @throws Error when the data type is neither given nor inferable, which is the case
   * for an ArrayBuffer and for an empty JS array.
   * @throws RangeError when an ArrayBuffer's byte length is not a multiple of the
   * data type's density, or when the length prefixes of an encoded variable length
   * buffer do not cover its bytes exactly.
   * @throws TypeError when the data type is UUID and a string sample is not a valid
   * UUID, or when the data type is BYTES or VIDEO and a sample is not a Uint8Array.
   */
  constructor(props: SeriesParams | CrudeSeries) {
    if (isCrudeSeries(props)) props = { data: props };
    props.data ??= [];
    const {
      dataType,
      timeRange,
      sampleOffset = 0,
      alignment = 0n,
      alignmentMultiple = 1n,
      clock = 0,
      unitKey = 0,
      unit = "",
      targetUnit,
      scope,
      key = id.create(),
      data,
      trusted = false,
    } = props;
    if (isSeries(data)) {
      const data_ = data;
      this.key = data_.key;
      this.dataType = data_.dataType;
      this.sampleOffset = data_.sampleOffset;
      this._data = data_._data;
      this.timeRange = data_.timeRange;
      this.alignment = data_.alignment;
      this.alignmentMultiple = data_.alignmentMultiple;
      this.clock = data_.clock;
      this.unitKey = data_.unitKey;
      this.unit = data_.unit;
      this.targetUnit = data_.targetUnit;
      this.scope = data_.scope;
      this.cachedMin = data_.cachedMin;
      this.cachedMax = data_.cachedMax;
      this.writePos = data_.writePos;
      this._refCount = data_._refCount;
      this.cachedLength = data_.cachedLength;
      return;
    }
    const isSingle = isTelemValue(data);
    const isArray = Array.isArray(data);

    if (dataType != null) this.dataType = new DataType(dataType);
    else if (isArrayBuffer(data))
      throw new Error(
        "cannot infer data type from an ArrayBuffer instance when constructing a Series. Please provide a data type.",
      );
    else if (isArray || isSingle) {
      let first: TelemValue | unknown = data;
      if (!isSingle) {
        if (data.length === 0)
          throw new Error(
            "cannot infer data type from a zero length JS array when constructing a Series. Please provide a data type.",
          );
        first = data[0];
      }
      if (typeof first === "string") this.dataType = DataType.STRING;
      else if (typeof first === "number") this.dataType = DataType.FLOAT64;
      else if (typeof first === "bigint") this.dataType = DataType.INT64;
      else if (typeof first === "boolean") this.dataType = DataType.BOOLEAN;
      else if (
        first instanceof TimeStamp ||
        first instanceof Date ||
        first instanceof TimeSpan
      )
        this.dataType = DataType.TIMESTAMP;
      else if (isUint8Array(first)) this.dataType = DataType.BYTES;
      else if (typeof first === "object") this.dataType = DataType.JSON;
      else
        throw new Error(
          `cannot infer data type of ${typeof first} when constructing a Series from a JS array`,
        );
    } else this.dataType = new DataType(data);

    if (isArrayBuffer(data)) {
      const density = this.dataType.density.valueOf();
      if (density > 0 && data.byteLength % density !== 0)
        throw new RangeError(
          `cannot construct a ${this.dataType.toString()} Series from ${data.byteLength} bytes: the byte length is not a multiple of the density ${density}`,
        );
      if (!trusted && this.dataType.isVariable) checkEncoding(this.dataType, data);
      this._data = data;
    } else if (data instanceof this.dataType.Array) {
      const variable = this.dataType.isVariable;
      if (!trusted && variable) checkEncoding(this.dataType, data);
      // Variable-length readers scan the buffer from byte zero. A Node Buffer's slice
      // is a view, so the copy slices a plain Uint8Array.
      this._data =
        variable && data.byteOffset > 0
          ? new Uint8Array(data.buffer, data.byteOffset, data.byteLength).slice()
          : data;
    } else if (isArray && data.length === 0)
      this._data = new this.dataType.Array([]).buffer;
    else {
      let data_ = isSingle
        ? [data]
        : isArray
          ? data
          : Array.from<number | bigint>(data);
      let first = data_[0];
      if (
        first instanceof TimeStamp ||
        first instanceof Date ||
        first instanceof TimeSpan
      ) {
        data_ = data_.map((v) => new TimeStamp(v as CrudeTimeStamp).valueOf());
        first = data_[0];
      }
      if (this.dataType.equals(DataType.STRING)) {
        this.cachedLength = data_.length;
        this._data = encodeVariable(
          (data_ as string[]).map((s) => new TextEncoder().encode(s)),
        );
      } else if (this.dataType.equals(DataType.JSON)) {
        this.cachedLength = data_.length;
        this._data = encodeVariable(
          data_.map((d) => new TextEncoder().encode(binary.stringifyJSON(d))),
        );
      } else if (isBinary(this.dataType)) {
        const samples = data_.filter(isUint8Array);
        if (samples.length !== data_.length)
          throw new TypeError(
            `a ${this.dataType.toString()} series accepts only Uint8Array samples`,
          );
        this.cachedLength = samples.length;
        this._data = encodeVariable(samples);
      } else if (this.dataType.equals(DataType.UUID) && typeof first === "string") {
        const density = this.dataType.density.valueOf();
        const bytes = new Uint8Array(data_.length * density);
        for (let i = 0; i < data_.length; i++)
          bytes.set(uuid.toBytes(data_[i] as string), i * density);
        this._data = bytes.buffer;
      } else if (this.dataType.equals(DataType.BOOLEAN)) {
        const bytes = new Uint8Array(data_.length);
        for (let i = 0; i < data_.length; i++) bytes[i] = data_[i] ? 1 : 0;
        this._data = bytes.buffer;
      } else if (this.dataType.usesBigInt && typeof first === "number")
        this._data = new this.dataType.Array(
          data_.map((v) => BigInt(Math.round(v as number))),
        ).buffer;
      else if (!this.dataType.usesBigInt && typeof first === "bigint")
        this._data = new this.dataType.Array(
          data_.map(Number) as number[] & bigint[],
        ).buffer;
      else this._data = new this.dataType.Array(data_ as number[] & bigint[]).buffer;
    }

    this.key = key;
    this.alignment = alignment;
    this.alignmentMultiple = alignmentMultiple;
    this.clock = clock;
    this.unitKey = unitKey;
    this.unit = unit;
    this.targetUnit = targetUnit;
    this.scope = scope;
    this.sampleOffset = sampleOffset;
    this.timeRange = timeRange ?? TimeRange.ZERO;
  }

  /**
   * Allocates a new series with a given capacity and data type.
   * @param args.capacity - the capacity of the series in samples. If the data type is
   * of variable density (i.e. JSON, STRING, BYTES, VIDEO), this is the capacity in
   * bytes.
   * @param args.rest - the rest of the arguments to pass to the series constructor.
   */
  static alloc({ capacity, dataType, ...rest }: SeriesAllocParams): Series {
    if (capacity === 0)
      throw new Error("[Series] - cannot allocate an array of length 0");
    const dt = new DataType(dataType);
    const data = new dt.Array(capacity * elementsPerSample(dt));
    const arr = new Series({ data: data.buffer, dataType, trusted: true, ...rest });
    arr.writePos = 0;
    return arr;
  }

  /**
   * @returns the number of references to this series i.e. the number of times this
   * series has been acquired (by calling acquire) and not released (by calling
   * release).
   */
  get refCount(): number {
    return this._refCount;
  }

  /** Acquires a reference to this series. */
  acquire(): void {
    this._refCount++;
  }

  /**
   * Releases a reference to this series. When the reference count reaches 0, the series
   * calls each handler given to {@link onRelease}.
   */
  release(): void {
    this._refCount--;
    if (this.refCount === 0) {
      const handlers = this.releaseHandlers;
      this.releaseHandlers = undefined;
      for (const f of handlers ?? []) f();
    } else if (this.refCount < 0)
      console.warn("cannot release a series with a negative reference count");
  }

  /**
   * Calls f once, when the next release drops the reference count to 0. Use it to free
   * resources made for the series, such as a GPU buffer.
   * @returns a function that stops the call.
   */
  onRelease(f: () => void): destructor.Destructor {
    this.releaseHandlers ??= new Set();
    this.releaseHandlers.add(f);
    return () => {
      this.releaseHandlers?.delete(f);
    };
  }

  /**
   * @param other - the series to write to this series. The data type of the series
   * written must be the same as the data type of the series being written to.
   * @returns the number of samples written. If the entire series fits, this value is
   * equal to the length of the series being written.
   */
  write(other: Series): number {
    if (!other.dataType.equals(this.dataType))
      throw new Error("buffer must be of the same type as this array");
    if (this.dataType.isVariable) return this.writeVariable(other);
    return this.writeFixed(other);
  }

  private writeVariable(other: Series): number {
    if (this.writePos === FULL_BUFFER) return 0;
    const available = this.byteCapacity.valueOf() - this.writePos;
    const otherBuf = other.buffer;
    const otherByteLen = other.byteLength.valueOf();
    const view = new DataView(otherBuf);
    const indexes = this.variableIndexes;
    let offset = 0;
    let samplesWritten = 0;
    while (offset + UINT32_SIZE <= otherByteLen) {
      const sampleLen = view.getUint32(offset, true);
      const recordSize = UINT32_SIZE + sampleLen;
      if (offset + recordSize > available) break;
      indexes.push(this.writePos + offset + UINT32_SIZE);
      offset += recordSize;
      samplesWritten++;
    }
    if (offset === 0) return 0;
    const toWrite = other.subBytes(0, offset);
    this.writeToUnderlyingData(toWrite);
    this.writePos += offset;
    this.cachedLength = indexes.length;
    return samplesWritten;
  }

  private writeFixed(other: Series): number {
    if (this.writePos === FULL_BUFFER) return 0;
    const available = this.capacity - this.writePos;
    const toWrite = other.sub(0, available);
    this.writeToUnderlyingData(toWrite);
    this.cachedLength = undefined;
    this.maybeRecomputeMinMax(toWrite);
    this.writePos += toWrite.length;
    return toWrite.length;
  }

  private writeToUnderlyingData(data: Series) {
    this.underlyingData.set(
      data.data as unknown as ArrayLike<bigint> & ArrayLike<number>,
      this.writePos * elementsPerSample(this.dataType),
    );
  }

  /** @returns the underlying buffer backing this array. */
  get buffer(): ArrayBuffer {
    return this.underlyingData.buffer;
  }

  // The backing store and data type never change after construction, so the view is
  // cached. The check of the store's tag allocates a string, so it runs only here.
  private get underlyingData(): TypedArray {
    return (this.cachedUnderlyingView ??= isArrayBuffer(this._data)
      ? new this.dataType.Array(this._data)
      : this._data);
  }

  /**
   * @returns the series data as a typed array. A series that is not full returns a view
   * up to the write position.
   */
  get data(): TypedArray {
    if (this.writePos === FULL_BUFFER) return this.underlyingData;
    let view = this.cachedDataView;
    if (view == null || this.cachedDataViewWritePos !== this.writePos) {
      const length = this.writePos * elementsPerSample(this.dataType);
      view = this.underlyingData.subarray(0, length);
      this.cachedDataView = view;
      this.cachedDataViewWritePos = this.writePos;
    }
    return view;
  }

  /**
   * Returns an array of the values in the series as strings. For variable length data
   * types (like STRING or JSON), this decodes the underlying buffer. A byte of a BYTES
   * sample that is not valid UTF-8 becomes U+FFFD.
   * @returns An array of string representations of the series values.
   */
  toStrings(): string[] {
    if (this.dataType.isVariable) {
      const decoder = new TextDecoder();
      return this.toBytes().map((sample) => decoder.decode(sample));
    }
    return Array.from(this).map((d) => d.toString());
  }

  /**
   * Returns the bytes of each sample of a variable length series, such as STRING or
   * JSON. The arrays are views of the series, so do not change them.
   * @throws {Error} if the samples have a fixed length.
   */
  toBytes(): Uint8Array[] {
    if (!this.dataType.isVariable)
      throw new Error(`cannot read a ${this.dataType.toString()} series as bytes`);
    const result: Uint8Array[] = [];
    const buf = this.buffer;
    const byteLen = this.byteLength.valueOf();
    const view = new DataView(buf);
    let offset = 0;
    while (offset + UINT32_SIZE <= byteLen) {
      const len = view.getUint32(offset, true);
      offset += UINT32_SIZE;
      result.push(new Uint8Array(buf, offset, len));
      offset += len;
    }
    return result;
  }

  /**
   * Parses a JSON series into an array of values using the provided zod schema. The
   * schema reads the keys of each sample as they are stored.
   * @throws Error if the series does not have a data type of JSON.
   * @returns An array of values parsed from the JSON series.
   */
  parseJSON<Z extends z.ZodType>(schema: Z): Array<z.infer<Z>> {
    if (!this.dataType.equals(DataType.JSON))
      throw new Error("cannot parse non-JSON series as JSON");
    return this.toStrings().map((s) => zod.parse(schema, JSON.parse(s)));
  }

  /** @returns the size of the underlying buffer in bytes. */
  get byteCapacity(): Size {
    return new Size(this.underlyingData.byteLength);
  }

  /**
   * @returns the number of samples the series can hold. For variable length data
   * types, this is the capacity in bytes.
   */
  get capacity(): number {
    if (this.dataType.isVariable) return this.byteCapacity.valueOf();
    return this.dataType.density.length(this.byteCapacity);
  }

  /**
   * @returns the length of the series in bytes. For variable length data types, this
   * is the number of bytes used.
   */
  get byteLength(): Size {
    if (this.writePos === FULL_BUFFER) return this.byteCapacity;
    if (this.dataType.isVariable) return new Size(this.writePos);
    return this.dataType.density.size(this.writePos);
  }

  /**
   * @returns the number of samples in the series. For variable length data types, this
   * is calculated by scanning uint32 length prefixes.
   */
  get length(): number {
    if (this.cachedLength != null) return this.cachedLength;
    if (this.dataType.isVariable) return this.variableIndexes.length;
    if (this.writePos === FULL_BUFFER)
      return this.byteCapacity.valueOf() / this.dataType.density.valueOf();
    return this.writePos;
  }

  // The byte offset of each sample's data, after its length prefix. Built once, then
  // extended by each write, so a read of one sample does not scan the buffer.
  private get variableIndexes(): number[] {
    if (this._cachedIndexes != null) return this._cachedIndexes;
    if (!this.dataType.isVariable)
      throw new Error("cannot calculate length of a non-variable length data type");
    const indexes: number[] = [];
    const byteLen = this.byteLength.valueOf();
    const view = new DataView(this.buffer);
    let offset = 0;
    while (offset + UINT32_SIZE <= byteLen) {
      offset += UINT32_SIZE;
      indexes.push(offset);
      offset += view.getUint32(offset - UINT32_SIZE, true);
    }
    this._cachedIndexes = indexes;
    this.cachedLength = indexes.length;
    return indexes;
  }

  /**
   * Creates a new array with a different data type.
   * @param sampleOffset - an offset to apply to each sample. This can help with
   * precision issues when converting between data types. The conversion copies the
   * whole underlying array.
   */
  convert(target: DataType, sampleOffset: numeric.Value = 0): Series {
    if (this.dataType.equals(target)) return this;
    const data = new target.Array(this.length);
    // Indexed loops over typed arrays run several times faster than for...of. Each
    // index in this file stays below the length of the array it reads.
    for (let i = 0; i < this.length; i++)
      data[i] = convertDataType(this.dataType, target, this.data[i]!, sampleOffset);
    return new Series({
      data: data.buffer,
      dataType: target,
      timeRange: this.timeRange,
      sampleOffset,
      alignment: this.alignment,
      alignmentMultiple: this.alignmentMultiple,
      clock: this.clock,
      unitKey: this.unitKey,
      unit: this.unit,
      targetUnit: this.targetUnit,
      scope: this.scope,
    });
  }

  private calcRawMax(): numeric.Value {
    if (this.length === 0) return -Infinity;
    if (this.dataType.equals(DataType.TIMESTAMP))
      this.cachedMax = this.data.at(-1) ?? -Infinity;
    else if (this.dataType.usesBigInt) {
      const d = this.data as BigInt64Array;
      this.cachedMax = d.reduce((a, b) => (a > b ? a : b));
    } else {
      const d = this.data as Float64Array;
      let max = -Infinity;
      for (let i = 0; i < d.length; i++) {
        const v = d[i]!;
        if (v > max && v < Infinity) max = v;
      }
      this.cachedMax = max;
    }
    return this.cachedMax;
  }

  /** @returns the maximum finite value in the array. */
  get max(): numeric.Value {
    return this.calcMax();
  }

  private calcMax(): numeric.Value {
    if (this.dataType.isVariable)
      throw new Error("cannot calculate maximum on a variable length data type");
    if (this.writePos === 0) return -Infinity;
    this.cachedMax ??= this.calcRawMax();
    return this.applyOffset(this.cachedMax);
  }

  private calcRawMin(): numeric.Value {
    if (this.length === 0) return Infinity;
    if (this.dataType.equals(DataType.TIMESTAMP))
      this.cachedMin = this.data[0] ?? Infinity;
    else if (this.dataType.usesBigInt) {
      const d = this.data as BigInt64Array;
      this.cachedMin = d.reduce((a, b) => (a < b ? a : b));
    } else {
      const d = this.data as Float64Array;
      let min = Infinity;
      for (let i = 0; i < d.length; i++) {
        const v = d[i]!;
        if (v < min && v > -Infinity) min = v;
      }
      this.cachedMin = min;
    }
    return this.cachedMin;
  }

  /** @returns the minimum finite value in the array. */
  get min(): numeric.Value {
    return this.calcMin();
  }

  private calcMin(): numeric.Value {
    if (this.dataType.isVariable)
      throw new Error("cannot calculate minimum on a variable length data type");
    if (this.writePos === 0) return Infinity;
    this.cachedMin ??= this.calcRawMin();
    return this.applyOffset(this.cachedMin);
  }

  /** @returns the bounds of the finite samples in the series. */
  get bounds(): bounds.Bounds {
    return bounds.construct(Number(this.min), Number(this.max), { makeValid: false });
  }

  /**
   * @returns the ascending, disjoint [lower, upper) index ranges of the NaN and
   * ±Infinity samples in the series.
   */
  get nonFiniteRanges(): readonly Readonly<bounds.Bounds>[] {
    if (!this.dataType.isFloat) return EMPTY_RANGES;
    const ranges = (this.nonFinite ??= []);
    const { data } = this;
    for (let i = this.nonFiniteScanned; i < data.length; i++) {
      if (Number.isFinite(data[i])) continue;
      const last = ranges.at(-1);
      if (last?.upper === i) last.upper = i + 1;
      else ranges.push({ lower: i, upper: i + 1 });
    }
    this.nonFiniteScanned = data.length;
    return ranges;
  }

  /**
   * @returns the bounds of the finite samples in the index range [start, end), clamped
   * to the series length. The result is invalid (lower > upper) when the range is
   * empty. Repeated queries are cheap: min/max summaries are cached per completed
   * block, and only partial edge blocks are rescanned.
   * @param start - the inclusive start index of the range.
   * @param end - the exclusive end index of the range.
   * @throws {Error} on variable length data types.
   */
  boundsFor(start: number, end: number): bounds.Bounds {
    if (this.dataType.isVariable)
      throw new Error("cannot calculate bounds on a variable length data type");
    const lo = Math.max(0, start);
    const hi = Math.min(this.length, end);
    if (lo === 0 && hi === this.length && hi > 0) return this.bounds;
    // Casting monomorphizes the scans; bigint elements still compare correctly and
    // are converted once at the end. Same trick as calcRawMax.
    const d = this.data as Float64Array;
    const mins = (this.blockMins ??= []);
    const maxs = (this.blockMaxs ??= []);
    const complete = Math.floor(this.length / BOUNDS_BLOCK_SIZE);
    for (let b = mins.length; b < complete; b++) {
      let min = Infinity;
      let max = -Infinity;
      const blockEnd = (b + 1) * BOUNDS_BLOCK_SIZE;
      for (let i = b * BOUNDS_BLOCK_SIZE; i < blockEnd; i++) {
        const v = d[i]!;
        if (v < min && v > -Infinity) min = v;
        if (v > max && v < Infinity) max = v;
      }
      mins.push(Number(min));
      maxs.push(Number(max));
    }
    let lower = Infinity;
    let upper = -Infinity;
    let i = lo;
    while (i < hi) {
      const block = Math.floor(i / BOUNDS_BLOCK_SIZE);
      const blockEnd = (block + 1) * BOUNDS_BLOCK_SIZE;
      const aligned = i === block * BOUNDS_BLOCK_SIZE;
      if (aligned && blockEnd <= hi && block < mins.length) {
        if (mins[block]! < lower) lower = mins[block]!;
        if (maxs[block]! > upper) upper = maxs[block]!;
        i = blockEnd;
        continue;
      }
      const stop = Math.min(hi, blockEnd);
      for (; i < stop; i++) {
        const v = d[i]!;
        if (v < lower && v > -Infinity) lower = v;
        if (v > upper && v < Infinity) upper = v;
      }
    }
    const offset = Number(this.sampleOffset);
    return { lower: Number(lower) + offset, upper: Number(upper) + offset };
  }

  private maybeRecomputeMinMax(update: Series): void {
    if (this.cachedMin != null) {
      const min = update.cachedMin ?? update.calcRawMin();
      if (min < this.cachedMin) this.cachedMin = min;
    }
    if (this.cachedMax != null) {
      const max = update.cachedMax ?? update.calcRawMax();
      if (max > this.cachedMax) this.cachedMax = max;
    }
  }

  /**
   * @returns the value at the given alignment.
   * @param required - throws an error if the value is not found.
   */
  atAlignment(alignment: bigint, required: true): T;

  /**
   * @returns the value at the given alignment.
   * @param required - throws an error if the value is not found.
   */
  atAlignment(alignment: bigint, required?: false): T | undefined;

  atAlignment(alignment: bigint, required?: boolean): T | undefined {
    const offset = alignment - this.alignment;
    const index = offset < 0n ? -1 : Number(offset / this.alignmentMultiple);
    if (index < 0 || index >= this.length) {
      if (required === true) throw new Error(`[series] - no value at index ${index}`);
      return undefined;
    }
    return this.at(index, required as true);
  }

  /**
   * @returns the value at the given index.
   * @param required - throws an error if the value is not found.
   */
  at(index: number, required: true): T;

  /**
   * @returns the value at the given index.
   * @param required - throws an error if the value is not found.
   */
  at(index: number, required?: false): T | undefined;

  at(index: number, required: boolean = false): T | undefined {
    if (this.dataType.isVariable) {
      if (this.dataType.equals(DataType.STRING))
        return this.atVariable(index, required) as T | undefined;
      if (isBinary(this.dataType))
        return this.bytesAt(index, required)?.slice() as T | undefined;
      const str = this.atVariable(index, required);
      if (str == null) return undefined;
      return JSON.parse(str) as T;
    }
    if (this.dataType.equals(DataType.UUID)) return this.atUUID(index, required) as T;
    if (this.dataType.equals(DataType.BOOLEAN))
      return this.atBoolean(index, required) as T;
    if (index < 0) index = this.length + index;
    const v = this.data[index];
    if (v == null) {
      if (required === true) throw new Error(`[series] - no value at index ${index}`);
      return undefined;
    }
    return this.applyOffset(v) as T;
  }

  // For huge bigint offsets (i64 timestamps narrowed to float32 for GL), math.add would
  // coerce through Number() and lose precision above 2^53; do the addition in bigint
  // space when the offset is a bigint.
  private applyOffset(v: numeric.Value): numeric.Value {
    // Adding a zero offset would turn -0 into 0.
    if (this.sampleOffset === 0) return v;
    if (typeof this.sampleOffset === "bigint" && typeof v === "number")
      return Number.isFinite(v) ? BigInt(Math.round(v)) + this.sampleOffset : v;
    return math.add(v, this.sampleOffset);
  }

  private atBoolean(index: number, required: boolean): boolean | undefined {
    if (index < 0) index = this.length + index;
    const v = this.data[index];
    if (v == null) {
      if (required) throw new Error(`[series] - no value at index ${index}`);
      return undefined;
    }
    return v !== 0;
  }

  private atUUID(index: number, required: boolean): string | undefined {
    if (index < 0) index = this.length + index;
    if (index < 0 || index >= this.length) {
      if (required) throw new Error(`[series] - no value at index ${index}`);
      return undefined;
    }
    return formatUUID(this.data as Uint8Array, index * this.dataType.density.valueOf());
  }

  /**
   * @returns the sample at the given index as text, to show to a person. A byte of a
   * BYTES sample that is not valid UTF-8 becomes U+FFFD. Use {@link at} to keep it.
   * @param required - throws an error if the value is not found.
   */
  asString(index: number, required: true): string;

  asString(index: number, required?: false): string | undefined;

  asString(index: number, required: boolean = false): string | undefined {
    if (this.dataType.isVariable) return this.atVariable(index, required);
    if (this.dataType.equals(DataType.UUID)) return this.atUUID(index, required);
    const v = required ? this.at(index, true) : this.at(index);
    if (v == null) return undefined;
    // Only genuine numbers get float32-precision formatting. at() can also return a
    // bigint at runtime — an i64 value narrowed into a float32 GL buffer and
    // reconstructed via a bigint sampleOffset — which stringifies as an integer.
    if (typeof v !== "number") return String(v);
    return strings.formatFloat(v, this.dataType.equals(DataType.FLOAT32) ? 32 : 64);
  }

  private atVariable(index: number, required: boolean): string | undefined {
    const bytes = this.bytesAt(index, required);
    return bytes == null ? undefined : decoder.decode(bytes);
  }

  // Returns a view of the encoded sample, not a copy.
  private bytesAt(
    index: number,
    required: boolean,
  ): Uint8Array<ArrayBuffer> | undefined {
    const indexes = this.variableIndexes;
    if (index < 0) index = indexes.length + index;
    const start = index < 0 ? undefined : indexes[index];
    if (start == null) {
      if (required) throw new Error(`[series] - no value at index ${index}`);
      return undefined;
    }
    const buf = this.buffer;
    const len = new DataView(buf).getUint32(start - UINT32_SIZE, true);
    return new Uint8Array(buf, start, len);
  }

  /**
   * @returns the index of the first sample that is greater than or equal to the given
   * value. The underlying array must be sorted. If it is not, the behavior of this
   * method is undefined.
   * @param value - the value to search for.
   */
  binarySearch(value: numeric.Value): number {
    // A NaN sample orders after every value. A bigint sample becomes a number when the
    // value is one, so a timestamp past 2^53 matches the number it rounds to.
    return array.partitionPoint(this.length, (i) => {
      let sample = this.at(i, true) as numeric.Value;
      if (typeof sample === "bigint" && typeof value === "number")
        sample = Number(sample);
      return !(sample < value);
    });
  }

  /**
   * Reinterprets the series as containing strings as its JS primitive type.
   * @throws if the series has a data type of BYTES or VIDEO.
   */
  as(jsType: "string"): Series<string>;

  /**
   * Reinterprets the series as containing numbers as its JS primitive type.
   * @throws if the series does not have a numeric data type.
   */
  as(jsType: "number"): Series<number>;

  /**
   * Reinterprets the series as containing bigints as its JS primitive type.
   * @throws if the series does not have a data type that requires bigints i.e.
   * INT64 and UINT64.
   */
  as(jsType: "bigint"): Series<bigint>;

  /**
   * Reinterprets the series as containing booleans as its JS primitive type.
   * @throws if the series does not have a data type of BOOLEAN.
   */
  as(jsType: "boolean"): Series<boolean>;

  as<T extends TelemValue>(jsType: JSType): Series<T> {
    checkAsType(jsType, this.dataType);
    return this as unknown as Series<T>;
  }

  /** @returns a digest containing information about the series. */
  get digest(): SeriesDigest {
    return {
      key: this.key,
      dataType: this.dataType.toString(),
      sampleOffset: this.sampleOffset,
      alignment: {
        lower: alignmentDigest(this.alignmentBounds.lower),
        upper: alignmentDigest(this.alignmentBounds.upper),
        multiple: this.alignmentMultiple,
      },
      timeRange: this.timeRange.toString(),
      length: this.length,
      capacity: this.capacity,
    };
  }

  /**
   * @returns the alignment bounds of the series, representing the logical space
   * occupied by the series in a group of series. This is typically used to order the
   * series within a channel's data. The lower bound is the alignment of the first
   * sample, and the upper bound is the alignment of the last sample + 1. The lower
   * bound is inclusive, while the upper bound is exclusive. The bounds are frozen, and
   * the same object returns until the series grows.
   */
  get alignmentBounds(): bounds.Bounds<bigint> {
    if (
      this.cachedAlignmentBounds == null ||
      this.cachedAlignmentBoundsWritePos !== this.writePos
    ) {
      this.cachedAlignmentBounds = Object.freeze(
        bounds.construct(
          this.alignment,
          this.alignment + BigInt(this.length) * this.alignmentMultiple,
        ),
      );
      this.cachedAlignmentBoundsWritePos = this.writePos;
    }
    return this.cachedAlignmentBounds;
  }

  [Symbol.iterator](): Iterator<T> {
    if (this.dataType.isVariable && !isBinary(this.dataType)) {
      const s = new StringSeriesIterator(this);
      if (this.dataType.equals(DataType.JSON))
        return new JSONSeriesIterator(s) as Iterator<T>;
      return s as Iterator<T>;
    }
    if (this.dataType.equals(DataType.UUID))
      return new UUIDSeriesIterator(this) as Iterator<T>;

    return new SampleSeriesIterator<T>(this);
  }

  /**
   * Returns a slice of the series from start to end.
   * @param start - The start index (inclusive).
   * @param end - The end index (exclusive).
   * @returns A new series containing the sliced data.
   */
  slice(start: number, end?: number): Series {
    return this.sliceSub(false, start, end);
  }

  /**
   * Returns a subarray view of the series from start to end. Variable-density series
   * copy instead of viewing.
   * @param start - The start index (inclusive).
   * @param end - The end index (exclusive).
   * @returns A new series containing the subarray data.
   */
  sub(start: number, end?: number): Series {
    return this.sliceSub(true, start, end);
  }

  private subBytes(start: number, end?: number): Series {
    if (start <= 0 && (end == null || end >= this.byteLength.valueOf())) return this;
    return this.derive(this.data.subarray(start, end), start);
  }

  // Builds the series produced by a slice, offsetting the alignment by start. Each
  // sample advances the alignment by alignmentMultiple, which is above one when the
  // samples are a decimated or averaged view of the raw data.
  private derive(data: TypedArray, start: number): Series {
    return new Series({
      data,
      dataType: this.dataType,
      timeRange: this.timeRange,
      sampleOffset: this.sampleOffset,
      alignment: this.alignment + BigInt(start) * this.alignmentMultiple,
      alignmentMultiple: this.alignmentMultiple,
      clock: this.clock,
      unitKey: this.unitKey,
      unit: this.unit,
      targetUnit: this.targetUnit,
      scope: this.scope,
      trusted: true,
    });
  }

  private sliceSub(sub: boolean, start: number, end?: number): Series {
    if (start <= 0 && (end == null || end >= this.length)) return this;
    if (this.dataType.isVariable) return this.sliceVariable(start, end ?? this.length);
    const per = elementsPerSample(this.dataType);
    const [from, to] = [start * per, end == null ? undefined : end * per];
    const data = sub ? this.data.subarray(from, to) : this.data.slice(from, to);
    return this.derive(data, start);
  }

  // The result always copies: variable-length readers scan their buffer from offset
  // zero, so a view over a shared buffer would decode the wrong samples.
  private sliceVariable(start: number, end: number): Series {
    const len = this.length;
    if (start < 0) start = 0;
    const indexes = this.variableIndexes;
    const byteLen = this.byteLength.valueOf();
    const byteOffset = (i: number): number => {
      const index = i >= len ? undefined : indexes[i];
      return index == null ? byteLen : index - UINT32_SIZE;
    };
    const byteStart = byteOffset(start);
    const byteEnd = byteOffset(end);
    return this.derive(this.data.slice(byteStart, byteEnd), start);
  }

  /**
   * @returns a copy sized to exactly the samples held, or this series when it has no
   * spare capacity. The copy is a separate object, so a caller holding the original by
   * reference or by an acquired GPU buffer must keep using it.
   */
  compact(): Series {
    if (this.writePos === FULL_BUFFER || this.writePos === this.capacity) return this;
    return new Series({
      data: this.data.slice(),
      dataType: this.dataType,
      timeRange: this.timeRange,
      sampleOffset: this.sampleOffset,
      alignment: this.alignment,
      alignmentMultiple: this.alignmentMultiple,
      clock: this.clock,
      unitKey: this.unitKey,
      unit: this.unit,
      targetUnit: this.targetUnit,
      scope: this.scope,
      trusted: true,
      key: this.key,
    });
  }

  /**
   * Creates a new series with a different alignment.
   * @returns A new series with the specified alignment.
   */
  reAlign(alignment: bigint): Series {
    return new Series({
      data: this.data,
      dataType: this.dataType,
      timeRange: TimeRange.ZERO,
      sampleOffset: this.sampleOffset,
      alignment,
      alignmentMultiple: this.alignmentMultiple,
      clock: this.clock,
      unitKey: this.unitKey,
      unit: this.unit,
      targetUnit: this.targetUnit,
      trusted: true,
    });
  }

  /**
   * @returns a string representation of the series. A series of more than 10 samples
   * shows the first 5 and last 5.
   */
  toString(): string {
    let data = `Series(${this.dataType.toString()} ${this.length} [`;
    const bytes = isBinary(this.dataType);
    if (this.length <= 10)
      data += bytes ? this.toStrings() : Array.from(this).map((v) => v.toString());
    else {
      for (let i = 0; i < 5; i++) {
        data += bytes ? this.asString(i) : this.at(i)?.toString();
        data += ",";
      }
      data += "...,";
      for (let i = -5; i < 0; i++) {
        data += bytes ? this.asString(i) : this.at(i)?.toString();
        if (i < -1) data += ",";
      }
    }
    data += "])";
    return data;
  }
}

// A Uint8Array is encoded data, not one sample, so it is not a single value here.
const isTelemValue = (value: unknown): value is Exclude<TelemValue, Uint8Array> => {
  const ot = typeof value;
  return (
    ot === "string" ||
    ot === "number" ||
    ot === "boolean" ||
    ot === "bigint" ||
    value instanceof TimeStamp ||
    value instanceof TimeSpan ||
    value instanceof Date
  );
};

const roundToBigInt = (value: numeric.Value): bigint =>
  typeof value === "bigint" ? value : BigInt(Math.round(value.valueOf()));

const convertDataType = (
  source: DataType,
  target: DataType,
  value: numeric.Value,
  offset: numeric.Value = 0,
): numeric.Value => {
  if (target.equals(DataType.BOOLEAN)) return primitive.isZero(value) ? 0 : 1;
  if (source.usesBigInt && !target.usesBigInt)
    return Number(BigInt(value.valueOf()) - BigInt(offset.valueOf()));
  if (!source.usesBigInt && target.usesBigInt)
    return roundToBigInt(value) - roundToBigInt(offset);
  return math.sub(value, offset);
};

/**
 * @returns true if a Series can be constructed from the given value, and false
 * otherwise.
 */
const isCrudeSeries = (value: unknown): value is CrudeSeries => {
  if (value == null) return false;
  if (Array.isArray(value)) return true;
  if (isArrayBuffer(value)) return true;
  if (ArrayBuffer.isView(value) && !(value instanceof DataView)) return true;
  if (value instanceof Series) return true;
  return isTelemValue(value);
};

/**
 * @returns true if the given value is an instance of the series class, or carries its
 * discriminator because a bundler duplicated the class.
 */
const isSeries = (value: unknown): value is Series =>
  value instanceof Series ||
  (typeof value === "object" &&
    value !== null &&
    "discriminator" in value &&
    value.discriminator === SERIES_DISCRIMINATOR);

class StringSeriesIterator implements Iterator<string> {
  private readonly series: Series;
  private byteOffset: number;
  private readonly decoder: TextDecoder;
  private readonly view: DataView;

  constructor(series: Series) {
    if (!series.dataType.isVariable)
      throw new Error(
        "cannot create a variable series iterator for a non-variable series",
      );
    this.series = series;
    this.byteOffset = 0;
    this.decoder = new TextDecoder();
    this.view = new DataView(series.buffer);
  }

  next(): IteratorResult<string> {
    const byteLen = this.series.byteLength.valueOf();
    if (this.byteOffset + UINT32_SIZE > byteLen)
      return { done: true, value: undefined };
    const len = this.view.getUint32(this.byteOffset, true);
    this.byteOffset += UINT32_SIZE;
    const s = this.decoder.decode(
      new Uint8Array(this.series.buffer, this.byteOffset, len),
    );
    this.byteOffset += len;
    return { done: false, value: s };
  }
}

class JSONSeriesIterator implements Iterator<unknown> {
  private readonly wrapped: Iterator<string>;

  constructor(wrapped: Iterator<string>) {
    this.wrapped = wrapped;
  }

  next(): IteratorResult<unknown> {
    const next = this.wrapped.next();
    if (next.done === true) return { done: true, value: undefined };
    return { done: false, value: JSON.parse(next.value) };
  }
}

const HEX_BYTES = Array.from({ length: 256 }, (_, b) =>
  b.toString(16).padStart(2, "0"),
);

// uuid.fromBytes refuses a UUID with no RFC 9562 version or variant, but a UUID channel
// holds any 16 bytes, as Go, Python, and C++ write them.
const formatUUID = (data: Uint8Array, offset: number): string => {
  let out = "";
  let i = 0;
  for (const byte of data.subarray(offset, offset + 16)) {
    if (i === 4 || i === 6 || i === 8 || i === 10) out += "-";
    out += HEX_BYTES[byte];
    i++;
  }
  return out;
};

class UUIDSeriesIterator implements Iterator<string> {
  private readonly series: Series;
  private index: number;
  private readonly data: Uint8Array;
  private readonly density: number;

  constructor(series: Series) {
    if (!series.dataType.equals(DataType.UUID))
      throw new Error("cannot create a UUID series iterator for a non-UUID series");
    this.series = series;
    this.index = 0;
    this.data = series.data as Uint8Array;
    this.density = DataType.UUID.density.valueOf();
  }

  next(): IteratorResult<string> {
    if (this.index >= this.series.length) return { done: true, value: undefined };
    const uuidString = formatUUID(this.data, this.index * this.density);
    this.index++;
    return { done: false, value: uuidString };
  }
}

class SampleSeriesIterator<T extends TelemValue> implements Iterator<T> {
  series: Series<T>;
  index: number;
  constructor(series: Series<T>) {
    this.series = series;
    this.index = 0;
  }

  next(): IteratorResult<T> {
    if (this.index >= this.series.length) return { done: true, value: undefined };
    return { done: false, value: this.series.at(this.index++, true) };
  }
}

// Returns the one unit of the series, or an empty string if one has none. Throws when
// they hold samples in units that do not convert to one unit.
const unitOf = (series: Series[]): string => {
  let unit: string | undefined;
  for (const s of series) {
    if (s.unit.length === 0) continue;
    const other = s.targetUnit ?? unit;
    if (other != null && other !== s.unit)
      throw new Error(
        `cannot read samples in ${s.unit} and in ${other} as one array: read them in ${s.unit}, or read each series on its own`,
      );
    unit = s.unit;
  }
  return unit == null || series.some((s) => s.unit.length === 0) ? "" : unit;
};

/**
 * MultiSeries represents a collection of Series instances that share the same data
 * type. It provides a unified interface for working with multiple series as if they
 * were a single continuous series.
 */
export class MultiSeries<T extends TelemValue = TelemValue> implements Iterable<T> {
  /** The array of series in this collection */
  readonly series: Array<Series<T>>;

  /**
   * The MultiSeries constructor accepts an optional array of Series instances, which
   * can hold different data types. Reads of one series keep its exact type, and reads
   * of the whole collection widen to its dataType.
   *
   * @example
   * // Create an empty MultiSeries
   * const ms1 = new MultiSeries();
   * @example
   * // Create a MultiSeries from multiple numeric series
   * const s1 = new Series(new Float32Array([1, 2, 3]));
   * const s2 = new Series(new Float32Array([4, 5, 6]));
   * const ms2 = new MultiSeries([s1, s2]);
   * @example
   * // Create a MultiSeries from string series
   * const s3 = new Series(["apple", "banana"]);
   * const s4 = new Series(["carrot", "date"]);
   * const ms3 = new MultiSeries([s3, s4]);
   * @example
   * // Create a MultiSeries from JSON series
   * const s5 = new Series([{ a: 1, b: "apple" }]);
   * const s6 = new Series([{ a: 2, b: "banana" }]);
   * const ms4 = new MultiSeries([s5, s6]);
   * @example
   * // Add series to an existing MultiSeries
   * const ms5 = new MultiSeries();
   * ms5.push(s1);
   * ms5.push(s2);
   * @example
   * // Combine two MultiSeries
   * const ms6 = new MultiSeries([s1]);
   * const ms7 = new MultiSeries([s2]);
   * ms6.push(ms7);
   */
  constructor(series: Array<Series<T>> = []) {
    this.series = series;
  }

  /**
   * Reinterprets the series as containing strings as its JS primitive type.
   * @throws if a series has a data type of BYTES or VIDEO.
   */
  as(jsType: "string"): MultiSeries<string>;

  /**
   * Reinterprets the series as containing numbers as its JS primitive type.
   * @throws if the series does not have a numeric data type.
   */
  as(jsType: "number"): MultiSeries<number>;

  /**
   * Reinterprets the series as containing bigints as its JS primitive type.
   * @throws if the series does not have a data type that requires bigints i.e.
   * INT64 and UINT64.
   */
  as(jsType: "bigint"): MultiSeries<bigint>;

  /**
   * Reinterprets the series as containing booleans as its JS primitive type.
   * @throws if the series does not have a data type of BOOLEAN.
   */
  as(jsType: "boolean"): MultiSeries<boolean>;

  as<T extends TelemValue>(jsType: JSType): MultiSeries<T> {
    for (const s of this.series) checkAsType(jsType, s.dataType);
    return this as unknown as MultiSeries<T>;
  }

  /**
   * Returns the one data type that holds every series in this collection, widened by
   * DataType.widen, or undefined if the collection is empty.
   * @throws when no data type holds every series, such as text against numbers.
   */
  get dataType(): DataType | undefined {
    const [first, ...rest] = this.series;
    if (first == null) return undefined;
    return rest.reduce((dt, s) => dt.widen(s.dataType), first.dataType);
  }

  /**
   * Returns the one unit of every series in this collection, such as psi, or an empty
   * string if a series has none.
   * @throws when the collection holds samples in two units, or in one that does not
   * convert to the unit that the read asked for.
   */
  get unit(): string {
    return unitOf(this.series);
  }

  /**
   * Returns the combined time range of all series in the collection. If the collection
   * is empty, returns TimeRange.ZERO. The time range spans from the start of the first
   * series to the end of the last series.
   */
  get timeRange(): TimeRange {
    const first = this.series[0];
    const last = this.series.at(-1);
    if (first == null || last == null) return TimeRange.ZERO;
    return new TimeRange(first.timeRange.start, last.timeRange.end);
  }

  /**
   * Returns the alignment of the first series in the collection. If the collection is
   * empty, returns 0n.
   */
  get alignment(): bigint {
    return this.series[0]?.alignment ?? 0n;
  }

  /**
   * Returns the alignment bounds of the entire collection. The lower bound is the
   * alignment of the first series, and the upper bound is the alignment of the last
   * series + its length. If the collection is empty, returns bounds.construct(0n, 0n).
   */
  get alignmentBounds(): bounds.Bounds<bigint> {
    const first = this.series[0];
    const last = this.series.at(-1);
    if (first == null || last == null) return bounds.construct(0n, 0n);
    return bounds.construct(first.alignmentBounds.lower, last.alignmentBounds.upper);
  }

  /**
   * Adds a series or another MultiSeries to this collection. The series can have a
   * different data type than the series already in the collection.
   */
  push(series: Series<T> | MultiSeries<T>): void {
    if (isSeries(series)) this.series.push(series);
    // A copy, because a push of this collection into itself grows the array it reads.
    else for (const s of [...series.series]) this.series.push(s);
  }

  /** @returns the sum of the lengths of all series. */
  get length(): number {
    return this.series.reduce((a, b) => a + b.length, 0);
  }

  /**
   * @param required - If true, throws an error if the value is not found.
   * @returns The value at the specified alignment, or undefined if not found.
   * @throws Error if required is true and the value is not found.
   */
  atAlignment(alignment: bigint, required: true): T;
  atAlignment(alignment: bigint, required?: false): T | undefined;
  atAlignment(alignment: bigint, required?: boolean): T | undefined {
    for (const ser of this.series)
      if (bounds.contains(ser.alignmentBounds, alignment))
        return ser.atAlignment(alignment, required as true);
    if (required) throw new Error(`[series] - no value at alignment ${alignment}`);
    return undefined;
  }

  /**
   * @param required - If true, throws an error if the value is not found.
   * @returns The value at the specified index, or undefined if not found.
   * @throws Error if required is true and the value is not found.
   */
  at(index: number, required: true): T;
  at(index: number, required?: false): T | undefined;
  at(index: number, required: boolean = false): T | undefined {
    if (index < 0) index = this.length + index;
    if (index >= 0)
      for (const ser of this.series) {
        if (index < ser.length) return ser.at(index, required as true);
        index -= ser.length;
      }
    if (required) throw new Error(`[series] - no value at index ${index}`);
    return undefined;
  }

  /** Returns the bounds containing the minimum and maximum values across all series. */
  get bounds(): bounds.Bounds {
    return bounds.union(this.series.map((s) => s.bounds));
  }

  /** Returns the sum of the byte lengths of all series. */
  get byteLength(): Size {
    return new Size(this.series.reduce((a, b) => a + b.byteLength.valueOf(), 0));
  }

  /**
   * @returns A typed array containing all data from all series, each converted to the
   * widened dataType.
   * @throws {Error} if the multi-series is empty, or holds samples in units that do not
   * convert to one unit.
   */
  get data(): TypedArray {
    const dt = this.dataType;
    if (dt == null) throw new Error("an empty multi-series has no data");
    unitOf(this.series);
    const parts = this.series.map((s) =>
      s.dataType.equals(dt) ? s.data : s.convert(dt).data,
    );
    const buf = new dt.Array(parts.reduce((a, d) => a + d.length, 0));
    let offset = 0;
    for (const d of parts) {
      buf.set(d as ArrayLike<any>, offset);
      offset += d.length;
    }
    return new dt.Array(buf.buffer);
  }

  /** Acquires a reference to every series. */
  acquire(): void {
    for (const s of this.series) s.acquire();
  }

  /** Releases a reference to every series. */
  release(): void {
    for (const s of this.series) s.release();
  }

  /**
   * Parses a JSON multi-series into an array of values using the provided zod schema.
   * The schema reads the keys of each sample as they are stored.
   * @throws Error if the series does not have a data type of JSON.
   * @returns An array of values parsed from the JSON series.
   */
  parseJSON<Z extends z.ZodType>(schema: Z): Array<z.infer<Z>> {
    if (this.dataType?.equals(DataType.JSON) !== true)
      throw new Error("cannot parse non-JSON series as JSON");
    return this.series.flatMap((s) => s.parseJSON(schema));
  }

  /** @returns An iterator that yields all values from all series in sequence. */
  [Symbol.iterator](): Iterator<T> {
    if (this.series.length === 0)
      return {
        next(): IteratorResult<T> {
          return { done: true, value: undefined };
        },
      };
    return new MultiSeriesIterator<T>(this.series);
  }

  /**
   * Returns an array of the values in the multi-series as strings. For variable length
   * data types (like STRING or JSON), this decodes the underlying buffer.
   * @returns An array of string representations of the multi-series values.
   */
  toStrings(): string[] {
    return this.series.flatMap((s) => s.toStrings());
  }

  /** Returns the bytes of each sample, as {@link Series.toBytes} does. */
  toBytes(): Uint8Array[] {
    return this.series.flatMap((s) => s.toBytes());
  }
}

class MultiSeriesIterator<T extends TelemValue = TelemValue> implements Iterator<T> {
  private readonly series: Array<Series<T>>;
  private seriesIndex: number;
  private internal: Iterator<T>;

  constructor(series: Array<Series<T>>) {
    this.series = series;
    this.seriesIndex = 0;
    this.internal = (series[0] ?? [])[Symbol.iterator]();
  }

  next(): IteratorResult<T> {
    const next = this.internal.next();
    if (next.done === false) return next;
    const series = this.series[++this.seriesIndex];
    if (series == null) return { done: true, value: undefined };
    this.internal = series[Symbol.iterator]();
    return this.next();
  }

  [Symbol.iterator](): Iterator<TelemValue | unknown> {
    return this;
  }
}

interface AlignmentDigest {
  domain: bigint;
  sample: bigint;
}

export type SeriesPayload = z.infer<typeof Series.crudeZ>;

const alignmentDigest = (alignment: bigint): AlignmentDigest => {
  const domain = alignment >> 32n;
  const sample = alignment & 0xffffffffn;
  return { domain, sample };
};

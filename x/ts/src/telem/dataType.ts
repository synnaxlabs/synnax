// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import type { primitive } from "@/primitive";
import { Density } from "@/telem/density";
import type { TypedArray } from "@/telem/typedArray";
import {
  DATA_TYPE_NAMES,
  DataTypeCode,
  type DataTypeName,
  dataTypeNameZ,
} from "@/telem/types.gen";
import {
  type CrudeValueExtension,
  isCrudeValueExtension,
  ValueExtension,
} from "@/telem/value";

// The empty string is the zero data type, with the unknown type code.
type Name = DataTypeName | "";

const NAMES: ReadonlySet<string> = new Set<string>([...DATA_TYPE_NAMES, ""]);

const isName = (value: string): value is Name => NAMES.has(value);

// Takes any string as input, so callers may pass names they hold as strings.
const nameStringZ = z.string().refine(isName, "is not a data type");

/**
 * DataType is a string that represents a data type. The empty string is the zero data
 * type.
 *
 * @throws {Error} if value is a string that names no data type, or a typed array with
 * no data type.
 */
export class DataType
  extends ValueExtension<Name>
  implements primitive.Stringer, primitive.Hashable
{
  /** @returns the data type identifier as a string for stable hashing. */
  hash(): string {
    return this.value;
  }

  constructor(value: CrudeDataType) {
    if (isCrudeValueExtension(value, "string")) value = value.value;
    if (value instanceof DataType) super(value.valueOf());
    else if (typeof value === "string") {
      if (!isName(value)) throw new Error(`"${value}" is not a data type`);
      super(value);
    } else {
      const t = DataType.ARRAY_CONSTRUCTOR_DATA_TYPES.get(value[Symbol.toStringTag]);
      if (t == null)
        throw new Error(`unable to find data type for ${value.toString()}`);
      super(t.valueOf());
    }
  }

  /** @returns the TypedArray constructor for the DataType. */
  get Array(): TypedArrayConstructor {
    const v = DataType.ARRAY_CONSTRUCTORS.get(this.toString());
    if (v == null)
      throw new Error(`unable to find array constructor for ${this.valueOf()}`);
    return v;
  }

  /** @returns true if the DataType is equal to the given DataType. */
  equals(other: CrudeDataType): boolean {
    if (other instanceof DataType || typeof other === "string")
      return this.valueOf() === other.valueOf();
    return this.valueOf() === new DataType(other).valueOf();
  }

  /** @returns true if the DataType is equal to any of the given DataTypes. */
  matches(...others: CrudeDataType[]): boolean {
    return others.some((o) => this.equals(o));
  }

  /** @returns a string representation of the DataType. If short is true, a 1-4
   * character representation (i64, str, etc.) is returned instead. */
  override toString(short: boolean = false): string {
    if (short) return DataType.SHORT_STRINGS.get(this.valueOf()) ?? this.valueOf();
    return this.valueOf();
  }

  /**
   * @returns true if the DataType has a variable density.
   * @example DataType.STRING.isVariable // true
   * @example DataType.INT32.isVariable // false
   */
  get isVariable(): boolean {
    return (
      this.equals(DataType.JSON) ||
      this.equals(DataType.STRING) ||
      this.equals(DataType.BYTES) ||
      this.equals(DataType.VIDEO)
    );
  }

  /**
   * @returns true if the DataType is numeric.
   * @example DataType.INT32.isNumeric // true
   * @example DataType.STRING.isNumeric // false
   */
  get isNumeric(): boolean {
    return !this.isVariable && !this.equals(DataType.UUID);
  }

  /**
   * @returns true if the DataType is an integer.
   * @example DataType.INT32.isInteger // true
   * @example DataType.FLOAT32.isInteger // false
   */
  get isInteger(): boolean {
    const str = this.toString();
    return str.startsWith("int") || str.startsWith("uint");
  }

  /**
   * @returns true if the DataType is a floating point number.
   * @example DataType.FLOAT32.isFloat // true
   * @example DataType.INT32.isFloat // false
   */
  get isFloat(): boolean {
    return this.toString().startsWith("float");
  }

  /**
   * @returns the density of the DataType.
   * @example DataType.INT16.density // Density.BIT16
   * @example DataType.FLOAT32.density // Density.BIT32
   */
  get density(): Density {
    const v = DataType.DENSITIES.get(this.toString());
    if (v == null) throw new Error(`unable to find density for ${this.valueOf()}`);
    return v;
  }

  /**
   * @returns true if the DataType is an unsigned integer.
   * @example DataType.UINT32.isUnsignedInteger // true
   * @example DataType.INT32.isUnsignedInteger // false
   */
  get isUnsignedInteger(): boolean {
    return (
      this.equals(DataType.UINT8) ||
      this.equals(DataType.UINT16) ||
      this.equals(DataType.UINT32) ||
      this.equals(DataType.UINT64)
    );
  }

  /**
   * @returns true if the DataType is a signed integer.
   * @example DataType.INT32.isSignedInteger // true
   * @example DataType.UINT32.isSignedInteger // false
   */
  get isSignedInteger(): boolean {
    return (
      this.equals(DataType.INT8) ||
      this.equals(DataType.INT16) ||
      this.equals(DataType.INT32) ||
      this.equals(DataType.INT64)
    );
  }

  /**
   * @returns true for INT64 and TIMESTAMP, which hold the same samples. Widening and
   * the frame codecs count them as one type.
   */
  get isInt64Like(): boolean {
    return this.equals(DataType.INT64) || this.equals(DataType.TIMESTAMP);
  }

  /** @returns true if the data type uses bigints to store values. */
  get usesBigInt(): boolean {
    return DataType.BIG_INT_TYPES.some((t) => t.equals(this));
  }

  /** @returns the type code of the data type, or the unknown code for the zero type. */
  get code(): DataTypeCode {
    return this.value === "" ? DataTypeCode.unknown : DataTypeCode[this.value];
  }

  /**
   * @returns the data type of a type code, or undefined for a code with no data type.
   */
  static fromCode(code: number): DataType | undefined {
    return DataType.BY_CODE.get(code);
  }

  /**
   * @returns the one data type that holds samples of both this type and crude, by the
   * NumPy rule for numbers: int64 with float64 gives float64, which loses integers
   * above 2^53. A boolean widens to any number type, and int64 with timestamp gives
   * int64.
   * @throws when crude names no data type, or when no type holds both, such as text
   * against numbers.
   */
  widen(crude: CrudeDataType): DataType {
    const other = new DataType(crude);
    if (this.equals(other)) return this;
    const pair = [this, other];
    if (pair.every((dt) => dt.isInt64Like)) return DataType.INT64;
    const [a, b] = pair.map(numberKind);
    if (b != null && this.equals(DataType.BOOLEAN)) return other;
    if (a != null && other.equals(DataType.BOOLEAN)) return this;
    if (a == null || b == null)
      throw new Error(
        `cannot widen ${this.toString()} and ${other.toString()} into one data type`,
      );
    if (a.kind === "float" || b.kind === "float") {
      if (a.kind === b.kind) return a.size >= b.size ? this : other;
      const [f, i] = a.kind === "float" ? [a, b] : [b, a];
      return f.size === 8 || i.size > 2 ? DataType.FLOAT64 : DataType.FLOAT32;
    }
    if (a.kind === b.kind) return a.size >= b.size ? this : other;
    const [s, u] = a.kind === "int" ? [a, b] : [b, a];
    if (u.size < s.size) return s.dataType;
    if (u.size < 8) return signedOfTwice(u.size);
    return DataType.FLOAT64;
  }
  /** Represents a 64-bit floating point value. */
  static readonly FLOAT64 = new DataType(dataTypeNameZ.enum.float64);
  /** Represents a 32-bit floating point value. */
  static readonly FLOAT32 = new DataType(dataTypeNameZ.enum.float32);
  /** Represents a 64-bit signed integer value. */
  static readonly INT64 = new DataType(dataTypeNameZ.enum.int64);
  /** Represents a 32-bit signed integer value. */
  static readonly INT32 = new DataType(dataTypeNameZ.enum.int32);
  /** Represents a 16-bit signed integer value. */
  static readonly INT16 = new DataType(dataTypeNameZ.enum.int16);
  /** Represents a 8-bit signed integer value. */
  static readonly INT8 = new DataType(dataTypeNameZ.enum.int8);
  /** Represents a 64-bit unsigned integer value. */
  static readonly UINT64 = new DataType(dataTypeNameZ.enum.uint64);
  /** Represents a 32-bit unsigned integer value. */
  static readonly UINT32 = new DataType(dataTypeNameZ.enum.uint32);
  /** Represents a 16-bit unsigned integer value. */
  static readonly UINT16 = new DataType(dataTypeNameZ.enum.uint16);
  /** Represents a 8-bit unsigned integer value. */
  static readonly UINT8 = new DataType(dataTypeNameZ.enum.uint8);
  /** Represents a 64-bit unix epoch. */
  static readonly TIMESTAMP = new DataType(dataTypeNameZ.enum.timestamp);
  /** Represents a UUID data type. */
  static readonly UUID = new DataType(dataTypeNameZ.enum.uuid);
  /** Represents a string data type. Strings have an unknown density and are encoded
   * as uint32-length-prefixed samples. */
  static readonly STRING = new DataType(dataTypeNameZ.enum.string);
  /** Represents a JSON data type. JSON has an unknown density and is encoded as
   * uint32-length-prefixed samples. */
  static readonly JSON = new DataType(dataTypeNameZ.enum.json);
  /** Represents a bytes data type for arbitrary byte arrays. Bytes have an unknown
   * density and are encoded as uint32-length-prefixed samples. */
  static readonly BYTES = new DataType(dataTypeNameZ.enum.bytes);
  /** Represents a boolean data type. Samples are a single byte with canonical values
   * 0x00 (false) and 0x01 (true). */
  static readonly BOOLEAN = new DataType(dataTypeNameZ.enum.boolean);
  /** Represents an encoded video data type. Each sample is one frame, which
   * encodeVideoSample writes and decodeVideoSample reads. Frames have an unknown
   * density and are encoded as uint32-length-prefixed samples. */
  static readonly VIDEO = new DataType(dataTypeNameZ.enum.video);

  private static readonly BY_CODE = new Map<number, DataType>([
    [DataTypeCode.uint8, DataType.UINT8],
    [DataTypeCode.uint16, DataType.UINT16],
    [DataTypeCode.uint32, DataType.UINT32],
    [DataTypeCode.uint64, DataType.UINT64],
    [DataTypeCode.int8, DataType.INT8],
    [DataTypeCode.int16, DataType.INT16],
    [DataTypeCode.int32, DataType.INT32],
    [DataTypeCode.int64, DataType.INT64],
    [DataTypeCode.float32, DataType.FLOAT32],
    [DataTypeCode.float64, DataType.FLOAT64],
    [DataTypeCode.timestamp, DataType.TIMESTAMP],
    [DataTypeCode.uuid, DataType.UUID],
    [DataTypeCode.string, DataType.STRING],
    [DataTypeCode.bytes, DataType.BYTES],
    [DataTypeCode.json, DataType.JSON],
    [DataTypeCode.boolean, DataType.BOOLEAN],
    [DataTypeCode.video, DataType.VIDEO],
  ]);

  private static readonly ARRAY_CONSTRUCTORS: Map<string, TypedArrayConstructor> =
    new Map<string, TypedArrayConstructor>([
      [DataType.UINT8.toString(), Uint8Array],
      [DataType.UINT16.toString(), Uint16Array],
      [DataType.UINT32.toString(), Uint32Array],
      [DataType.UINT64.toString(), BigUint64Array],
      [DataType.FLOAT32.toString(), Float32Array],
      [DataType.FLOAT64.toString(), Float64Array],
      [DataType.INT8.toString(), Int8Array],
      [DataType.INT16.toString(), Int16Array],
      [DataType.INT32.toString(), Int32Array],
      [DataType.INT64.toString(), BigInt64Array],
      [DataType.TIMESTAMP.toString(), BigInt64Array],
      [DataType.STRING.toString(), Uint8Array],
      [DataType.JSON.toString(), Uint8Array],
      [DataType.UUID.toString(), Uint8Array],
      [DataType.BYTES.toString(), Uint8Array],
      [DataType.BOOLEAN.toString(), Uint8Array],
      [DataType.VIDEO.toString(), Uint8Array],
    ]);

  private static readonly ARRAY_CONSTRUCTOR_DATA_TYPES: Map<string, DataType> = new Map<
    string,
    DataType
  >([
    [Uint8Array.name, DataType.UINT8],
    [Uint16Array.name, DataType.UINT16],
    [Uint32Array.name, DataType.UINT32],
    [BigUint64Array.name, DataType.UINT64],
    [Float32Array.name, DataType.FLOAT32],
    [Float64Array.name, DataType.FLOAT64],
    [Int8Array.name, DataType.INT8],
    [Int16Array.name, DataType.INT16],
    [Int32Array.name, DataType.INT32],
    [BigInt64Array.name, DataType.INT64],
  ]);

  private static readonly DENSITIES = new Map<string, Density>([
    [DataType.UINT8.toString(), Density.BIT8],
    [DataType.UINT16.toString(), Density.BIT16],
    [DataType.UINT32.toString(), Density.BIT32],
    [DataType.UINT64.toString(), Density.BIT64],
    [DataType.FLOAT32.toString(), Density.BIT32],
    [DataType.FLOAT64.toString(), Density.BIT64],
    [DataType.INT8.toString(), Density.BIT8],
    [DataType.INT16.toString(), Density.BIT16],
    [DataType.INT32.toString(), Density.BIT32],
    [DataType.INT64.toString(), Density.BIT64],
    [DataType.TIMESTAMP.toString(), Density.BIT64],
    [DataType.STRING.toString(), Density.UNKNOWN],
    [DataType.JSON.toString(), Density.UNKNOWN],
    [DataType.UUID.toString(), Density.BIT128],
    [DataType.BYTES.toString(), Density.UNKNOWN],
    [DataType.BOOLEAN.toString(), Density.BIT8],
    [DataType.VIDEO.toString(), Density.UNKNOWN],
  ]);

  /** All the data types. */
  static readonly ALL = [
    DataType.UINT8,
    DataType.UINT16,
    DataType.UINT32,
    DataType.UINT64,
    DataType.INT8,
    DataType.INT16,
    DataType.INT32,
    DataType.INT64,
    DataType.FLOAT32,
    DataType.FLOAT64,
    DataType.BOOLEAN,
    DataType.TIMESTAMP,
    DataType.UUID,
    DataType.STRING,
    DataType.JSON,
    DataType.BYTES,
    DataType.VIDEO,
  ];

  private static readonly SHORT_STRINGS = new Map<string, string>([
    [DataType.UINT8.toString(), "u8"],
    [DataType.UINT16.toString(), "u16"],
    [DataType.UINT32.toString(), "u32"],
    [DataType.UINT64.toString(), "u64"],
    [DataType.INT8.toString(), "i8"],
    [DataType.INT16.toString(), "i16"],
    [DataType.INT32.toString(), "i32"],
    [DataType.INT64.toString(), "i64"],
    [DataType.FLOAT32.toString(), "f32"],
    [DataType.FLOAT64.toString(), "f64"],
    [DataType.BOOLEAN.toString(), "bool"],
    [DataType.TIMESTAMP.toString(), "ts"],
    [DataType.UUID.toString(), "uuid"],
    [DataType.STRING.toString(), "str"],
    [DataType.JSON.toString(), "json"],
    [DataType.BYTES.toString(), "bytes"],
    [DataType.VIDEO.toString(), "video"],
  ]);

  static readonly BIG_INT_TYPES = [DataType.INT64, DataType.UINT64, DataType.TIMESTAMP];

  /** A zod schema for a DataType. */
  static readonly z = z.union([
    z.instanceof(DataType),
    nameStringZ.transform((v) => new DataType(v)),
    z.object({ value: nameStringZ }).transform((v) => new DataType(v)),
  ]);
}

export type CrudeDataType =
  DataType | string | TypedArray | CrudeValueExtension<string>;

type TypedArrayConstructor =
  | Uint8ArrayConstructor
  | Uint16ArrayConstructor
  | Uint32ArrayConstructor
  | BigUint64ArrayConstructor
  | Float32ArrayConstructor
  | Float64ArrayConstructor
  | Int8ArrayConstructor
  | Int16ArrayConstructor
  | Int32ArrayConstructor
  | BigInt64ArrayConstructor;

interface NumberKind {
  kind: "int" | "uint" | "float";
  size: number;
  dataType: DataType;
}

// Returns the signed integer type twice size bytes, for an unsigned size of 1, 2, or 4.
const signedOfTwice = (size: number): DataType => {
  if (size === 1) return DataType.INT16;
  if (size === 2) return DataType.INT32;
  return DataType.INT64;
};

// Returns the kind and byte size of a number type, or undefined for any other type.
const numberKind = (dt: DataType): NumberKind | undefined => {
  let kind: NumberKind["kind"];
  if (dt.isFloat) kind = "float";
  else if (dt.isSignedInteger) kind = "int";
  else if (dt.isUnsignedInteger) kind = "uint";
  else return undefined;
  return { kind, size: dt.density.valueOf(), dataType: dt };
};

export const dataTypeZ = DataType.z;

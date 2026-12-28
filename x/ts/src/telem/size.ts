// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { math } from "@/math";
import type { primitive } from "@/primitive";
import {
  type CrudeValueExtension,
  isCrudeValueExtension,
  ValueExtension,
} from "@/telem/value";

export type SizeStringFormat = "full" | "semantic";

const SEMANTIC_UNITS: [name: string, bytes: number][] = [
  ["TB", 1e12],
  ["GB", 1e9],
  ["MB", 1e6],
  ["KB", 1e3],
];

/** The Size of an element in bytes. */
export class Size extends ValueExtension<number> implements primitive.Stringer {
  constructor(value: CrudeSize) {
    if (isCrudeValueExtension(value, "number")) value = value.value;
    super(value.valueOf());
  }

  /** @returns a new Size representing the sum of the two Sizes. */
  add(other: CrudeSize): Size {
    if (isCrudeValueExtension(other, "number")) other = other.value;
    return new Size(math.add(this.valueOf(), other.valueOf()));
  }

  /** @returns a new Size representing the difference of the two Sizes. */
  sub(other: CrudeSize): Size {
    if (isCrudeValueExtension(other, "number")) other = other.value;
    return new Size(math.sub(this.valueOf(), other.valueOf()));
  }

  /**
   * Multiplies this Size by a scalar value.
   * @param value - The scalar value to multiply by.
   * @returns A new Size representing this Size multiplied by the value.
   */
  mult(value: number): Size {
    return new Size(math.mult(this.valueOf(), value));
  }

  /**
   * @param value - The scalar value to divide by.
   * @returns A new Size representing this Size divided by the value.
   */
  div(value: number): Size {
    return new Size(math.div(this.valueOf(), value));
  }

  /** @returns a new Size representing the truncated value of the Size. */
  truncate(span: CrudeSize): Size {
    return new Size(
      Math.trunc(this.valueOf() / new Size(span).valueOf()) * new Size(span).valueOf(),
    );
  }

  /** @returns a new Size representing the remainder of the Size. */
  remainder(span: CrudeSize): Size {
    return Size.bytes(this.valueOf() % new Size(span).valueOf());
  }

  get gigabytes(): number {
    return this.valueOf() / Size.GIGABYTE.valueOf();
  }

  get megabytes(): number {
    return this.valueOf() / Size.MEGABYTE.valueOf();
  }

  get kilobytes(): number {
    return this.valueOf() / Size.KILOBYTE.valueOf();
  }

  get terabytes(): number {
    return this.valueOf() / Size.TERABYTE.valueOf();
  }

  /**
   * @param format - "full" prints every non-zero unit ("1GB 500MB 3KB"), "semantic"
   * prints the largest unit with at most three digits ("1.5 GB"). Defaults to "full".
   */
  override toString(format: SizeStringFormat = "full"): string {
    if (format === "semantic") return this.toSemanticString();
    const totalTB = this.truncate(Size.TERABYTE);
    const totalGB = this.truncate(Size.GIGABYTE);
    const totalMB = this.truncate(Size.MEGABYTE);
    const totalKB = this.truncate(Size.KILOBYTE);
    const totalB = this.truncate(Size.BYTE);
    const tb = totalTB;
    const gb = totalGB.sub(totalTB);
    const mb = totalMB.sub(totalGB);
    const kb = totalKB.sub(totalMB);
    const bytes = totalB.sub(totalKB);
    let str = "";
    if (!tb.isZero) str += `${tb.terabytes}TB `;
    if (!gb.isZero) str += `${gb.gigabytes}GB `;
    if (!mb.isZero) str += `${mb.megabytes}MB `;
    if (!kb.isZero) str += `${kb.kilobytes}KB `;
    if (!bytes.isZero || str === "") str += `${bytes.valueOf()}B`;
    return str.trim();
  }

  private toSemanticString(): string {
    const bytes = this.valueOf();
    const abs = Math.abs(bytes);
    // 999.5 KB rounds to 1 MB, not to 1000 KB.
    const unit = SEMANTIC_UNITS.find(([, size]) => abs >= size * 0.9995);
    if (unit == null) return `${bytes} B`;
    const [name, size] = unit;
    const value = bytes / size;
    const digits = Math.abs(value) >= 99.95 ? 0 : 1;
    return `${Number(value.toFixed(digits))} ${name}`;
  }

  /**
   * Creates a Size from the given number of bytes.
   * @returns A Size representing the given number of bytes.
   */
  static bytes(value: CrudeSize = 1): Size {
    return new Size(value);
  }

  /** A single byte */
  static readonly BYTE = new Size(1);

  /**
   * Creates a Size from the given number of kilobytes.
   * @returns A Size representing the given number of kilobytes.
   */
  static kilobytes(value: CrudeSize = 1): Size {
    return Size.bytes(new Size(value).valueOf() * 1e3);
  }

  /** A kilobyte */
  static readonly KILOBYTE = Size.kilobytes(1);

  /**
   * Creates a Size from the given number of megabytes.
   * @returns A Size representing the given number of megabytes.
   */
  static megabytes(value: CrudeSize = 1): Size {
    return Size.kilobytes(new Size(value).valueOf() * 1e3);
  }

  /** A megabyte */
  static readonly MEGABYTE = Size.megabytes(1);

  /**
   * Creates a Size from the given number of gigabytes.
   * @returns A Size representing the given number of gigabytes.
   */
  static gigabytes(value: CrudeSize = 1): Size {
    return Size.megabytes(new Size(value).valueOf() * 1e3);
  }

  /** A gigabyte */
  static readonly GIGABYTE = Size.gigabytes(1);

  /**
   * Creates a Size from the given number of terabytes.
   * @returns A Size representing the given number of terabytes.
   */
  static terabytes(value: CrudeSize): Size {
    return Size.gigabytes(new Size(value).valueOf() * 1e3);
  }

  /** A terabyte. */
  static readonly TERABYTE = Size.terabytes(1);

  /** The zero value for Size */
  static readonly ZERO = new Size(0);

  /** A zod schema for a Size. */
  static readonly z = z.union([
    z.number().transform((v) => new Size(v)),
    z.string().transform((v) => new Size(Number(v))),
    z.instanceof(Size),
  ]);

  /** @returns true if the Size is zero. */
  get isZero(): boolean {
    return this.valueOf() === 0;
  }
}

export type CrudeSize = Size | number | CrudeValueExtension<number>;

export const sizeZ = Size.z;

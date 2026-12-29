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
import { type CrudeSize, Size } from "@/telem/size";
import {
  type CrudeValueExtension,
  isCrudeValueExtension,
  ValueExtension,
} from "@/telem/value";

/** Density represents the number of bytes in a value. */
export class Density extends ValueExtension<number> implements primitive.Stringer {
  /**
   * @class
   * @param value - The number of bytes per value.
   * @returns A Density representing the given number of bytes per value.
   */
  constructor(value: CrudeDensity) {
    if (isCrudeValueExtension(value, "number")) value = value.value;
    super(value.valueOf());
  }

  /**
   * @param size - The Size to calculate the value count from.
   * @returns The number of values in the given Size.
   */
  length(size: CrudeSize): number {
    const bytes = size instanceof Size ? size : new Size(size);
    return bytes.valueOf() / this.valueOf();
  }

  /** @returns A Size representing the given number of values. */
  size(sampleCount: number): Size {
    return new Size(sampleCount * this.valueOf());
  }

  /** Unknown/Invalid Density. */
  static readonly UNKNOWN = new Density(0);
  /** 128 bits per value. */
  static readonly BIT128 = new Density(16);
  /** 64 bits per value. */
  static readonly BIT64 = new Density(8);
  /** 32 bits per value. */
  static readonly BIT32 = new Density(4);
  /** 16 bits per value. */
  static readonly BIT16 = new Density(2);
  /** 8 bits per value. */
  static readonly BIT8 = new Density(1);

  /** A zod schema for validating and transforming densities */
  static readonly z = z.union([
    z.number().transform((n) => new Density(n)),
    z.instanceof(Density),
  ]);
}

export type CrudeDensity = Density | number | CrudeValueExtension<number>;

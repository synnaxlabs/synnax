// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds as xBounds, scale as xScale, type Series, unit } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";

/** @returns the recorded value v in the unit of the axis. */
export const value = (v: number, conversion?: unit.Conversion): number =>
  conversion?.value(v) ?? v;

/** @returns the bounds b of recorded values in the unit of the axis. */
export const bounds = (
  b: xBounds.Bounds,
  conversion?: unit.Conversion,
): xBounds.Bounds =>
  conversion == null || !xBounds.isFinite(b)
    ? b
    : { lower: conversion.value(b.lower), upper: conversion.value(b.upper) };

/** @returns the scale of recorded values, for a scale of values on the axis. */
export const scale = (
  s: xScale.Transform,
  conversion?: unit.Conversion,
): xScale.Transform =>
  conversion == null
    ? s
    : xScale.Transform.magnify(s.dim(conversion.slope)).translate(
        s.pos(conversion.offset),
      );

/** Tells how the samples of a line show on an axis that draws in one unit. */
export class Converter {
  /** The units of the channel that the line reads. */
  labels?: telem.UnitLabels;
  private readonly shown = new Map<string, unit.Shown>();

  /** @param units - the unit of the axis. Empty draws every sample as recorded. */
  constructor(readonly units: string) {}

  /**
   * @returns how the samples of series show. Series in one unit get one conversion, so
   * a compare by reference holds.
   */
  of(series: Series): unit.Shown {
    const recorded = telem.unitOf(series, this.labels);
    let shown = this.shown.get(recorded);
    if (shown == null) {
      shown = unit.show(recorded, this.units);
      this.shown.set(recorded, shown);
    }
    return shown;
  }
}

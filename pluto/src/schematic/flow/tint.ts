// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * TINT holds how strongly a medium's color fills the inside of a line or a vessel.
 * rest fills what holds a medium at rest: a line that does not move, the empty part of
 * a vessel, a shut valve, a stopped pump, and the inside of a fitting. moving fills a
 * moving liquid line, and level fills the liquid in a tank.
 */
export const TINT = { rest: 0.1, moving: 0.4, level: 0.65 } as const;

// Each line contents value as a share of a moving liquid's tint: empty, gas, liquid,
// and two phase.
const SHARE = [0, 0.35, 1, 0.65];

/**
 * @param contents - The value of the line's contents state.
 * @param moving - Whether the medium in the line moves.
 * @returns the opacity of the line's tint, or undefined for a contents value that has
 * no tint.
 */
export const lineTint = (contents: number, moving: boolean): number | undefined => {
  const share = SHARE[contents];
  if (share == null) return undefined;
  if (share === 0) return 0;
  return moving ? share * TINT.moving : TINT.rest;
};

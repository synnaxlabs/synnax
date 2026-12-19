// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Locator } from "playwright";

import type { Rect } from "@/timeline";

/** box returns the bounding box of a locator, and throws when it is not on screen. */
export const box = async (locator: Locator): Promise<Rect> => {
  const b = await locator.boundingBox();
  if (b == null) throw new Error(`${String(locator)} is not on screen`);
  return b;
};

/** union returns the smallest rect that holds every locator's bounding box. */
export const union = async (...locators: Locator[]): Promise<Rect> => {
  const boxes = await Promise.all(locators.map(box));
  const left = Math.min(...boxes.map((b) => b.x));
  const top = Math.min(...boxes.map((b) => b.y));
  const right = Math.max(...boxes.map((b) => b.x + b.width));
  const bottom = Math.max(...boxes.map((b) => b.y + b.height));
  return { x: left, y: top, width: right - left, height: bottom - top };
};

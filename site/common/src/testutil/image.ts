// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type MockInstance, vi } from "vitest";

import { image } from "../image";

/** Gives every image the given size, in place of the recorded sizes. */
export const stubImageSize = (
  width: number,
  height: number,
): MockInstance<typeof image.size> =>
  vi.spyOn(image, "size").mockReturnValue({ width, height });

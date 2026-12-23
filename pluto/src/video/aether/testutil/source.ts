// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { VideoCodec } from "@synnaxlabs/x";

import { telemTest } from "@/telem/aether/testutil";
import type { VideoSource, VideoSourceSpec } from "@/video/aether/telem/types";

/** Stands in for a decoder: the spec sets each picture. */
export class TestVideoSource
  extends telemTest.TestSource<VideoFrame | null>
  implements VideoSource
{
  unsupported?: VideoCodec;
  held = false;

  constructor() {
    super(null);
  }

  setHeld(held: boolean): void {
    this.held = held;
  }

  /** The spec that resolves to this source. */
  get spec(): VideoSourceSpec {
    return {
      type: telemTest.TEST_SOURCE_TYPE,
      props: { testId: this.id },
      variant: "source",
      valueType: "video",
    };
  }
}

/** @returns a stand-in for a picture of the size, for a canvas that records. */
export const picture = (displayWidth: number, displayHeight: number): VideoFrame =>
  ({ displayWidth, displayHeight }) as VideoFrame;

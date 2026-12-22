// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { VideoCodec } from "@synnaxlabs/x";
import * as z from "zod";

import { telem } from "@/telem/aether";

/**
 * A source of the newest decoded picture of a video channel, or null before one. The
 * end of its result is the time of the picture. The source owns the picture, and closes
 * it when a newer one arrives.
 */
export interface VideoSource extends telem.Source<VideoFrame | null> {
  /** The codec of the stream when this machine does not play it. */
  readonly unsupported?: VideoCodec;
  /**
   * Holds the source at its picture, or lets it follow the stream again. A held source
   * decodes nothing, and goes on from the newest keyframe.
   */
  setHeld?: (held: boolean) => void;
}

export const videoSourceSpecZ = telem.sourceSpecZ.extend({
  valueType: z.literal("video"),
});
export type VideoSourceSpec = z.infer<typeof videoSourceSpecZ>;

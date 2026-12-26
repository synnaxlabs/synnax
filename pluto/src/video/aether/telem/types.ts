// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TimeRange, TimeStamp, VideoCodec } from "@synnaxlabs/x";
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

/**
 * Plays the recorded samples of a video channel. It gives the picture at its position,
 * or the last one before it. Its value loads until the first seek lands.
 */
export interface VideoPlayer extends VideoSource {
  /** The time ranges that the channel holds video for, oldest first. */
  readonly recorded: TimeRange[];
  /** The time that the player stands at, or null while the view is live. */
  readonly position: TimeStamp | null;
  readonly playing: boolean;
  /** Whether a seek or a step is yet to land, so the picture can be an older one. */
  readonly seeking: boolean;
  /** Recorded seconds that play in one second. */
  readonly speed: number;
  /** Pauses at the time without a picture, so the view can keep the one it shows. */
  pauseAt: (time: TimeStamp) => void;
  /**
   * Moves to the time. From live, the player then plays on from there.
   * @param dragging - Shows the keyframe before the time, and the exact picture once
   * the drag rests. The clock stops until a seek with no drag.
   */
  seek: (time: TimeStamp, dragging?: boolean) => void;
  /** Pauses, and moves by the count of pictures, over a break in the recording. */
  step: (count: number) => void;
  /**
   * Plays on from the position, over a break in the recording. It pauses at the end of
   * the recording, and returns to live when the camera still records.
   */
  play: () => void;
  pause: () => void;
  setSpeed: (speed: number) => void;
  /** Returns to live. */
  live: () => void;
}

export const videoPlayerSpecZ = telem.sourceSpecZ.extend({
  valueType: z.literal("video-player"),
});
export type VideoPlayerSpec = z.infer<typeof videoPlayerSpecZ>;

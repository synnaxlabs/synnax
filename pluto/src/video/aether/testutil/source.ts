// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TimeRange, TimeStamp, VideoCodec } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import type {
  VideoPlayer,
  VideoPlayerSpec,
  VideoSource,
  VideoSourceSpec,
} from "@/video/aether/telem/types";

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

/** Stands in for a player: the spec sets the recording and each picture. */
export class TestVideoPlayer
  extends telemTest.TestSource<VideoFrame | null>
  implements VideoPlayer
{
  recorded: TimeRange[] = [];
  position: TimeStamp | null = null;
  playing = false;
  seeking = false;
  speed = 1;
  unsupported?: VideoCodec;
  held = false;

  constructor() {
    super(null);
    this.status = telem.LOADING_STATUS;
  }

  /** The spec that resolves to this player. */
  get spec(): VideoPlayerSpec {
    return {
      type: telemTest.TEST_SOURCE_TYPE,
      props: { testId: this.id },
      variant: "source",
      valueType: "video-player",
    };
  }

  /** Lands a seek on the picture of the time end, or on none. */
  land(picture: VideoFrame | null, end?: TimeStamp): void {
    this.status = telem.SUCCESS_STATUS;
    this.seeking = false;
    this.end = end;
    this.setValue(picture);
  }

  setHeld(held: boolean): void {
    this.held = held;
  }

  pauseAt(time: TimeStamp): void {
    this.move(time, false);
  }

  seek(time: TimeStamp, _dragging?: boolean): void {
    this.seeking = true;
    this.move(time, this.playing || this.position == null);
  }

  step(): void {
    this.move(this.position, false);
  }

  play(): void {
    if (this.recorded.length === 0) this.live();
    else this.move(this.position, true);
  }

  pause(): void {
    this.move(this.position, false);
  }

  setSpeed(speed: number): void {
    this.speed = speed;
    this.setValue(this.value().data);
  }

  live(): void {
    this.move(null, false);
  }

  private move(position: TimeStamp | null, playing: boolean): void {
    this.position = position;
    this.playing = playing;
    this.setValue(this.value().data);
  }
}

/** @returns a stand-in for a picture of the size, for a canvas that records. */
export const picture = (displayWidth: number, displayHeight: number): VideoFrame =>
  ({ displayWidth, displayHeight }) as VideoFrame;

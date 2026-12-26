// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { destructor } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import type {
  VideoPlayer,
  VideoPlayerSpec,
  VideoSource,
  VideoSourceSpec,
} from "@/video/aether/telem/types";

export class NoopVideoSource implements VideoSource {
  static readonly TYPE: string = "noop-video-source";

  value(): telem.Result<VideoFrame | null> {
    return telem.success(null);
  }

  cleanup(): void {}

  onChange(): destructor.Destructor {
    return () => {};
  }
}

export const noopVideoSourceSpec: VideoSourceSpec = {
  type: NoopVideoSource.TYPE,
  props: {},
  variant: "source",
  valueType: "video",
};

/** A player of a view with nothing to play. */
export class NoopVideoPlayer extends NoopVideoSource implements VideoPlayer {
  static override readonly TYPE: string = "noop-video-player";
  readonly recorded = [];
  readonly position = null;
  readonly playing = false;
  readonly seeking = false;
  readonly speed = 1;

  pauseAt(): void {}

  seek(): void {}

  step(): void {}

  play(): void {}

  pause(): void {}

  setSpeed(): void {}

  live(): void {}
}

export const noopVideoPlayerSpec: VideoPlayerSpec = {
  type: NoopVideoPlayer.TYPE,
  props: {},
  variant: "source",
  valueType: "video-player",
};

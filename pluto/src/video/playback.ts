// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

import type { video } from "@/video/aether";

/** The playback of a video view, and what moves it. */
export interface Playback extends video.PlaybackState {
  /** Pauses at the picture that shows, or plays on from it. */
  toggle: () => void;
  returnToLive: () => void;
  /** Pauses, and moves by the count of pictures. It needs a recording. */
  step: (count: number) => void;
  setSpeed: (speed: number) => void;
  /** What the picture says about its age, or null while the view shows none. */
  picture: { stale: boolean; time: string } | null;
}

const [PlaybackContext, usePlaybackContext] = context.create<Playback>({
  displayName: "Video.Playback",
  providerName: "Video.Base",
});
export { PlaybackContext };

/** @returns the playback of the enclosing video view. */
export const usePlayback = (): Playback => usePlaybackContext("Video.usePlayback");

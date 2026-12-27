// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type VideoCodec, videoCodecZ } from "@/telem/types.gen";

const HEADER_SIZE = 2;
const KEYFRAME_FLAG = 1;

/** One frame of encoded video, the content of a sample of a VIDEO series. */
export interface VideoSample {
  /**
   * One access unit in Annex B form. That of a keyframe starts with the parameter sets
   * that a decoder needs.
   */
  data: Uint8Array;
  codec: VideoCodec;
  /** True when the frame decodes without an earlier frame. */
  keyframe: boolean;
}

/** @returns the sample of a VIDEO series that holds the frame. */
export const encodeVideoSample = ({
  data,
  codec,
  keyframe,
}: VideoSample): Uint8Array<ArrayBuffer> => {
  const sample = new Uint8Array(HEADER_SIZE + data.length);
  sample[0] = keyframe ? KEYFRAME_FLAG : 0;
  sample[1] = codec;
  sample.set(data, HEADER_SIZE);
  return sample;
};

/**
 * @returns true if the sample of a VIDEO series holds a frame that decodes without an
 * earlier frame. A sample with no header holds none.
 */
export const isVideoKeyframe = (sample: Uint8Array): boolean =>
  ((sample[0] ?? 0) & KEYFRAME_FLAG) !== 0;

/**
 * @returns the frame in a sample of a VIDEO series. Its data is a view of the sample.
 * @throws if the sample is shorter than its header, or if its codec is unknown.
 */
export const decodeVideoSample = (sample: Uint8Array): VideoSample => {
  const [flags, code] = sample;
  if (flags == null || code == null)
    throw new Error(
      `a video sample starts with a ${HEADER_SIZE}-byte header, but this one has ${sample.length} bytes`,
    );
  const codec = videoCodecZ.safeParse(code);
  if (!codec.success) throw new Error(`a video sample has unknown codec ${code}`);
  return {
    data: sample.subarray(HEADER_SIZE),
    codec: codec.data,
    keyframe: isVideoKeyframe(sample),
  };
};

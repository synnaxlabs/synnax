// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { VideoCodec, type VideoSample } from "@synnaxlabs/x";

/** The name of each codec, as camera settings write it. */
export const CODEC_NAMES: Record<VideoCodec, string> = {
  [VideoCodec.h264]: "H.264",
  [VideoCodec.h265]: "H.265",
};

const H264_SPS = 7;
const H265_SPS = 33;
// The bytes that an H.265 SPS needs to name its profile and level.
const H265_PROFILE_SIZE = 15;

const hex = (byte: number): string => byte.toString(16).padStart(2, "0");

// Returns the first count bytes of the first unit that matches, from Annex B data. An
// encoder puts a 3 after two zeros so that a unit never holds a start code, and the
// bytes come back without it.
const readUnit = (
  data: Uint8Array,
  matches: (header: number) => boolean,
  count: number,
): number[] | null => {
  for (let i = 0; i + 3 < data.length; i++) {
    if (data[i] !== 0 || data[i + 1] !== 0 || data[i + 2] !== 1) continue;
    i += 3;
    if (!matches(data[i])) continue;
    const unit: number[] = [];
    for (let zeros = 0; i < data.length && unit.length < count; i++) {
      const byte = data[i];
      if (zeros >= 2 && byte <= 1) break;
      if (zeros >= 2 && byte === 3) {
        zeros = 0;
        continue;
      }
      zeros = byte === 0 ? zeros + 1 : 0;
      unit.push(byte);
    }
    return unit.length === count ? unit : null;
  }
  return null;
};

const h264String = (data: Uint8Array): string | null => {
  const sps = readUnit(data, (h) => (h & 0x1f) === H264_SPS, 4);
  return sps && `avc1.${sps.slice(1).map(hex).join("")}`;
};

// Follows ISO/IEC 14496-15, Annex E.3.
const h265String = (data: Uint8Array): string | null => {
  const isSPS = (h: number): boolean => ((h >> 1) & 0x3f) === H265_SPS;
  const sps = readUnit(data, isSPS, H265_PROFILE_SIZE);
  if (sps == null) return null;
  const space = ["", "A", "B", "C"][sps[3] >> 6];
  const tier = (sps[3] & 0x20) === 0 ? "L" : "H";
  // The string gives the compatibility flags in reverse bit order.
  let flags = 0;
  for (let bit = 0; bit < 32; bit++)
    if ((sps[4 + (bit >> 3)] >> (7 - (bit & 7))) & 1) flags += 2 ** bit;
  const constraints = sps.slice(8, 14);
  while (constraints.at(-1) === 0) constraints.pop();
  return [
    `hev1.${space}${sps[3] & 0x1f}`,
    flags.toString(16),
    `${tier}${sps[14]}`,
    ...constraints.map((byte) => byte.toString(16)),
  ].join(".");
};

/**
 * @returns the WebCodecs name of the codec, profile, and level of a keyframe, such as
 * avc1.42e01f, or null when the keyframe does not hold the settings that name them.
 */
export const codecString = ({ codec, data }: VideoSample): string | null =>
  codec === VideoCodec.h264 ? h264String(data) : h265String(data);

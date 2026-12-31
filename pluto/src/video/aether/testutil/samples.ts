// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { VideoCodec, type VideoSample } from "@synnaxlabs/x";

const sample = (codec: VideoCodec, keyframe: boolean, base64: string): VideoSample => ({
  keyframe,
  codec,
  data: Uint8Array.from(atob(base64), (c) => c.charCodeAt(0)),
});

/**
 * Eight 64x64 frames of H.264: four of red, then four of blue. Each four starts with a
 * keyframe.
 */
export const H264: VideoSample[] = [
  sample(
    VideoCodec.h264,
    true,
    "AAAAAWdCwArZBCbARAAAAwAEAAADACA8SJkgAAAAAWjLg8sgAAAAAWWIhAS8RigACovHAAEo2OAAL60nJyddddddddddddeA",
  ),
  sample(VideoCodec.h264, false, "AAAAAUGaOAl4Rg=="),
  sample(VideoCodec.h264, false, "AAAAAUGaVAI+EYA="),
  sample(VideoCodec.h264, false, "AAAAAUGaYBDwjA=="),
  sample(
    VideoCodec.h264,
    true,
    "AAAAAWdCwArZBCbARAAAAwAEAAADACA8SJkgAAAAAWjLg8sgAAAAAWWIggFPEYoAA4mxwABoCjgACLvJycnXXXXXXXXXXXXg",
  ),
  sample(VideoCodec.h264, false, "AAAAAUGaOAl4Rg=="),
  sample(VideoCodec.h264, false, "AAAAAUGaVAI+EYA="),
  sample(VideoCodec.h264, false, "AAAAAUGaYBDwjA=="),
];

/** Two 32x32 frames of green H.264. The first is a keyframe. */
export const SMALL: VideoSample[] = [
  sample(
    VideoCodec.h264,
    true,
    "AAAAAWdCwArZCWwEQAAAAwBAAAADAQPEiZIAAAABaMuDyyAAAAABZYiEBTxGKAALSscAATMY4AAoNyddeA==",
  ),
  sample(VideoCodec.h264, false, "AAAAAUGaOAl5YA=="),
];

/**
 * One group of 32 frames of 64x64 H.264: 16 of red, then 16 of blue. Only the first is
 * a keyframe.
 */
export const LONG: VideoSample[] = [
  "AAAAAWdCwAqmERCbARAAAAMAEAAAAwFA8SJhGAAAAAFoyEIPLIAAAAABZYiCB/iMUAATfY4AAjgxwABVyvvvrrrrrrrrrrrrwA==",
  "AAAAAUGaHA/wjA==",
  "AAAAAUGaKgP8Iw==",
  "AAAAAUGaOwP8Iw==",
  "AAAAAUGaSQD/CMA=",
  "AAAAAUGaWUD/CMA=",
  "AAAAAUGaaYD/CMA=",
  "AAAAAUGaecD/CMA=",
  "AAAAAUGaiIA/wjA=",
  "AAAAAUGamJA/wjA=",
  "AAAAAUGaqKA/wjA=",
  "AAAAAUGauLA/wjA=",
  "AAAAAUGayMA/wjA=",
  "AAAAAUGa2NA/wjA=",
  "AAAAAUGa6OA7wjA=",
  "AAAAAUGa+PA3wjA=",
  "AAAAAUGbAB/xuKAALSMcAAVco4AAhg4nxPifP5/P5/P5/P5/P5/P5/A=",
  "AAAAAUGbEB/hGA==",
  "AAAAAUGbIB/hGA==",
  "AAAAAUGbMB/hGA==",
  "AAAAAUGbQB/hGA==",
  "AAAAAUGbUB/hGA==",
  "AAAAAUGbYB/hGA==",
  "AAAAAUGbcB/hGA==",
  "AAAAAUGbgB/hGA==",
  "AAAAAUGbkB/hGA==",
  "AAAAAUGboB/hGA==",
  "AAAAAUGbsB/hGA==",
  "AAAAAUGbwB/hGA==",
  "AAAAAUGb0B/hGA==",
  "AAAAAUGb4B3hGA==",
  "AAAAAUGb8BvhGA==",
].map((data, i) => sample(VideoCodec.h264, i === 0, data));

/** The frames of {@link H264}, in H.265. */
export const H265: VideoSample[] = [
  sample(
    VideoCodec.h265,
    true,
    "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAHpKAkAAAAAFCAQEBYAAAAwCQAAADAAADAB6gIIEFlkqSTK8BaAgAAAMACAAAAwAgQAAAAAFEAcFytCJAAAAAASgBr1j5ZkT//JN7/jP1DxDHD+b4",
  ),
  sample(VideoCodec.h265, false, "AAAAAQIB0Al+EMaw+Gw="),
  sample(VideoCodec.h265, false, "AAAAAQIB0BH/1EMGkPhs"),
  sample(VideoCodec.h265, false, "AAAAAQIB0Bif/cQwGkD4bA=="),
  sample(
    VideoCodec.h265,
    true,
    "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAHpKAkAAAAAFCAQEBYAAAAwCQAAADAAADAB6gIIEFlkqSTK8BaAgAAAMACAAAAwAgQAAAAAFEAcFytCJAAAAAASgBr3jrAoJ//e7Wg9XUT+JPUVHn",
  ),
  sample(VideoCodec.h265, false, "AAAAAQIB0Al+EMaQ+Gw="),
  sample(VideoCodec.h265, false, "AAAAAQIB0BH/1EMGsPhs"),
  sample(VideoCodec.h265, false, "AAAAAQIB0Bif/cQwGkD4bA=="),
];

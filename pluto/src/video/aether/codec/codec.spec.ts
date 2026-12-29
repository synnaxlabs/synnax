// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { VideoCodec } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { codec } from "@/video/aether/codec";
import { videoTest } from "@/video/aether/testutil";

const { H264, H265 } = videoTest;

const h264 = (...data: number[]): string | null =>
  codec.stringOf({
    codec: VideoCodec.h264,
    keyframe: true,
    data: new Uint8Array(data),
  });

const h265 = (...data: number[]): string | null =>
  codec.stringOf({
    codec: VideoCodec.h265,
    keyframe: true,
    data: new Uint8Array(data),
  });

describe("codec.stringOf", () => {
  describe("H.264", () => {
    it("should name the profile, constraints, and level", () => {
      expect(codec.stringOf(H264[0])).toEqual("avc1.42c00a");
      expect(h264(0, 0, 0, 1, 0x67, 0x64, 0x00, 0x28)).toEqual("avc1.640028");
    });

    it("should find the SPS after other units", () => {
      const delimiter = [0, 0, 0, 1, 9, 0xf0];
      expect(h264(...delimiter, 0, 0, 1, 0x67, 0x4d, 0x40, 0x1f)).toEqual(
        "avc1.4d401f",
      );
    });

    it.each([
      ["no SPS", [0, 0, 1, 0x65, 1, 2, 3]],
      ["an SPS that is cut short", [0, 0, 1, 0x67, 0x42]],
      ["no start code", [0x67, 0x42, 0xc0, 0x1f]],
      ["no data", []],
    ])("should return null for %s", (_, data) => {
      expect(h264(...data)).toBeNull();
    });
  });

  describe("H.265", () => {
    const START = [0, 0, 0, 1, 0x42, 1];

    it("should name the profile of a real stream", () => {
      expect(codec.stringOf(H265[0])).toMatch(/^hev1\.1\.6\.L\d+\.90$/);
    });

    it("should read the level past the bytes that prevent a start code", () => {
      const sps = [1, 0x01, 0x60, 0, 0, 3, 0, 0x90, 0, 0, 3, 0, 0, 3, 0, 93];
      expect(h265(...START, ...sps)).toEqual("hev1.1.6.L93.90");
    });

    it("should name a Main 10 profile of the high tier", () => {
      const sps = [1, 0x22, 0x20, 0, 0, 3, 0, 0xb0, 0, 0, 3, 0, 0, 3, 0, 153];
      expect(h265(...START, ...sps)).toEqual("hev1.2.4.H153.b0");
    });

    it("should name a profile space and drop only the last zero constraints", () => {
      const sps = [1, 0x41, 0x60, 0, 0, 3, 0, 0x90, 0, 8, 0, 0, 3, 0, 93];
      expect(h265(...START, ...sps)).toEqual("hev1.A1.6.L93.90.0.8");
    });

    it("should return null for an SPS that is cut short", () => {
      expect(h265(...START, 1, 0x01, 0x60)).toBeNull();
      const next = [0, 0, 0, 1, 0x44, ...Array.from({ length: 20 }, () => 7)];
      expect(h265(...START, 1, 0x01, 0x60, ...next)).toBeNull();
    });
  });
});

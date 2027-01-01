// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import {
  DataType,
  decodeVideoSample,
  encodeVideoSample,
  isVideoKeyframe,
  Series,
  type VideoCodec,
} from "@/telem";

interface Vectors {
  frames: Array<{
    name: string;
    codec: VideoCodec;
    keyframe: boolean;
    data: string;
    sample: string;
  }>;
  invalid: Array<{ name: string; sample: string; error: string }>;
}

// The vectors are shared with every other language.
const VECTORS_URL = new URL(
  "../../../testdata/telem/video_sample.json",
  import.meta.url,
);
const { frames, invalid } = JSON.parse(readFileSync(VECTORS_URL, "utf-8")) as Vectors;

const fromHex = (hex: string): Uint8Array<ArrayBuffer> =>
  new Uint8Array(Buffer.from(hex, "hex"));

describe("video", () => {
  describe("encodeVideoSample", () => {
    it.each(frames)("should encode $name", ({ data, sample, codec, keyframe }) => {
      expect(encodeVideoSample({ data: fromHex(data), codec, keyframe })).toEqual(
        fromHex(sample),
      );
    });
  });

  describe("decodeVideoSample", () => {
    it.each(frames)("should decode $name", ({ data, sample, codec, keyframe }) => {
      expect(decodeVideoSample(fromHex(sample))).toEqual({
        data: fromHex(data),
        codec,
        keyframe,
      });
    });

    it.each(invalid)("should throw for a sample with $name", ({ sample, error }) => {
      expect(() => decodeVideoSample(fromHex(sample))).toThrow(error);
    });
  });

  describe("isVideoKeyframe", () => {
    it.each(frames)("should read the flag of $name", ({ sample, keyframe }) => {
      expect(isVideoKeyframe(fromHex(sample))).toBe(keyframe);
    });

    it("should be true for a keyframe of an unknown codec", () => {
      expect(isVideoKeyframe(new Uint8Array([1, 250]))).toBe(true);
    });

    it("should be false for a sample with no header", () => {
      expect(isVideoKeyframe(new Uint8Array())).toBe(false);
    });
  });

  describe("VIDEO series", () => {
    const samples = frames.map(({ sample }) => fromHex(sample));

    it("should keep the bytes of each sample", () => {
      const s = new Series({ data: samples, dataType: DataType.VIDEO });
      expect(s.length).toBe(samples.length);
      for (const [i, sample] of samples.entries())
        expect(s.at(i, true)).toEqual(sample);
      expect(Array.from(s)).toEqual(samples);
    });

    it("should refuse a sample that is not a Uint8Array", () => {
      expect(() => new Series({ data: ["a"], dataType: DataType.VIDEO })).toThrow(
        "a video series accepts only Uint8Array samples",
      );
    });

    it("should not convert to strings", () => {
      const s = new Series({ data: samples, dataType: DataType.VIDEO });
      expect(() => s.as("string")).toThrow(
        "cannot convert series of type video to string",
      );
    });
  });
});

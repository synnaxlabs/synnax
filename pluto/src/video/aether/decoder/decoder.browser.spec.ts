// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { encodeVideoSample, VideoCodec, type VideoSample } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { decoder } from "@/video/aether/decoder";
import { videoTest } from "@/video/aether/testutil";

const { colorOf, H264, H265, SMALL } = videoTest;

describe("Decoder", () => {
  const pictures: VideoFrame[] = [];
  const tags: number[] = [];
  const errors: Array<[string, VideoCodec | undefined]> = [];
  let current: decoder.Decoder<number>;

  const open = (lowLatency = true): decoder.Decoder<number> => {
    current = new decoder.Decoder<number>({
      lowLatency,
      onPicture: (p, tag) => {
        pictures.push(p);
        tags.push(tag);
      },
      onError: (e, unsupported) => errors.push([e.message, unsupported]),
    });
    return current;
  };

  const decode = (d: decoder.Decoder<number>, sample: VideoSample, tag: number): void =>
    d.decode(encodeVideoSample(sample), tag);

  const feed = (
    d: decoder.Decoder<number>,
    samples: VideoSample[],
    start = 0,
  ): void => {
    for (const [i, s] of samples.entries()) decode(d, s, start + i * 1000);
  };

  afterEach(() => {
    current.close();
    for (const p of pictures.splice(0)) p.close();
    tags.length = 0;
    errors.splice(0);
  });

  it("should decode every H.264 sample in order, each with its tag", async () => {
    feed(open(), H264, 5000);
    await expect.poll(() => pictures.length).toEqual(8);
    expect(tags).toEqual(H264.map((_, i) => 5000 + i * 1000));
    expect(pictures.map(colorOf)).toEqual([
      ...Array.from({ length: 4 }, () => "red"),
      ...Array.from({ length: 4 }, () => "blue"),
    ]);
    expect(pictures[0].displayWidth).toEqual(64);
    expect(errors).toEqual([]);
  });

  it("should decode H.265, or name it as the codec that does not play", async () => {
    feed(open(), H265);
    await expect.poll(() => pictures.length === 8 || errors.length > 0).toBe(true);
    if (errors.length > 0) expect(errors[0][1]).toEqual(VideoCodec.h265);
    else expect(colorOf(pictures[7])).toEqual("blue");
  });

  it("should give every picture by the end of a flush, then decode on", async () => {
    const d = open(false);
    feed(d, H264.slice(0, 4));
    await d.flush();
    expect(pictures).toHaveLength(4);
    feed(d, H264.slice(4), 10_000);
    await d.flush();
    expect(pictures.map(colorOf).at(-1)).toEqual("blue");
    expect(pictures).toHaveLength(8);
  });

  it("should tell when fewer samples wait, also when they fail", async () => {
    const waiting: number[] = [];
    current = new decoder.Decoder<number>({
      onPicture: (p) => p.close(),
      onError: () => {},
      onDequeue: () => waiting.push(current.pending),
    });
    feed(current, H264);
    expect(current.pending).toBeGreaterThan(0);
    await expect.poll(() => waiting.at(-1)).toBe(0);
    const [keyframe, ...rest] = H264;
    waiting.length = 0;
    const broken = { ...keyframe, data: keyframe.data.slice(0, 40).fill(1, 12) };
    feed(current, [broken, ...rest.slice(0, 3)], 10_000);
    await expect.poll(() => waiting.at(-1)).toBe(0);
  });

  it("should end a flush that a close or a failed sample interrupts", async () => {
    const d = open(false);
    feed(d, H264);
    const flushed = d.flush();
    d.close();
    await flushed;
    await d.flush();
    expect(errors).toEqual([]);
  });

  it("should end a flush of a decoder that it replaces", async () => {
    const d = open(false);
    feed(d, H264.slice(0, 4));
    const flushed = d.flush();
    // Another level in the sequence parameter set needs another decoder.
    const data = H264[4].data.slice();
    data[data.indexOf(0x67) + 3] = 11;
    decode(d, { ...H264[4], data }, 10_000);
    await expect(flushed).resolves.toBeUndefined();
  });

  it("should give each picture the tag of its sample, in any order of tags", async () => {
    const d = open();
    const order = [7000, 7000, 10, 9000, 3, 3, 2, 1];
    for (const [i, s] of H264.entries()) decode(d, s, order[i]);
    await expect.poll(() => pictures.length).toEqual(8);
    expect(tags).toEqual(order);
    expect(pictures.slice(4).map(colorOf)).toEqual(["blue", "blue", "blue", "blue"]);
    expect(errors).toEqual([]);
  });

  it.each([
    ["no header", new Uint8Array([1]), "a video sample starts with a 2-byte header"],
    [
      "an unknown codec",
      new Uint8Array([1, 99]),
      "a video sample has unknown codec 99",
    ],
  ])("should wait for a keyframe after a sample with %s", async (_, bytes, message) => {
    const d = open();
    decode(d, H264[0], 0);
    await expect.poll(() => pictures.length).toEqual(1);
    d.decode(bytes, 1000);
    expect(errors).toEqual([[expect.stringContaining(message), undefined]]);
    feed(d, H264.slice(1), 2000);
    await expect.poll(() => pictures.length).toEqual(5);
    expect(pictures.slice(1).map(colorOf)).toEqual(["blue", "blue", "blue", "blue"]);
  });

  it("should skip the samples before the first keyframe", async () => {
    feed(open(), H264.slice(1));
    await expect.poll(() => pictures.length).toEqual(4);
    expect(pictures.map(colorOf)).toEqual(["blue", "blue", "blue", "blue"]);
    expect(errors).toEqual([]);
  });

  it("should follow a stream whose size changes at a keyframe", async () => {
    const d = open();
    feed(d, H264.slice(0, 4));
    await expect.poll(() => pictures.length).toEqual(4);
    feed(d, SMALL, 10_000);
    await expect.poll(() => pictures.length).toEqual(6);
    expect(pictures[5].displayWidth).toEqual(32);
    expect(colorOf(pictures[5])).toEqual("green");
    expect(errors).toEqual([]);
  });

  it("should report a keyframe with no settings and go on from the next", async () => {
    const d = open();
    decode(d, { ...H264[0], data: new Uint8Array([0, 0, 1, 0x65, 1, 2]) }, 0);
    expect(errors).toEqual([
      ["a keyframe holds no H.264 sequence parameter set", undefined],
    ]);
    feed(d, H264.slice(1), 1000);
    await expect.poll(() => pictures.length).toEqual(4);
  });

  // A browser can report a broken sample after it queued later ones, which it then
  // drops, so the stream goes on from a later keyframe.
  it("should go on from a later keyframe after a sample that does not decode", async () => {
    const d = open();
    decode(d, H264[0], 0);
    await expect.poll(() => pictures.length).toEqual(1);
    const data = H264[0].data.slice(0, -30).fill(0xff, -8);
    decode(d, { ...H264[0], data }, 1000);
    let time = 2000;
    await expect
      .poll(() => {
        feed(d, H264.slice(4), (time += 10_000));
        return pictures.some((p) => colorOf(p) === "blue");
      })
      .toBe(true);
  });

  describe("callbacks of the browser", () => {
    // Keeps the callbacks that each decoder gets, so a spec can call them itself.
    const inits: VideoDecoderInit[] = [];
    const decoders: VideoDecoder[] = [];
    beforeEach(() => {
      inits.length = 0;
      decoders.length = 0;
      class Recorded extends VideoDecoder {
        constructor(init: VideoDecoderInit) {
          super(init);
          inits.push(init);
          decoders.push(this);
        }
      }
      vi.stubGlobal("VideoDecoder", Recorded);
    });
    afterEach(() => vi.unstubAllGlobals());

    it("should report no error when the browser takes its decoder back", async () => {
      const d = open();
      feed(d, H264.slice(0, 4));
      await expect.poll(() => pictures.length).toEqual(4);
      inits[0].error(new DOMException("Codec reclaimed", "QuotaExceededError"));
      feed(d, H264.slice(1), 10_000);
      await expect.poll(() => pictures.length).toEqual(8);
      expect(pictures.slice(4).map(colorOf)).toEqual(["blue", "blue", "blue", "blue"]);
      expect(errors).toEqual([]);
    });

    it("should close each decoder that it replaces, and the last when it closes", async () => {
      const d = open();
      feed(d, H264.slice(0, 4));
      await expect.poll(() => pictures.length).toEqual(4);
      const data = H264[4].data.slice();
      data[data.indexOf(0x67) + 3] = 11;
      decode(d, { ...H264[4], data }, 10_000);
      expect(decoders.map((dec) => dec.state)).toEqual(["closed", "configured"]);
      // A late error of the first decoder does not stop the second.
      inits[0].error(new DOMException("broken", "EncodingError"));
      expect(decoders[1].state).toEqual("configured");
      d.close();
      expect(decoders[1].state).toEqual("closed");
    });

    it("should close a picture and drop an error that arrive after it closes", async () => {
      const d = open();
      decode(d, H264[0], 0);
      await expect.poll(() => pictures.length).toEqual(1);
      const late = pictures[0].clone();
      inits[0].error(new DOMException("broken", "EncodingError"));
      d.close();
      inits[0].output(late);
      inits[0].error(new DOMException("broken", "EncodingError"));
      await VideoDecoder.isConfigSupported({ codec: "avc1.42c00a" });
      await new Promise((resolve) => setTimeout(resolve, 50));
      expect(late.format).toBeNull();
      expect(pictures).toHaveLength(1);
      expect(errors).toEqual([]);
    });
  });

  it("should skip the samples after a keyframe that it cannot open", async () => {
    const d = open();
    feed(d, H264.slice(0, 4));
    await expect.poll(() => pictures.length).toEqual(4);
    decode(d, { ...H264[4], data: new Uint8Array([0, 0, 1, 0x65]) }, 10_000);
    expect(errors).toHaveLength(1);
    feed(d, H264.slice(1, 4), 20_000);
    await new Promise((resolve) => setTimeout(resolve, 100));
    expect(pictures).toHaveLength(4);
    expect(errors).toHaveLength(1);
  });

  it("should decode nothing after it closes", async () => {
    const d = open();
    decode(d, H264[0], 0);
    await expect.poll(() => pictures.length).toEqual(1);
    d.close();
    expect(d.pending).toEqual(0);
    feed(d, H264, 1000);
    expect(d.pending).toEqual(0);
    expect(errors).toEqual([]);
  });
});

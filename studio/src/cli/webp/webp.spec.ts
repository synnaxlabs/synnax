// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { webp } from "@/cli/webp";

const file = (chunk: string, header: (data: Buffer) => void): Buffer => {
  const buf = Buffer.alloc(40);
  buf.write("RIFF", 0, "latin1");
  buf.writeUInt32LE(32, 4);
  buf.write("WEBP", 8, "latin1");
  buf.write(chunk, 12, "latin1");
  header(buf.subarray(20));
  return buf;
};

describe("webp", () => {
  describe("dimensions", () => {
    it("should read the size of a lossy file", () => {
      const buf = file("VP8 ", (data) => {
        data.set([0x9d, 0x01, 0x2a], 3);
        data.writeUInt16LE(2560, 6);
        data.writeUInt16LE(1600, 8);
      });
      expect(webp.dimensions(buf)).toEqual({ width: 2560, height: 1600 });
    });

    it("should read the size of a lossless file", () => {
      const buf = file("VP8L", (data) => {
        data[0] = 0x2f;
        data.writeUInt32LE((2559 | (1599 << 14)) >>> 0, 1);
      });
      expect(webp.dimensions(buf)).toEqual({ width: 2560, height: 1600 });
    });

    it("should read the canvas size of an extended file", () => {
      const buf = file("VP8X", (data) => {
        data.writeUIntLE(2559, 4, 3);
        data.writeUIntLE(1599, 7, 3);
      });
      expect(webp.dimensions(buf)).toEqual({ width: 2560, height: 1600 });
    });

    it("should throw for a file that is not WebP", () => {
      expect(() => webp.dimensions(Buffer.alloc(40))).toThrow("not a WebP file");
    });
  });
});

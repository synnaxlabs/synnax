// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Runtime } from "@/platform/runtime";

// The Core stores pictures at this size, so it does not scale them again.
const SIDE = 256;

const EXTENSIONS = ["png", "jpg", "jpeg", "webp", "gif"];

/**
 * Lets the user pick a picture file, cuts the largest centered square out of it, and
 * shrinks that, so a photo of any size fits in one request. Applies the rotation that a
 * phone stores beside the photo, which the Core ignores. Returns a PNG file, so the
 * Core's JPEG is the only lossy copy, or null when the user picks nothing.
 * @throws if the browser cannot decode the file.
 */
export const pickPicture = async (): Promise<Uint8Array<ArrayBuffer> | null> => {
  const file = await Runtime.pickFiles({
    title: "Choose a picture",
    extension: EXTENSIONS,
  });
  if (file == null) return null;
  const bitmap = await createImageBitmap(new Blob([await file.read()]), {
    imageOrientation: "from-image",
  });
  const side = Math.min(bitmap.width, bitmap.height);
  const canvas = new OffscreenCanvas(SIDE, SIDE);
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("the browser has no 2D canvas");
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(
    bitmap,
    (bitmap.width - side) / 2,
    (bitmap.height - side) / 2,
    side,
    side,
    0,
    0,
    SIDE,
    SIDE,
  );
  bitmap.close();
  const png = await canvas.convertToBlob({ type: "image/png" });
  return new Uint8Array(await png.arrayBuffer());
};

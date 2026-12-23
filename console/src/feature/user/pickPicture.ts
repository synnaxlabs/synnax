// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Crop } from "@synnaxlabs/lyra/crop";

import { Runtime } from "@/platform/runtime";

/** The Core stores pictures at this size, so it does not scale them again. */
export const SIDE = 256;

// Keeps a 48 MP photo from holding 190 MB while the user frames it.
const MAX_SIDE = 4096;

const EXTENSIONS = ["png", "jpg", "jpeg", "webp", "gif"];

const createCanvas = (
  width: number,
  height: number,
): [OffscreenCanvas, OffscreenCanvasRenderingContext2D] => {
  const canvas = new OffscreenCanvas(width, height);
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("the browser has no 2D canvas");
  ctx.imageSmoothingQuality = "high";
  return [canvas, ctx];
};

/** Turns the picture upright: the Core ignores the rotation stored beside a photo. */
const decode = async (
  file: Uint8Array<ArrayBuffer> | File,
): Promise<OffscreenCanvas> => {
  const bitmap = await createImageBitmap(new Blob([file]), {
    imageOrientation: "from-image",
  });
  const scale = Math.min(1, MAX_SIDE / Math.max(bitmap.width, bitmap.height));
  const [canvas, ctx] = createCanvas(
    Math.max(1, Math.round(bitmap.width * scale)),
    Math.max(1, Math.round(bitmap.height * scale)),
  );
  ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  bitmap.close();
  return canvas;
};

/** @returns the picture after a clockwise quarter turn. */
export const rotatePicture = (picture: OffscreenCanvas): OffscreenCanvas => {
  const [canvas, ctx] = createCanvas(picture.height, picture.width);
  ctx.translate(canvas.width, 0);
  ctx.rotate(Math.PI / 2);
  ctx.drawImage(picture, 0, 0);
  return canvas;
};

/** A picture and the square of it to keep. */
export interface Framed {
  picture: OffscreenCanvas;
  square: Crop.Square;
}

/**
 * Lets the user pick a picture file and frame it. Shrinks the framed square, so a photo
 * of any size fits in one request, and returns it as a PNG file, so the Core's JPEG is
 * the only lossy copy.
 * @param frame - Asks the user for the square to keep. Null cancels.
 * @returns null when the user picks no file or cancels.
 * @throws if the browser cannot decode the file.
 */
export const pickPicture = async (
  frame: (picture: OffscreenCanvas) => Promise<Framed | null>,
): Promise<Uint8Array<ArrayBuffer> | null> => {
  const file = await Runtime.pickFiles({
    title: "Choose a picture",
    extension: EXTENSIONS,
  });
  if (file == null) return null;
  const framed = await frame(await decode(await file.read()));
  if (framed == null) return null;
  const { x, y, side } = framed.square;
  const [canvas, ctx] = createCanvas(SIDE, SIDE);
  ctx.drawImage(framed.picture, x, y, side, side, 0, 0, SIDE, SIDE);
  const png = await canvas.convertToBlob({ type: "image/png" });
  return new Uint8Array(await png.arrayBuffer());
};

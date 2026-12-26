// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** @returns the primary color at the center of a picture: red, green, or blue. */
export const colorOf = (picture: VideoFrame): string => {
  const ctx = new OffscreenCanvas(1, 1).getContext("2d")!;
  const { displayWidth: w, displayHeight: h } = picture;
  ctx.drawImage(picture, w / 2, h / 2, 1, 1, 0, 0, 1, 1);
  const rgb = [...ctx.getImageData(0, 0, 1, 1).data.slice(0, 3)];
  return ["red", "green", "blue"][rgb.indexOf(Math.max(...rgb))];
};

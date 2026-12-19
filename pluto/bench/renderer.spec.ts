// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { mountCanvas } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";

import type { RendererInfo } from "./page/protocol";
import { createCanvas } from "./page/renderer";

const UNMASKED_RENDERER = 0x9246;
const PLUTO_GPU = "the GPU of Pluto's context";

// A context with the debug and timer extensions, as a GPU context in Chromium has.
const GPU_RETURNS = {
  getExtension: (name: unknown) => {
    if (name === "WEBGL_debug_renderer_info")
      return { UNMASKED_RENDERER_WEBGL: UNMASKED_RENDERER };
    if (name === "EXT_disjoint_timer_query_webgl2") return {};
    return null;
  },
  getParameter: (p: unknown) => (p === UNMASKED_RENDERER ? PLUTO_GPU : "masked"),
};

const mount = (gpuMissing = false) => {
  const posted: RendererInfo[] = [];
  const mounted = mountCanvas({
    gpuMissing,
    returns: GPU_RETURNS,
    registry: { [canvas.Canvas.TYPE]: createCanvas((info) => posted.push(info)) },
  });
  return { ...mounted, posted };
};

describe("bench renderer", () => {
  it("should report the renderer of the GL context that Pluto's canvas draws with", () => {
    const { posted, calls } = mount();
    expect(posted).toEqual([
      {
        type: "renderer",
        renderer: PLUTO_GPU,
        timer: true,
        origin: performance.timeOrigin,
      },
    ]);
    expect(calls).toContainEqual({ op: "getParameter", args: [UNMASKED_RENDERER] });
  });

  it("should leave Pluto's context alive", () => {
    const { calls } = mount();
    expect(calls).not.toContainEqual({
      op: "getExtension",
      args: ["WEBGL_lose_context"],
    });
  });

  it("should report the renderer once", () => {
    const { posted, resize } = mount();
    resize(box.construct(0, 0, 50, 50));
    expect(posted).toHaveLength(1);
  });

  it("should report no renderer when the canvas has no WebGL2 context", () => {
    const { posted } = mount(true);
    expect(posted).toEqual([
      {
        type: "renderer",
        renderer: "none",
        timer: false,
        origin: performance.timeOrigin,
      },
    ]);
  });
});

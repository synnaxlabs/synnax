// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { aether } from "@/aether/aether";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";

import type { RendererInfo } from "./protocol";

const readRenderer = (gl: WebGL2RenderingContext | null): RendererInfo => {
  const info: RendererInfo = {
    type: "renderer",
    renderer: "none",
    timer: false,
    origin: performance.timeOrigin,
  };
  if (gl == null) return info;
  const debug = gl.getExtension("WEBGL_debug_renderer_info");
  info.renderer = String(
    gl.getParameter(debug == null ? gl.RENDERER : debug.UNMASKED_RENDERER_WEBGL),
  );
  info.timer = gl.getExtension("EXT_disjoint_timer_query_webgl2") != null;
  return info;
};

/**
 * @returns Pluto's canvas component, which also calls post once with the renderer of
 * the GL context that it draws with. A browser can give a context with other attributes
 * a different GPU, so the bench reads the context that Pluto made.
 */
export const createCanvas = (
  post: (info: RendererInfo) => void,
): typeof canvas.Canvas =>
  class extends canvas.Canvas {
    private posted = false;

    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      if (this.posted || !this.state.bootstrapped) return;
      this.posted = true;
      const { renderCtx } = this;
      post(readRenderer(renderCtx instanceof render.GLContext ? renderCtx.gl : null));
    }
  };

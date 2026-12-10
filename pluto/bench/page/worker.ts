// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";

import { Instrumentation, Logger, logThresholdFilter } from "@synnaxlabs/alamos";
import { SyntheticCore } from "@synnaxlabs/client/testutil/core";

import { aether } from "@/aether/aether";
import { LogFactory } from "@/log/aether";
import { pluto } from "@/pluto/aether";
import { telem } from "@/telem/aether";

import { isLive, parseCase } from "./cases";
import { BROADCAST, coreProps, type RendererInfo, TICK } from "./protocol";

const readRenderer = (): RendererInfo => {
  const info: RendererInfo = {
    type: "renderer",
    renderer: "none",
    timer: false,
    origin: performance.timeOrigin,
  };
  const gl = new OffscreenCanvas(1, 1).getContext("webgl2");
  if (gl == null) return info;
  const debug = gl.getExtension("WEBGL_debug_renderer_info");
  info.renderer = String(
    gl.getParameter(debug == null ? gl.RENDERER : debug.UNMASKED_RENDERER_WEBGL),
  );
  info.timer = gl.getExtension("EXT_disjoint_timer_query_webgl2") != null;
  gl.getExtension("WEBGL_lose_context")?.loseContext();
  return info;
};

const c = parseCase(self.location.search);
const core = new SyntheticCore(coreProps(c));
const client = { feed: core.openFeed(), channels: core.channels, now: core.now };

new BroadcastChannel(BROADCAST).postMessage(readRenderer());

aether.render({
  registry: {
    ...pluto.createRegistry(),
    // The provider has no Synnax client, so it serves the synthetic Core instead.
    [telem.PROVIDER_TYPE]: telem.createProvider(() =>
      telem.createFactory(client, [new LogFactory(client)]),
    ),
  },
  instrumentation: new Instrumentation({
    logger: new Logger({ filters: [logThresholdFilter("info")] }),
  }),
});

if (isLive(c)) setInterval(() => core.advance(TICK), TICK.milliseconds);

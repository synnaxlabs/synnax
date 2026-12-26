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
import { canvas } from "@/vis/canvas/aether";

import { isLive, parseCase } from "./cases";
import { BROADCAST, coreProps, TICK } from "./protocol";
import { createCanvas } from "./renderer";

const c = parseCase(self.location.search);
const core = new SyntheticCore(coreProps(c));
const client = {
  feed: core.openFeed(),
  channels: core.channels,
  readTimeRanges: async () => await Promise.resolve([]),
  now: core.now,
};

const renderer = new BroadcastChannel(BROADCAST);

aether.render({
  registry: {
    ...pluto.createRegistry(),
    [canvas.Canvas.TYPE]: createCanvas((info) => renderer.postMessage(info)),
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

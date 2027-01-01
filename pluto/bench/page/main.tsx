// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";
import "@synnaxlabs/lyra/dist/base.css";

import { SyntheticCore } from "@synnaxlabs/client/testutil/core";
import { box, sleep } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";

import { Pluto } from "@/pluto";
import { Canvas } from "@/vis/canvas";
import type { render } from "@/vis/render";

import { Case } from "./Case";
import { parseCase } from "./cases";
import {
  type Bench,
  BROADCAST,
  CANVAS,
  coreProps,
  type RendererInfo,
} from "./protocol";
import baseWorkerURL from "./worker?worker&url";

declare global {
  interface Window {
    bench: Bench;
  }
}

const spec = parseCase(location.search);
// The page needs only the channel keys of the Core that the worker serves.
const keys = new SyntheticCore(coreProps(spec)).data.map((ch) => ch.key);

const bench: Bench = {
  ready: false,
  renderer: null,
  stats: async () => null,
  messages: 0,
  moves: [],
  origin: performance.timeOrigin,
};
window.bench = bench;

new BroadcastChannel(BROADCAST).onmessage = (e: MessageEvent<RendererInfo>) => {
  bench.renderer = e.data;
};

const post = Reflect.get(Worker.prototype, "postMessage");
Object.defineProperty(Worker.prototype, "postMessage", {
  value(this: Worker, ...args: unknown[]): void {
    bench.messages++;
    Reflect.apply(post, this, args);
  },
});

addEventListener(
  "pointermove",
  (e) => bench.moves.push(e.timeStamp + performance.timeOrigin),
  { capture: true },
);

const workerURL = new URL(baseWorkerURL, location.href);
for (const [k, v] of new URLSearchParams(location.search))
  workerURL.searchParams.set(k, v);

const CANVAS_STYLE = { width: box.width(CANVAS), height: box.height(CANVAS) };
const POLL_MS = 20;

const Page = (): ReactElement => {
  const ref = useRef<Canvas.CanvasRef>(null);
  const [ready, setReady] = useState(false);
  useEffect(() => {
    let stopped = false;
    bench.stats = async (reset) => (await ref.current?.renderStats({ reset })) ?? null;
    // The case mounts once stats are on, so they record its first frame. A call times
    // out while the worker loads on a busy host, so the loop calls again.
    const enable = async (): Promise<void> => {
      while (!stopped) {
        const canvas = ref.current;
        let report: render.StatsReport | null = null;
        if (canvas != null)
          try {
            report = await canvas.renderStats({ enabled: true });
          } catch (e) {
            console.error(e);
          }
        if (report != null) return setReady(true);
        await sleep.sleep(POLL_MS);
      }
    };
    enable().catch(console.error);
    return () => {
      stopped = true;
    };
  }, []);
  useEffect(() => {
    bench.ready = ready;
  }, [ready]);
  return (
    <Canvas.Canvas ref={ref} style={CANVAS_STYLE}>
      {ready && <Case spec={spec} keys={keys} />}
    </Canvas.Canvas>
  );
};

const root = document.getElementById("root");
if (root == null) throw new Error("the bench page has no root element");
createRoot(root).render(
  <Pluto.Provider workerURL={workerURL}>
    <Page />
  </Pluto.Provider>,
);

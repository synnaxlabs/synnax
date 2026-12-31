// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import os from "node:os";
import path from "node:path";
import { setTimeout } from "node:timers/promises";
import { parseArgs } from "node:util";

import { buildCommit, buildHead, resolveCommit } from "@synnaxlabs/bench/build";
import { median } from "@synnaxlabs/bench/stats";
import { Synnax } from "@synnaxlabs/client";
import { testCore } from "@synnaxlabs/vite-plugin";
import type { Page } from "playwright";

import { ENGINES, type Session } from "./browser.ts";
import { forms } from "./forms.ts";
import { modals } from "./modals.ts";
import type { Action, Scenario } from "./scenario.ts";
import { serve } from "./serve.ts";

const SCENARIOS: Record<string, Scenario> = { forms, modals };

const CACHE = path.join(import.meta.dirname, ".cache");
const TARGET = { name: "console" };

const CORE = { ...testCore().synnaxTestCore, insecure: true };
const LOGIN = { username: "synnax", password: "synnax-test-password" };

// Monaco loads two seconds after the page, and its stylesheets change the costs.
const PRELOAD = 5000;
const SETTLE = 150;

interface Sample {
  cpu: number;
  fps: number;
  load: number;
}

interface Arm {
  name: string;
  session: Session;
  actions: Action[];
  samples: Map<string, Sample[]>;
  close: () => Promise<void>;
}

const settle = async (page: Page): Promise<void> => {
  await page.evaluate(
    () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))),
  );
  await setTimeout(SETTLE);
};

const openArm = async (
  name: string,
  dir: string,
  engine: string,
  scenario: Scenario,
  client: Synnax,
): Promise<Arm> => {
  // Each arm edits its own data, so no edit reaches the other page.
  const project = await scenario.create(client);
  const server = await serve(dir, CORE);
  const url = server.resolvedUrls?.local[0];
  if (url == null) throw new Error("the build has no local address");
  const session = await ENGINES[engine]();
  const { page, browser } = session;
  await page.goto(url);
  await page.getByLabel("Username", { exact: true }).fill(LOGIN.username);
  await page.getByLabel("Password", { exact: true }).fill(LOGIN.password);
  await page.getByRole("button", { name: "Log in" }).click();
  await page.getByPlaceholder("Search projects...").fill(project);
  await page.getByText(project, { exact: true }).click();
  const actions = await scenario.open(page);
  await setTimeout(PRELOAD);
  const close = async (): Promise<void> => {
    await browser.close();
    await server.close();
  };
  return { name, session, actions, samples: new Map(), close };
};

const countFrames = async (page: Page): Promise<() => Promise<number>> => {
  const count = await page.evaluateHandle(() => {
    const count = { frames: 0, start: performance.now(), done: false };
    const next = (): void => {
      count.frames++;
      if (!count.done) requestAnimationFrame(next);
    };
    requestAnimationFrame(next);
    return count;
  });
  return async () =>
    await count.evaluate((count) => {
      count.done = true;
      return (1000 * count.frames) / (performance.now() - count.start);
    });
};

const measure = async (arm: Arm, index: number): Promise<Sample> => {
  const { cpu, page } = arm.session;
  const { reset, act, steps, smooth } = arm.actions[index];
  await reset();
  await settle(page);
  const start = await cpu();
  const stop = smooth ? await countFrames(page) : null;
  await act();
  const fps = stop == null ? NaN : await stop();
  await settle(page);
  return { cpu: ((await cpu()) - start) / steps, fps, load: os.loadavg()[0] };
};

const summarize = (values: number[]): string =>
  `${median(values).toFixed(1)} (${Math.min(...values).toFixed(1)} to ` +
  `${Math.max(...values).toFixed(1)})`;

const report = (engine: string, arms: Arm[]): void => {
  const lines = arms[0].actions.map(({ name, smooth }) => {
    const of = (arm: Arm, key: keyof Sample): number[] =>
      arm.samples.get(name)?.map((sample) => sample[key]) ?? [];
    return {
      engine,
      action: name,
      ...Object.fromEntries(
        arms.flatMap((arm) => [
          [`${arm.name} ms per step`, summarize(of(arm, "cpu"))],
          ...(smooth ? [[`${arm.name} fps`, median(of(arm, "fps")).toFixed(0)]] : []),
        ]),
      ),
      load: summarize(arms.flatMap((arm) => of(arm, "load"))),
    };
  });
  console.table(lines);
};

const buildBase = (ref: string): string => {
  const sha = resolveCommit(ref);
  return buildCommit(TARGET, sha, path.join(CACHE, sha));
};

const { values } = parseArgs({
  options: {
    base: { type: "string", default: "main" },
    engine: { type: "string", default: Object.keys(ENGINES).join(",") },
    scenario: { type: "string", default: "forms" },
    rounds: { type: "string", default: "10" },
    "base-dir": { type: "string" },
    "head-dir": { type: "string" },
  },
});

const scenario = SCENARIOS[values.scenario];
if (scenario == null) throw new Error(`there is no scenario ${values.scenario}`);
const engines = values.engine.split(",");
for (const engine of engines)
  if (!(engine in ENGINES)) throw new Error(`cannot measure ${engine} on this machine`);
const dirs = {
  base: values["base-dir"] ?? buildBase(values.base),
  head: values["head-dir"] ?? buildHead(TARGET, path.join(CACHE, "head")),
};
const client = new Synnax({ ...CORE, ...LOGIN });
for (const engine of engines) {
  const arms: Arm[] = [];
  try {
    for (const [name, dir] of Object.entries(dirs))
      arms.push(await openArm(name, path.resolve(dir), engine, scenario, client));
    // Round 0 warms both pages up and is not kept.
    for (let round = 0; round <= Number(values.rounds); round++)
      for (let index = 0; index < arms[0].actions.length; index++)
        for (const arm of round % 2 === 0 ? arms : arms.toReversed()) {
          const sample = await measure(arm, index);
          if (round === 0) continue;
          const { name } = arm.actions[index];
          arm.samples.set(name, [...(arm.samples.get(name) ?? []), sample]);
        }
    report(engine, arms);
  } finally {
    for (const arm of arms) await arm.close();
  }
}
await client.close();

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { eachTheme, schedule } from "@/cli/schedule";
import type { Entry } from "@/manifest";

const entry = (id: string, extra: Partial<Entry> = {}): Entry => ({
  id,
  script: `scripts/${id}.ts`,
  ...extra,
});

/** log returns a callback that records when each call starts and ends. */
const log = () => {
  const calls: string[] = [];
  return {
    calls,
    record: async (name: string): Promise<void> => {
      calls.push(`start ${name}`);
      await new Promise((resolve) => setImmediate(resolve));
      calls.push(`end ${name}`);
    },
  };
};

describe("eachTheme", () => {
  it("should record both themes at once, each on its own port", async () => {
    const { calls, record } = log();
    await eachTheme(
      entry("a"),
      9095,
      async (theme, port) => await record(`${theme} ${port}`),
    );
    expect(calls).toEqual([
      "start light 9095",
      "start dark 9096",
      "end light 9095",
      "end dark 9096",
    ]);
  });

  it.each([
    ["is serial", { serial: true }],
    ["pins a port", { port: 9090 }],
  ])("should record one theme at a time when the entry %s", async (_, extra) => {
    const { calls, record } = log();
    await eachTheme(
      entry("a", extra),
      9090,
      async (theme, port) => await record(`${theme} ${port}`),
    );
    expect(calls).toEqual([
      "start light 9090",
      "end light 9090",
      "start dark 9090",
      "end dark 9090",
    ]);
  });

  it("should let the other theme finish before it throws", async () => {
    const { calls, record } = log();
    await expect(
      eachTheme(entry("a"), 9095, async (theme) => {
        if (theme === "light") throw new Error("the light capture failed");
        await record(theme);
      }),
    ).rejects.toThrow("the light capture failed");
    expect(calls).toEqual(["start dark", "end dark"]);
  });

  it("should throw both failures when both themes fail", async () => {
    const failures = { light: new Error("light"), dark: new Error("dark") };
    await expect(
      eachTheme(
        entry("a"),
        9095,
        async (theme) => await Promise.reject(failures[theme]),
      ),
    ).rejects.toMatchObject({ errors: [failures.light, failures.dark] });
  });
});

describe("schedule", () => {
  it("should give jobs that go at once two ports each", async () => {
    const ports: Record<string, number> = {};
    await schedule(
      [entry("a"), entry("b"), entry("c")],
      { jobs: 3, port: 9100 },
      async ({ id }, port) => {
        ports[id] = port;
        await new Promise((resolve) => setImmediate(resolve));
      },
    );
    expect(ports).toEqual({ a: 9100, b: 9102, c: 9104 });
  });

  it("should give an entry the port it pins", async () => {
    const ports: number[] = [];
    await schedule(
      [entry("a", { port: 9090 })],
      { jobs: 1, port: 9100 },
      async (_, port) => {
        ports.push(port);
        await Promise.resolve();
      },
    );
    expect(ports).toEqual([9090]);
  });

  it("should finish the entries that bind a fixed port before the others", async () => {
    const { calls, record } = log();
    await schedule(
      [entry("a"), entry("b", { serial: true }), entry("c", { port: 9090 })],
      { jobs: 4, port: 9100 },
      async ({ id }) => await record(id),
    );
    expect(calls).toEqual(["start b", "end b", "start c", "end c", "start a", "end a"]);
  });

  it("should report a failed entry and go on with the others", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const failure = new Error("the capture failed");
    const result = await schedule(
      [entry("a"), entry("b")],
      { jobs: 1, port: 9100 },
      async ({ id }) => {
        if (id === "a") throw failure;
        await Promise.resolve();
      },
    );
    expect(result).toEqual({ finished: ["b"], failed: ["a"] });
    expect(error).toHaveBeenCalledWith("a: FAILED", failure);
    error.mockRestore();
  });
});

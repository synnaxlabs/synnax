// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Transforms the module graph while the file loads, as a cold transform can take longer
// than the test timeout. Each case then only evaluates it again.
import "@/feature/task";

import { beforeEach, describe, expect, it, vi } from "vitest";

const flags = vi.hoisted((): { bus: boolean } => ({ bus: false }));

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return {
    FLAGS: {
      ...FLAGS,
      get bus() {
        return flags.bus;
      },
    },
  };
});

const BUS_PREFIXES = ["serial", "tcp", "udp"];

const BUS_COMMANDS = [
  "Create serial read task",
  "Create serial write task",
  "Create TCP read task",
  "Create TCP write task",
  "Create UDP read task",
  "Create UDP write task",
];

// The lists are built when the module loads, so each case loads it again.
const load = async () => {
  vi.resetModules();
  const { Task } = await import("@/feature/task");
  return {
    prefixes: Task.INTEGRATIONS.map(({ prefix }) => prefix),
    commands: Task.COMMANDS.map(({ commandName }) => commandName),
  };
};

describe("bus task integrations", () => {
  beforeEach(() => {
    flags.bus = false;
  });

  it("should leave out the bus task integrations and commands while the bus flag is off", async () => {
    const { prefixes, commands } = await load();
    for (const prefix of BUS_PREFIXES) expect(prefixes).not.toContain(prefix);
    for (const name of BUS_COMMANDS) expect(commands).not.toContain(name);
  });

  it("should list the bus task integrations and commands while the bus flag is on", async () => {
    flags.bus = true;
    const { prefixes, commands } = await load();
    expect(prefixes).toEqual(expect.arrayContaining(BUS_PREFIXES));
    expect(commands).toEqual(expect.arrayContaining(BUS_COMMANDS));
  });
});

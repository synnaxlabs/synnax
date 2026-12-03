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
import "@/feature/kafka";

import { beforeEach, describe, expect, it, vi } from "vitest";

const flags = vi.hoisted((): { typedKafkaClusters: boolean } => ({
  typedKafkaClusters: false,
}));

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return {
    FLAGS: {
      ...FLAGS,
      get typedKafkaClusters() {
        return flags.typedKafkaClusters;
      },
    },
  };
});

const NAME = "Connect Kafka cluster";

// The command list is built when the module loads, so each case loads it again.
const load = async () => {
  vi.resetModules();
  const { Kafka } = await import("@/feature/kafka");
  const matching = Kafka.Device.COMMANDS.filter(
    ({ commandName }) => commandName === NAME,
  );
  return { matching, typed: Kafka.Cluster.CONNECT_COMMAND };
};

describe("Kafka.Device.COMMANDS", () => {
  beforeEach(() => {
    flags.typedKafkaClusters = false;
  });

  it("should list the device connect command while the flag is off", async () => {
    const { matching, typed } = await load();
    expect(matching).toHaveLength(1);
    expect(matching[0]).not.toBe(typed);
  });

  it("should list only the typed connect command while the flag is on", async () => {
    flags.typedKafkaClusters = true;
    const { matching, typed } = await load();
    expect(matching).toEqual([typed]);
  });
});

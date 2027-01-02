// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication, resource } from "@synnaxlabs/client";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { clashesOf } from "@/feature/cluster/replication/clash";
import type { Item } from "@/feature/cluster/replication/tree";

const PUMPS = uuid.create();
const TANKS = uuid.create();

const createFolder = (name: string, items: Item[] = []): Item => {
  const key = uuid.create();
  return { id: { type: "group", key }, key: `group:${key}`, name, items };
};

const VALVES = createFolder("Valves");
const TEST = createFolder("Test", [VALVES]);
const TREES = new Map([[PUMPS, [TEST]]]);

const all = (core: string, ...targets: resource.ID[]): replication.policy.Source => ({
  core,
  everything: true,
  targets,
  except: [],
});

const only = (core: string, ...targets: resource.ID[]): replication.policy.Source => ({
  ...all(core, ...targets),
  everything: false,
});

const createPolicy = (
  every: boolean,
  ...cores: replication.policy.Source[]
): replication.policy.Policy => ({
  key: uuid.create(),
  every,
  cores,
  projects: [],
  samples: { type: "every" },
  saved: TimeStamp.now(),
});

const clash = (
  own: Pick<replication.policy.Policy, "every" | "cores">,
  ...others: replication.policy.Policy[]
): Record<string, string> =>
  Object.fromEntries(clashesOf(own, others, [PUMPS, TANKS], TREES));

describe("clashesOf", () => {
  it("should name the folder that another policy already copies", () => {
    const own = { every: false, cores: [only(PUMPS, TEST.id)] };
    expect(clash(own, createPolicy(false, only(PUMPS, TEST.id)))).toEqual({
      [PUMPS]: "Another policy already copies Test",
    });
  });

  it("should name a folder inside another one", () => {
    const own = { every: false, cores: [only(PUMPS, VALVES.id)] };
    expect(clash(own, createPolicy(false, all(PUMPS, VALVES.id)))).toEqual({
      [PUMPS]: "Another policy already copies Valves",
    });
  });

  it("should name both folders that two policies share", () => {
    const own = { every: false, cores: [only(PUMPS, TEST.id, VALVES.id)] };
    const other = createPolicy(false, only(PUMPS, VALVES.id, TEST.id));
    expect(clash(own, other)).toEqual({
      [PUMPS]: "Another policy already copies Test and Valves",
    });
  });

  it("should say it for everything of one Core", () => {
    const own = { every: false, cores: [all(PUMPS), only(TANKS, TEST.id)] };
    expect(clash(own, createPolicy(false, all(PUMPS)))).toEqual({
      [PUMPS]: "Another policy already copies everything",
    });
  });

  it("should say it for each Core that a policy for every Core copies", () => {
    expect(clash({ every: true, cores: [] }, createPolicy(true))).toEqual({
      [PUMPS]: "Another policy already copies everything",
      [TANKS]: "Another policy already copies everything",
    });
  });

  it("should allow a part of what another policy copies", () => {
    const own = { every: false, cores: [only(PUMPS, VALVES.id)] };
    const others = [createPolicy(true), createPolicy(false, only(PUMPS, TEST.id))];
    expect(clash(own, ...others)).toEqual({});
  });

  it("should allow the same folder of another Core", () => {
    const own = { every: false, cores: [only(TANKS, TEST.id)] };
    expect(clash(own, createPolicy(false, only(PUMPS, TEST.id)))).toEqual({});
  });
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link } from "@synnaxlabs/client";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { type Cluster, createCluster, type Reading } from "@/feature/cluster/members";

const createLink = (
  name: string,
  cluster: string,
  state: link.State = "connected",
): link.Link => {
  const key = uuid.create();
  return link.linkZ.parse({
    key,
    name,
    route: { type: "dial", address: { host: "central.example.com" } },
    secret: uuid.create(),
    status: {
      key,
      name,
      variant: "info",
      message: state,
      time: TimeStamp.now(),
      details: { link: key, state, cluster },
    },
  });
};

const reports = (...links: link.Link[]): Reading => ({
  report: { links, failed: [] },
  error: null,
});

const create = (
  links: link.Link[],
  readings: Record<link.Key, Reading> = {},
  isConnected = true,
): Cluster =>
  createCluster({
    here: { name: "Engine", failed: [] },
    isConnected,
    links,
    readings,
  });

/** The link of the picture between two Cores that are not this one. */
const between = ({ pairs }: Cluster, a: link.Link, b: link.Link) =>
  pairs.filter(({ ends }) => ends.includes(a.key) && ends.includes(b.key));

describe("createCluster", () => {
  const [pumps, central] = [uuid.create(), uuid.create()];

  it("should draw a link that two other Cores report once, in its worse state", () => {
    const a = createLink("Pumps", pumps);
    const b = createLink("Central", central);
    const cluster = create([a, b], {
      [a.key]: reports(createLink("Central", central)),
      [b.key]: reports(createLink("Pumps", pumps, "disconnected")),
    });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["disconnected"]);
    expect(cluster.pairs).toHaveLength(3);
  });

  it("should leave out a link to a Core that this one has no link to", () => {
    const a = createLink("Pumps", pumps);
    const { members, pairs } = create([a], {
      [a.key]: reports(createLink("Stranger", uuid.create())),
    });
    expect(members.map(({ name }) => name)).toEqual(["Engine", "Pumps"]);
    expect(pairs.map(({ ends }) => ends)).toEqual([[members[0].key, a.key]]);
  });

  it("should keep the links of a Core that went away, in an unknown state", () => {
    const a = createLink("Pumps", pumps, "disconnected");
    const b = createLink("Central", central);
    const cluster = create([a, b], { [a.key]: reports(createLink("C", central)) });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["unknown"]);
  });

  it("should say that a Core is silent when its link is up and it does not answer", () => {
    const a = createLink("Pumps", pumps);
    const { members } = create([a], {
      [a.key]: { report: null, error: new Error("too late") },
    });
    expect(members[1]).toMatchObject({ state: "silent", description: "too late" });
  });

  it("should show a Core with two links once, by the link that works", () => {
    const down = createLink("Old", pumps, "disconnected");
    const up = createLink("New", pumps);
    const { members } = create([down, up]);
    expect(members.map(({ name }) => name)).toEqual(["Engine", "New"]);
  });

  it("should not mark two other Cores while one link between them works", () => {
    const a = createLink("Pumps", pumps);
    const b = createLink("Central", central);
    const old = createLink("Old", central, "disconnected");
    const cluster = create([a, b], {
      [a.key]: reports(old, createLink("New", central)),
      [b.key]: reports(createLink("Pumps", pumps)),
    });
    expect(between(cluster, a, b).map(({ state }) => state)).toEqual(["connected"]);
  });

  it("should know no state while this Core is out of reach", () => {
    const { members, pairs } = create([createLink("Pumps", pumps)], {}, false);
    const states = [...members, ...pairs].map(({ state }) => state);
    expect(new Set(states)).toEqual(new Set(["unknown"]));
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { connection } from "@/connection";
import type { rack } from "@/rack";
import { createMismatchFinder } from "@/task/hold";

const RACK = 65537;

type Record = Omit<rack.Payload, "status">;

const createRecord = (version?: string): Record => ({
  key: RACK,
  name: "Stand 3",
  embedded: false,
  integrations: [],
  role: "",
  version,
});

interface FinderParams {
  core?: string;
  /** The version in the cache. */
  held?: string;
  /** The version on the Core. */
  stored?: string;
  live?: boolean;
}

/** Creates a finder on a connection and a table of racks that a spec sets. */
const createFinder = ({ core, held, stored = held, live = true }: FinderParams) => {
  const observer = new observe.Observer<connection.Status>();
  const createStatus = (nodeVersion?: string, checking = false): connection.Status => ({
    ...connection.DEFAULT_STATUS,
    variant: "success",
    details: { ...connection.DEFAULT_STATUS.details, nodeVersion, checking },
  });
  let status = createStatus(core);
  const retrieve = vi.fn(async (_: rack.Key[], opts?: { refresh?: boolean }) => [
    createRecord(opts?.refresh === true ? stored : held),
  ]);
  const find = createMismatchFinder({
    connection: {
      get status() {
        return status;
      },
      onChange: (cb) => observer.onChange(cb),
      retryNow: () => {},
    },
    cache: { live },
    racks: () => ({ retrieve }),
  });
  const setCore = (version: string, checking: boolean = false) => {
    status = createStatus(version, checking);
    observer.notify(status);
  };
  const refreshes = () =>
    retrieve.mock.calls.filter(([, opts]) => opts?.refresh === true).length;
  return { find, retrieve, refreshes, setCore };
};

describe("createMismatchFinder", () => {
  it.each([
    ["the same minor", { held: "0.62.1", core: "0.62.4" }],
    ["a development build of the Driver", { held: "0.0.0", core: "0.62.4" }],
    ["a development build of the Core", { held: "0.62.1", core: "0.0.0" }],
    ["a Driver with no version", { core: "0.62.4" }],
  ])("should find nothing in the cache for %s", async (_, params) => {
    const { find, refreshes } = createFinder(params);
    expect(await find(RACK)).toBeUndefined();
    expect(refreshes()).toBe(0);
  });

  it("should read no rack before the version of the Core is known", async () => {
    const { find, retrieve } = createFinder({ held: "0.62.1" });
    expect(await find(RACK)).toBeUndefined();
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("should return an error that names both versions", async () => {
    const { find, refreshes } = createFinder({ held: "0.62.1", core: "0.63.0" });
    expect(await find(RACK)).toMatchObject({
      message: "Driver 0.62.1 cannot work with Core 0.63.0",
      description:
        "Install the Driver release that matches the Core, then restart the Driver.",
    });
    expect(refreshes()).toBe(1);
  });

  it("should find nothing when only the cache holds the old version", async () => {
    const { find } = createFinder({ held: "0.62.1", stored: "0.63.0", core: "0.63.0" });
    expect(await find(RACK)).toBeUndefined();
  });

  it("should not trust the cache without a live change stream", async () => {
    const versions = { held: "0.63.0", stored: "0.62.1", core: "0.63.0" };
    const { find, retrieve } = createFinder({ ...versions, live: false });
    expect(await find(RACK)).toBeInstanceOf(Error);
    expect(retrieve).toHaveBeenCalledOnce();
  });

  it("should wait for the check that follows a reconnect", async () => {
    const { find, setCore } = createFinder({ held: "0.63.0", core: "0.62.1" });
    setCore("0.62.1", true);
    const found = find(RACK);
    setCore("0.63.0");
    expect(await found).toBeUndefined();
  });

  it("should find nothing when the caller cannot read the rack", async () => {
    const { find, retrieve } = createFinder({ held: "0.62.1", core: "0.63.0" });
    retrieve.mockRejectedValue(new Error("denied"));
    expect(await find(RACK)).toBeUndefined();
  });

  it("should find nothing for a rack that the Core leaves out", async () => {
    const { find, retrieve } = createFinder({ held: "0.62.1", core: "0.63.0" });
    retrieve.mockResolvedValue([]);
    expect(await find(RACK)).toBeUndefined();
  });
});

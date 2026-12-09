// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, id } from "@synnaxlabs/x";
import { expect } from "vitest";

import type Synnax from "@/client";
import { query } from "@/query";
import { createTestClient } from "@/testutil/client";
import { waitForStreamLive } from "@/testutil/connection";

/** Asserts the cached answer is live (present and not deleted) and returns it. */
export const expectLive = <D extends query.Data>(
  value: query.Cached<D> | undefined,
): D => {
  if (query.isLive<D>(value)) return value;
  const got = query.Deleted.matches<D>(value)
    ? `a deletion at ${value.deletedAt.toString()}`
    : "undefined";
  throw new Error(`expected a live cached answer, got ${got}`);
};

/** Asserts the cached answer is a deletion and returns it. */
export const expectDeleted = <D extends query.Data>(
  value: query.Cached<D> | undefined,
): query.Deleted<D> => {
  if (!query.Deleted.matches<D>(value)) throw new Error("expected a deleted answer");
  return value;
};

interface NameOrder {
  field: "name";
  descending: boolean;
}

/** The part of a resource client that {@link namesInOrder} uses. */
interface NameWatcher {
  watch: (params: { where: { name: { in: string[] } }; order?: NameOrder }) => {
    onChange: (handler: () => void) => destructor.Destructor;
    retrieve: () => Promise<unknown>;
    getCached: () => { records: Array<{ name: string }> } | undefined;
  };
}

/**
 * Watches a live list of the records with the names, creates them, and returns their
 * names in the order that the list holds them. Each name gets a unique prefix, so the
 * list holds no records of other specs. The result leaves the prefix out.
 * @param resource - Returns the resource client to watch.
 * @param create - Creates the records with the prefixed names.
 */
export const namesInOrder = async (
  resource: (client: Synnax) => NameWatcher,
  create: (client: Synnax, names: string[]) => Promise<unknown>,
  names: string[],
  order?: NameOrder,
): Promise<string[]> => {
  const client = createTestClient();
  await client.connect();
  await waitForStreamLive(client.connection);
  const prefix = id.create();
  const prefixed = names.map((name) => `${prefix}${name}`);
  const list = resource(client).watch({ where: { name: { in: prefixed } }, order });
  const close = list.onChange(() => {});
  try {
    await list.retrieve();
    await create(client, prefixed);
    const held = () =>
      list.getCached()?.records.map(({ name }) => name.slice(prefix.length)) ?? [];
    await expect.poll(() => held().length).toBe(names.length);
    return held();
  } finally {
    close();
  }
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PGlite } from "@electric-sql/pglite";
import { sql } from "drizzle-orm";
import { drizzle } from "drizzle-orm/pglite";
import { beforeAll, beforeEach, inject } from "vitest";

import { schema, type Store } from "@/server/db";

/** Memory is a store on an in-process Postgres. */
export interface Memory extends Store {
  /** clear deletes every row, keeping the schema. */
  clear: () => Promise<void>;
}

/** openMemory opens an in-process Postgres with the portal's migrations applied. */
export const openMemory = async (): Promise<Memory> => {
  const dump = new Blob([Buffer.from(inject("dbTemplate"), "base64")]);
  // Unlike the constructor, create waits for the start of Postgres.
  const db = drizzle(await PGlite.create({ loadDataDir: dump }), { schema });
  return {
    query: db,
    transact: async (fn) => await db.transaction(fn),
    clear: async () => {
      await db.execute(
        sql`TRUNCATE event, handoff, invitation, referral, activation, license,
          organization RESTART IDENTITY CASCADE`,
      );
    },
  };
};

/**
 * useMemory opens a store before the tests of the calling file or describe block, and
 * clears it before each test, ahead of the hooks added after the call. An open is slow,
 * so the describe blocks of a file share one store.
 */
export const useMemory = (): Memory => {
  const store = {} as Memory;
  beforeAll(async () => {
    Object.assign(store, await openMemory());
  });
  beforeEach(async () => await store.clear());
  return store;
};

/** failingEvents runs `body` while recording an event of `kind` fails. */
export const failingEvents = async <T>(
  store: Memory,
  kind: string,
  body: () => Promise<T>,
): Promise<T> => {
  await store.query.execute(
    sql.raw(`alter table event add constraint failing check (kind <> '${kind}')`),
  );
  try {
    return await body();
  } finally {
    await store.query.execute(sql`alter table event drop constraint failing`);
  }
};

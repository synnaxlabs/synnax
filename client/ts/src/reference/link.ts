// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import type { z } from "zod";

import { query } from "@/query";

/** The part of a record that decides which documents can link to it. */
export interface Target {
  key: record.Key;
  name: string;
  handle?: string;
  project?: string;
}

/** @returns the text that shows the record: its name, or its handle when it has none. */
export const displayName = ({ name, handle = "" }: Target): string =>
  name === "" ? handle : name;

/** The read surface of the client that owns the records. */
export interface Targets<Key extends record.Key> {
  retrieve: (request: ReturnType<typeof query.keysRequest<Key>>) => Promise<Target[]>;
  watch: (key: Key) => query.Live<Target>;
}

export interface LinkTypeParams<Link, Key extends record.Key> {
  /** What a person calls the record, such as "channel". */
  noun: string;
  /** Reads each link of this type, and no other value. */
  schema: z.ZodType<Link>;
  /** Reads the records that the links point to. */
  targets: Targets<Key>;
  /** Whether the key can name another record on another cluster, as a counter does. */
  local?: boolean;
  /** Whether the Core refuses a link to a deleted record. */
  strong?: boolean;
  /** @returns the key of the record, or undefined when the value links to none. */
  keyOf: (link: Link) => Key | undefined;
  /** @returns what replaces the link. Without it, the link is taken out. */
  without?: (link: Link) => unknown;
}

/** A type of link that an item of a document can hold to a record of the Core. */
export interface LinkType {
  noun: string;
  schema: z.core.$ZodType;
  local: boolean;
  strong: boolean;
  keyOf: (link: unknown) => record.Key | undefined;
  /** @returns what replaces the link, or undefined to take it out. */
  without: (link: unknown) => unknown;
  /** @returns the text that shows the record, or undefined when the client lacks it. */
  nameOf: (key: record.Key) => string | undefined;
  /** @returns the records in the Core, and the keys that the caller cannot read. */
  retrieve: (keys: record.Key[]) => Promise<{ found: Target[]; denied: record.Key[] }>;
}

/** Hides the types of the link and its key, so that one list can hold every type. */
export const createLinkType = <Link, Key extends record.Key>({
  noun,
  schema,
  targets,
  local = false,
  strong = false,
  keyOf,
  without,
}: LinkTypeParams<Link, Key>): LinkType => ({
  noun,
  schema,
  local,
  strong,
  keyOf: (link) => keyOf(link as Link),
  without: (link) => without?.(link as Link),
  nameOf: (key) => {
    const target = targets.watch(key as Key).getCached();
    return query.isLive(target) ? displayName(target) : undefined;
  },
  retrieve: async (keys) =>
    await query.fetchSurvivors(
      async (some) => await targets.retrieve(query.keysRequest(some as Key[])),
      keys,
    ),
});

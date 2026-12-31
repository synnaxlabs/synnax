// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type record, zod } from "@synnaxlabs/x";
import type { z } from "zod";

import { channel } from "@/channel";
import type { connection } from "@/connection";
import { enumeration } from "@/enumeration";
import type { query } from "@/query";
import {
  createLinkType,
  displayName,
  type LinkType,
  type Targets,
} from "@/reference/link";
import { schematic } from "@/schematic";

/** What a copy of the items of a document carries beside them, for a paste. */
export interface Carried {
  /** The cluster of the document that the items come from. */
  clusterKey: string;
  /** What replaces each named reference in the items, by the key of the record. */
  inlines: query.Inlines;
  /** The text that shows each record that the items link to, by its key. */
  names: Record<string, string>;
}

/** A record that the pasted items cannot link to. */
export interface LeftOut {
  /** What a person calls the record, such as "channel". */
  noun: string;
  /** The text that shows the record, or undefined when nothing knows it. */
  name?: string;
}

export interface PasteParams<T> {
  /** Reads the items. */
  schema: z.ZodType<T>;
  /** The items, as the copy holds them. */
  value: unknown;
  /** The project of the document that takes the items, or undefined for none. */
  project?: string;
  /** What the copy carries. A copy from an older version lacks parts of it. */
  carried: Partial<Carried>;
}

export interface Pasted<T> {
  /** The items, as the document can hold them. */
  value: T;
  /** Each record that the items lost their links to. */
  leftOut: LeftOut[];
}

export interface ClientParams {
  /** Holds the named colors and the text styles. */
  named: query.References;
  connection: connection.Handle;
  channels: Targets<channel.Key>;
  enumerations: Targets<enumeration.Key>;
  symbols: Targets<schematic.symbol.Key>;
  /** The documents that an off-page reference can open. */
  pages: Record<schematic.PageType, Targets<string>>;
}

interface Link {
  type: LinkType;
  key: record.Key;
}

/** The keys of the records that items link to, by the type of the link. */
type Links = Map<LinkType, Set<record.Key>>;

const addTo = (links: Links, { type, key }: Link): void => {
  const keys = links.get(type);
  if (keys == null) links.set(type, new Set([key]));
  else keys.add(key);
};

/** Carries the items of a document into another one, of any project and Core. */
export class Client implements query.References {
  private readonly params: ClientParams;
  /** Several types can share a schema. Then only one of them gives a link its key. */
  private readonly types = new Map<z.core.$ZodType, LinkType[]>();

  constructor(params: ClientParams) {
    this.params = params;
    const { channels, enumerations, symbols, pages } = params;
    const types = [
      createLinkType({
        noun: "channel",
        schema: channel.keyZ,
        targets: channels,
        local: true,
        keyOf: (key) => (key === 0 ? undefined : key),
      }),
      createLinkType({
        noun: "enumeration",
        schema: enumeration.keyZ,
        targets: enumerations,
        strong: true,
        keyOf: (key) => key,
      }),
      createLinkType({
        noun: "custom symbol",
        schema: schematic.symbol.customRefZ,
        targets: symbols,
        strong: true,
        keyOf: ({ key }) => key,
        without: ({ key }) => ({ type: "missing", key }),
      }),
      ...schematic.PAGE_TYPES.map((type) =>
        createLinkType({
          noun: "page",
          schema: schematic.pageZ,
          targets: pages[type],
          keyOf: (page) =>
            page.type === type && page.key !== "" ? page.key : undefined,
          without: (page) => ({ ...page, key: "" }),
        }),
      ),
    ];
    for (const type of types)
      this.types.set(type.schema, [...(this.types.get(type.schema) ?? []), type]);
  }

  inlinesIn(value: unknown): query.Inlines {
    return this.params.named.inlinesIn(value);
  }

  async fit<T>(value: T, project?: string, inlines?: query.Inlines): Promise<T> {
    return await this.params.named.fit(value, project, inlines);
  }

  /**
   * @param schema - Reads the items.
   * @returns what a copy of the items carries, for {@link paste}. It knows only the
   * records that this client holds.
   */
  copy<T>(schema: z.ZodType<T>, value: T): Carried {
    const names: Record<string, string> = {};
    for (const [type, keys] of this.linksIn(schema, value))
      for (const key of keys) {
        const name = type.nameOf(key);
        if (name != null) names[key] = name;
      }
    return { clusterKey: this.clusterKey, inlines: this.inlinesIn(value), names };
  }

  /**
   * Reads copied items as a document of the project can hold them. A named reference
   * that the document cannot hold becomes a fixed value, as {@link fit} does. Any other
   * link that it cannot hold goes, and with it an entry of a list that needs the link.
   *
   * A document can link to a global record and to a record of its own project. No link
   * to a channel of another cluster stays. The result does not report a link to a
   * deleted record, which stays only when the Core accepts it. In the same cluster, a
   * link to a record that the caller cannot read stays, but the Core refuses the write
   * unless the document already links to that record.
   *
   * @throws {ZodError} if the schema refuses the items.
   * @throws the error of a request for the records, unless it denies access.
   */
  async paste<T>(params: PasteParams<T>): Promise<Pasted<T>> {
    const { schema, project, carried } = params;
    const { inlines, names = {} } = carried;
    const value = schema.parse(await this.fit(params.value, project, inlines));
    const sameCluster =
      carried.clusterKey === this.clusterKey && carried.clusterKey !== "";
    const refused: Links = new Map();
    const leftOut = await Promise.all(
      [...this.linksIn(schema, value)].map(async ([type, keys]) => {
        // On another cluster, the key of a channel is the key of another channel.
        const { found, denied } =
          type.local && !sameCluster
            ? { found: [], denied: [] }
            : await type.retrieve([...keys]);
        const targets = new Map(found.map((target) => [target.key, target]));
        const out: LeftOut[] = [];
        for (const key of keys) {
          const target = targets.get(key);
          const missing = target == null && sameCluster;
          if (missing && (!type.strong || denied.includes(key))) continue;
          if (target != null && (target.project ?? project) === project) continue;
          addTo(refused, { type, key });
          if (missing) continue;
          const name = target == null ? names[key] : displayName(target);
          out.push({ noun: type.noun, name });
        }
        return out;
      }),
    );
    if (refused.size === 0) return { value, leftOut: [] };
    const fitted = zod.mapValues(schema, value, (s, v) => {
      const link = this.linkOf(s, v);
      if (link == null || !refused.get(link.type)?.has(link.key)) return v;
      return link.type.without(v);
    });
    return { value: schema.parse(fitted), leftOut: leftOut.flat() };
  }

  private get clusterKey(): string {
    return this.params.connection.status.details.clusterKey;
  }

  /** A check of a field clones the schema of its key, so the parents count too. */
  private typesOf(schema: z.core.$ZodType): LinkType[] {
    const types = this.types.get(schema);
    if (types != null) return types;
    const { parent } = schema._zod;
    return parent == null ? [] : this.typesOf(parent);
  }

  private linkOf(schema: z.core.$ZodType, value: unknown): Link | undefined {
    for (const type of this.typesOf(schema)) {
      const key = type.keyOf(value);
      if (key != null) return { type, key };
    }
    return undefined;
  }

  private linksIn<T>(schema: z.ZodType<T>, value: T): Links {
    const links: Links = new Map();
    zod.mapValues(schema, value, (s, v) => {
      const link = this.linkOf(s, v);
      if (link != null) addTo(links, link);
      return v;
    });
    return links;
  }
}

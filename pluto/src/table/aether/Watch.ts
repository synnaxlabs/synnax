// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { destructor } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { staleness } from "@/vis/staleness/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const readZ = z.object({
  key: z.string(),
  channel: z.number(),
  stalenessTimeout: z.number().positive(),
});

export const watchStateZ = z.object({
  /** What to watch. Every cell that loses its data the same way shares one. */
  reads: readZ.array(),
  /** The values that have a name. Null for cells that show no names, or none yet. */
  named: z.object({ value: z.number() }).array().nullable().default(null),
  /** The keys of the reads that got a sample. */
  received: z.string().array().default([]),
  /** The keys of the reads that got no new sample within their timeout. */
  stale: z.string().array().default([]),
  /** The keys of the reads whose newest value has no name. Set before a sample. */
  unmatched: z.string().array().default([]),
});

interface Facts {
  received: boolean;
  stale: boolean;
  unmatched: boolean;
}

interface Entry {
  source: telem.Source<number | string>;
  staleness: staleness.Registration;
  stopListening: destructor.Destructor;
  facts: Facts;
}

interface InternalState {
  entries: Map<string, Entry>;
  flush?: ReturnType<typeof setTimeout>;
}

const release = ({ source, staleness, stopListening }: Entry): void => {
  stopListening();
  staleness.cleanup();
  source.cleanup?.();
};

/**
 * Tells which channels of a large table have no good data, for all of its readouts.
 * Only a change crosses to the page, so a new sample costs it nothing.
 */
export class Watch extends aether.Leaf<typeof watchStateZ, InternalState> {
  static readonly TYPE = "TableWatch";
  static readonly stateZ = watchStateZ;
  override schema = Watch.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    const prev = i.entries ?? new Map<string, Entry>();
    i.entries = new Map();
    for (const { key, channel, stalenessTimeout } of state.reads) {
      const last = prev.get(key);
      prev.delete(key);
      const source = telem.useSource<number | string>(
        ctx,
        telem.streamChannelSample({ channel }),
        last?.source,
      );
      const entry =
        last?.source === source
          ? last
          : this.start(ctx, source, stalenessTimeout, last);
      i.entries.set(key, entry);
      this.match(entry);
    }
    prev.forEach(release);
    this.report();
  }

  override afterDelete(): void {
    clearTimeout(this.internal.flush);
    this.internal.entries.forEach(release);
  }

  private start(
    ctx: aether.Context,
    source: telem.Source<number | string>,
    timeout: number,
    prev?: Entry,
  ): Entry {
    prev?.stopListening();
    const facts: Facts = { received: false, stale: false, unmatched: false };
    const registration = staleness.useRegistration(
      ctx,
      prev?.staleness,
      {
        timeout: () => timeout,
        stale: () => facts.stale,
        onChange: (stale) => {
          facts.stale = stale;
          this.report();
        },
        onFirstSample: () => {
          facts.received = true;
          this.report();
        },
      },
      source,
    );
    const entry: Entry = {
      source,
      staleness: registration,
      facts,
      stopListening: source.onChange(() => {
        registration.received();
        this.match(entry);
      }),
    };
    // The first read starts the stream.
    source.value();
    return entry;
  }

  private match({ source, facts }: Entry): void {
    const { named } = this.state;
    let unmatched = false;
    if (named != null) {
      const { data } = source.value();
      unmatched =
        typeof data === "number" && stateIndicator.optionOf(named, data) == null;
    }
    if (unmatched === facts.unmatched) return;
    facts.unmatched = unmatched;
    this.report();
  }

  // The channels of one task start and stop together, so their changes cross as one.
  private report(): void {
    const { internal: i } = this;
    i.flush ??= setTimeout(() => {
      i.flush = undefined;
      const keysOf = (fact: keyof Facts): string[] =>
        [...i.entries].flatMap(([key, { facts }]) => (facts[fact] ? key : []));
      this.setState((s) => ({
        ...s,
        received: keysOf("received"),
        stale: keysOf("stale"),
        unmatched: keysOf("unmatched"),
      }));
    });
  }
}

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { notation } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { readout } from "@/vis/readout/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const readZ = z.object({
  key: z.string(),
  channel: z.number(),
  precision: z.number().optional(),
  notation: notation.notationZ,
  units: z.string().default(""),
});

/** One value that a copy takes. Every cell that shows it the same way shares it. */
export interface Read extends z.infer<typeof readZ> {}

export const readsStateZ = z.object({
  reads: readZ.array(),
  /** The names of the values, for cells that show names. Null while they load. */
  names: z
    .object({ value: z.number(), name: z.string() })
    .array()
    .nullable()
    .optional(),
});

export const readsMethodsZ = {
  /**
   * Returns the text of each read that changed since the last call, by its key. A text
   * is null while it loads. The first call, or a call with all set, returns them all.
   */
  texts: z.function({
    input: z.tuple([z.object({ all: z.boolean() })]),
    output: z.record(z.string(), z.string().nullable()),
  }),
};

interface Source {
  source: telem.Source<number | string>;
  /** The text that the last call returned. */
  sent?: string | null;
}

interface InternalState {
  sources: Map<string, Source>;
}

/** Reads the values that a copy takes from cells that are not on the page. */
export class Reads
  extends aether.Leaf<typeof readsStateZ, InternalState, typeof readsMethodsZ>
  implements aether.HandlersFromSchema<typeof readsMethodsZ>
{
  static readonly TYPE = "TableReads";
  static readonly stateZ = readsStateZ;
  static readonly methodsZ = readsMethodsZ;
  override schema = Reads.stateZ;
  override methods = Reads.methodsZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    const prev = i.sources ?? new Map<string, Source>();
    i.sources = new Map(
      state.reads.map(({ key, channel, units }) => {
        const last = prev.get(key);
        prev.delete(key);
        const spec = telem.streamChannelSample({ channel, units });
        const source = telem.useSource<number | string>(ctx, spec, last?.source);
        // The first read starts the stream.
        source.value();
        return [key, { source, sent: last?.sent }];
      }),
    );
    prev.forEach(({ source }) => source.cleanup?.());
  }

  override afterDelete(): void {
    this.internal.sources.forEach(({ source }) => source.cleanup?.());
  }

  texts({ all }: { all: boolean }): Record<string, string | null> {
    const texts: Record<string, string | null> = {};
    for (const read of this.state.reads) {
      const source = this.internal.sources.get(read.key);
      if (source == null) continue;
      const text = this.textOf(read, source.source.value());
      if (!all && text === source.sent) continue;
      source.sent = text;
      texts[read.key] = text;
    }
    return texts;
  }

  private textOf(
    { precision, notation }: Read,
    { data, status }: telem.Result<number | string>,
  ): string | null {
    const isEmpty = data === "" || Number.isNaN(data);
    if (isEmpty && status.variant === "loading") return null;
    if (typeof data === "string") return data;
    const { names } = this.state;
    if (names === undefined) return readout.textOf(data, precision, notation);
    if (names == null) return null;
    // A value with no name shows as a plain number.
    return stateIndicator.optionOf(names, data)?.name ?? readout.textOf(data);
  }
}

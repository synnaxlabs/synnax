// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import type { z } from "zod";

/** Ports of a device whose names differ only in their number, such as FIO0 to FIO7. */
export interface PortBank {
  /** The name of a port before its number, such as "FIO" or "port0/line". */
  prefix: string;
  numbers: number[];
  /** The accessory connector the ports are on, such as "Mux80 X3". */
  connector?: string;
}

export interface Ports {
  banks: PortBank[];
  /** The names of the ports in use, such as "FIO4". */
  used: ReadonlySet<string>;
}

const nameOf = ({ prefix }: PortBank, number: number): string => `${prefix}${number}`;

/** Counts the ports in use, and all ports. */
export const countPorts = ({ banks, used }: Ports): { used: number; total: number } => {
  const names = banks.flatMap((bank) => bank.numbers.map((n) => nameOf(bank, n)));
  return { used: names.filter((n) => used.has(n)).length, total: names.length };
};

/** Returns the free ports of each bank, without the banks that have none. */
export const freePorts = ({ banks, used }: Ports): PortBank[] =>
  banks
    .map((bank) => ({
      ...bank,
      numbers: bank.numbers.filter((n) => !used.has(nameOf(bank, n))),
    }))
    .filter(({ numbers }) => numbers.length > 0);

/** Names the ports of a bank in short form, such as "FIO1, 4–7". */
export const formatBank = ({ prefix, numbers }: PortBank): string => {
  const spans: [number, number][] = [];
  numbers
    .toSorted((a, b) => a - b)
    .forEach((n) => {
      const last = spans.at(-1);
      if (last != null && n === last[1] + 1) last[1] = n;
      else spans.push([n, n]);
    });
  const parts = spans.map(([from, to]) => (from === to ? `${from}` : `${from}–${to}`));
  return `${prefix}${parts.join(", ")}`;
};

/** Returns the names of the ports that a task config uses, or null for a bad config. */
export interface ReadPorts {
  (config: unknown): string[] | null;
}

/**
 * Creates a reader of the ports in the configs of one task type.
 * @param schema - The schema of the config.
 * @param portsOf - Returns the names of the ports that a channel of the task uses.
 */
export const createReadPorts =
  <C>(schema: z.ZodType<{ channels: C[] }>, portsOf: (channel: C) => string[]) =>
  (config: unknown): string[] | null => {
    const parsed = schema.safeParse(config);
    return parsed.success ? parsed.data.channels.flatMap(portsOf) : null;
  };

/**
 * Returns the names of the ports that the tasks use, or null when a task has a type
 * with no reader or a config that its reader cannot read.
 */
export const readUsedPorts = (
  tasks: Pick<task.Task, "type" | "config">[],
  readers: Partial<Record<string, ReadPorts>>,
): Set<string> | null => {
  const used = new Set<string>();
  for (const { type, config } of tasks) {
    const ports = readers[type]?.(config);
    if (ports == null) return null;
    ports.forEach((port) => used.add(port));
  }
  return used;
};

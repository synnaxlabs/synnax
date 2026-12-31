// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, PathError, type resource, type task } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { useState } from "react";

import {
  describeRefit,
  type Fit,
  type RefitConfig,
  retrieveFit,
  type UnfitLine,
} from "@/platform/device/refit";
import type { DeviceAddress } from "@/platform/device/sourceConfig";

/** A line of the dialog, with the address that the person picked. */
export interface RefitLine extends UnfitLine {
  address?: string;
  setAddress: (address: string | undefined) => void;
  /** Why the Core refuses the address. */
  refusal?: string;
}

/** How the channels of a device fit another model, with what the person picked. */
export interface Refit {
  lines: RefitLine[];
  /** What the replace changes in the tasks of the device. */
  effects: string[];
  /** The ports for the replace: each line has one, or none to switch it off. */
  ports: task.NewPort[];
  /** Whether the Core accepts a replace with the ports. */
  ready: boolean;
  /** Why the channels cannot be checked, or why the Core refuses the replace. */
  error?: string;
}

/** How the channels fit the new device, or why the Core refuses the device. */
interface Judged {
  fit?: Fit;
  refusal?: string;
}

/** What a replace changes, or the port that the Core refuses. */
interface Plan {
  refit?: task.Refit;
  refusal?: { path: string[]; message: string };
}

/** The device that stays, and the one whose hardware it takes. */
type Pair = { key: string; replacement: string };

type Move = { channel: channel.Key; port?: string };

const NO_PICKS: Record<string, string | undefined> = {};

/**
 * Creates the hook that fits the channels of a device to another model. The hook does
 * nothing while its query is null.
 */
export const createUseRefit = (
  config: RefitConfig,
  resourceID: (key: string) => resource.ID,
): ((pair: Pair | null) => Refit | undefined) => {
  const { useResult: useFit } = Flux.createRetrieve<Pair, Judged>({
    name: "Channels of the device",
    retrieve: async ({ client, query: { key, replacement } }) => {
      try {
        return {
          fit: await retrieveFit(client, config, resourceID(key), replacement),
        };
      } catch (e) {
        const err = errors.fromUnknown(e);
        if (!PathError.matchExact(err)) throw err;
        return { refusal: err.error.message };
      }
    },
  });

  const { useResult: usePlan } = Flux.createRetrieve<Pair & { ports: Move[] }, Plan>({
    name: "Replace plan",
    retrieve: async ({ client, query }) => {
      try {
        return { refit: await config.plan(client, query) };
      } catch (e) {
        const err = errors.fromUnknown(e);
        if (!PathError.matchExact(err)) throw err;
        return { refusal: { path: err.path, message: err.error.message } };
      }
    },
  });

  const useRefit = (pair: Pair | null): Refit | undefined => {
    const [picksOf, setPicksOf] = useState<Record<string, typeof NO_PICKS>>({});
    const [held, setHeld] = useState<task.Refit>();
    const { data: judged, status: fitStatus } = useFit(pair);
    const fit = judged?.fit;
    const picks = picksOf[pair?.replacement ?? ""] ?? NO_PICKS;
    const moved = (fit?.lines ?? []).filter(({ key }) => picks[key] != null);
    const newPorts = moved.map(({ key, channel }) => ({ channel, port: picks[key] }));
    const { data: plan, status: planStatus } = usePlan(
      pair == null || newPorts.length === 0 ? null : { ...pair, ports: newPorts },
    );
    // The last plan stays until the next one loads, so its lines do not blink.
    if (plan?.refit != null && plan.refit !== held) setHeld(plan.refit);

    if (pair == null) return undefined;
    const failed = [fitStatus, planStatus].find(({ variant }) => variant === "error");
    if (fit == null)
      return {
        lines: [],
        effects: [],
        ports: [],
        ready: false,
        error: judged?.refusal ?? failed?.description ?? failed?.message,
      };
    const { replacement } = pair;
    const terminalOf = (line: UnfitLine): string | undefined =>
      line.options.find(({ address }) => address === picks[line.key])?.terminal;
    const refused = plan?.refusal;
    const refusedLine = refused == null ? undefined : moved[Number(refused.path[1])];
    const lines = fit.lines.map((line): RefitLine => {
      const others = fit.lines.filter((o) => o !== line).map(terminalOf);
      const isFree = ({ terminal }: DeviceAddress): boolean =>
        !others.includes(terminal);
      return {
        ...line,
        options: line.options.filter(isFree),
        address: picks[line.key],
        setAddress: (address) =>
          setPicksOf((prev) => ({
            ...prev,
            [replacement]: { ...prev[replacement], [line.key]: address },
          })),
        refusal: line === refusedLine ? refused?.message : undefined,
      };
    });
    const current = moved.length === 0 ? fit.plan : plan?.refit;
    return {
      lines,
      effects: describeRefit({
        ...fit,
        plan: current ?? held ?? fit.plan,
        off: fit.lines.filter(({ key }) => picks[key] == null),
      }),
      ports: fit.lines.map(({ key, channel }) => ({ channel, port: picks[key] })),
      ready: current != null,
      error:
        refused != null && refusedLine == null
          ? refused.message
          : (failed?.description ?? failed?.message),
    };
  };
  return useRefit;
};

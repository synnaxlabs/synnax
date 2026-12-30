// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax as Client } from "@synnaxlabs/client";
import type { List } from "@synnaxlabs/lyra/list";
import { Synnax } from "@synnaxlabs/pluto";
import { useEffect, useRef, useState } from "react";

import { CoreScope } from "@/platform/core-scope";

const DEBOUNCE = 80;

// A copied channel or range is an ordinary item here, so its original does not show a
// second time. A project of another Core has another key here, so it selects nothing.
const HERE_ONLY = new Set<resource.Type>(["channel", "range", "project"]);

/** Returns the answers of several Cores as the answer of one Core with every item. */
export const merge = (answers: resource.Ranked[]): resource.Resource[] => {
  const full = answers.filter((a) => a.complete && a.resources.length > 0);
  return (full.length > 0 ? full : answers)
    .flatMap(({ resources, ranks }) => resources.map((r, i) => ({ r, rank: ranks[i] })))
    .sort((a, b) => a.rank - b.rank)
    .map(({ r }) => r);
};

interface Answer {
  term: string;
  ranked: resource.Ranked;
}

export interface UseRankedReturn {
  data: string[];
  getItem: List.GetItem<string, resource.Resource>;
  answered: boolean;
  settledTerm?: string;
  search: (term: string) => void;
  /** Takes the key of the highlighted result, which a late answer never moves. */
  onHighlight: (key: string) => void;
}

/**
 * Searches this Core and each linked Core with a partner project at the same time. The
 * results of this Core show at once, and the others join in rank order, but never above
 * the highlighted result.
 */
export const useRanked = (types: resource.Type[], limit: number): UseRankedReturn => {
  const client = Synnax.use();
  const partners = CoreScope.usePartners();
  // The empty key is this Core.
  const [answers, setAnswers] = useState<Record<string, Answer>>({});
  const [settledTerm, setSettledTerm] = useState<string>();
  // The results down to the highlighted one when the last late answer came.
  const [held, setHeld] = useState<string[]>([]);
  const shownRef = useRef<string[]>([]);
  const highlightRef = useRef("");
  const latestRef = useRef("");
  const timerRef = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timerRef.current), []);

  const ask = async (core: string, target: Client, term: string): Promise<void> => {
    const asked = core === "" ? types : types.filter((type) => !HERE_ONLY.has(type));
    let ranked: resource.Ranked = { resources: [], ranks: [], complete: false };
    try {
      ranked = await target.resources.searchRanked({
        searchTerm: term,
        types: asked,
        limit,
      });
    } catch (e) {
      console.warn("failed to search a Core", e);
    }
    if (latestRef.current !== term) return;
    if (core !== "")
      ranked = {
        ...ranked,
        resources: ranked.resources.map((r) => ({
          ...r,
          key: CoreScope.createKey(core, r.key),
        })),
      };
    setAnswers((prev) => ({ ...prev, [core]: { term, ranked } }));
    if (core === "") {
      setSettledTerm(term);
      setHeld([]);
    } else
      setHeld(
        shownRef.current.slice(0, shownRef.current.indexOf(highlightRef.current) + 1),
      );
  };

  const search = (term: string): void => {
    latestRef.current = term;
    clearTimeout(timerRef.current);
    if (term.trim() === "") return;
    timerRef.current = setTimeout(() => {
      if (client != null) void ask("", client, term);
      partners.forEach((partner) => void ask(partner.core, partner.client, term));
    }, DEBOUNCE);
  };

  // The other answers wait for the one of this Core, which sets the term that shows.
  const current = Object.values(answers)
    .filter(({ term }) => term === settledTerm)
    .map(({ ranked }) => ranked);
  const all = new Map(current.flatMap((a) => a.resources).map((r) => [r.key, r]));
  const kept = held.flatMap((key) => all.get(key) ?? []);
  const others = merge(current).filter(({ key }) => !held.includes(key));
  const resources = [...kept, ...others].slice(0, limit);
  const data = resources.map(({ key }) => key);
  useEffect(() => {
    shownRef.current = data;
  });
  const byKey = new Map(resources.map((r) => [r.key, r]));
  const getItem = ((key: string | string[]) =>
    Array.isArray(key)
      ? key.flatMap((k) => byKey.get(k) ?? [])
      : byKey.get(key)) as List.GetItem<string, resource.Resource>;
  return {
    data,
    getItem,
    answered: settledTerm != null,
    settledTerm,
    search,
    onHighlight: (key) => {
      highlightRef.current = key;
    },
  };
};

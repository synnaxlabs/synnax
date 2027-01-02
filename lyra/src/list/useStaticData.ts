// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type compare, type record, search, unique } from "@synnaxlabs/x";
import { useMemo, useState } from "react";

import type { FrameProps, GetItem } from "@/list/Frame";

/** Return value for {@link useStaticData}. Spread it into a {@link Frame}. */
export interface UseStaticDataReturn<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
> extends Required<Pick<FrameProps<K, E>, "getItem">> {
  data: K[];
  /** Narrows the data to the entries that match the term. An empty term ends it. */
  search: (term: string) => void;
}

export interface UseStaticDataParams<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> = record.Keyed<K>,
> {
  data: readonly E[];
  /** Drops any item this rejects, before search and sort. */
  filter?: (item: E) => boolean;
  /** Orders the data. A search orders by the closest match, then by this. */
  sort?: compare.Comparator<E>;
  /**
   * Returns the texts of the item that a search reads, its name first. The items whose
   * name matches come first, ranked by the name alone, then the ones that need another
   * text, in the order of the data. A match with a typo, or on only a part of the term,
   * comes after both. Defaults to the text of every string or number field, all of one
   * rank. Pass a stable function.
   */
  texts?: (item: E) => readonly [name: string, ...others: string[]];
}

/** The text of each string or number field of entry, for the search index. */
const fieldTexts = (entry: object): string[] =>
  Object.values(entry)
    .filter((v) => typeof v === "string" || typeof v === "number")
    .map(String);

type Find<K> = (term: string) => K[];

const createIndex = <K extends record.Key, E extends record.Keyed<K>>(
  data: readonly E[],
  texts: (item: E) => readonly string[],
): search.Index<K> => {
  const index = new search.Index<K>();
  for (const entry of data) index.set(entry.key, ...texts(entry));
  return index;
};

const createFind = <K extends record.Key, E extends record.Keyed<K>>(
  data: readonly E[],
): Find<K> => {
  const index = createIndex<K, E>(data, fieldTexts);
  return (term) => index.search(term);
};

const createNameFind = <K extends record.Key, E extends record.Keyed<K>>(
  data: readonly E[],
  texts: Required<UseStaticDataParams<K, E>>["texts"],
): Find<K> => {
  const names = createIndex<K, E>(data, (entry) => texts(entry).slice(0, 1));
  const all = createIndex<K, E>(data, texts);
  return (term) => {
    const found = new Set(all.search(term));
    const named = names.search(term).filter((key) => found.has(key));
    // The keys whose text matches the whole term with no typo. The rest are guesses.
    const matching = (text: (entry: E) => string): Set<K> =>
      new Set(
        data
          .filter(({ key }) => found.has(key))
          .filter((entry) => search.matches(text(entry), term, { typos: false }))
          .map(({ key }) => key),
      );
    const byName = matching((entry) => texts(entry)[0] ?? "");
    return unique.unique([
      ...named.filter((key) => byName.has(key)),
      ...matching((entry) => texts(entry).join(" ")),
      ...named,
      ...found,
    ]);
  };
};

/**
 * Backs a {@link Frame} with an in-memory array, adding a search over the texts of each
 * entry.
 *
 * @example <List.Frame {...List.useStaticData({ data: MODES })}>
 */
export const useStaticData = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> = record.Keyed<K>,
>({
  data,
  filter,
  sort,
  texts,
}: UseStaticDataParams<K, E>): UseStaticDataReturn<K, E> => {
  const [term, setTerm] = useState("");
  let filteredData = data;
  if (filter != null) filteredData = filteredData.filter(filter);
  if (sort != null) filteredData = [...filteredData].sort(sort);
  // The compiler reads a search of the index as a write to filteredData, so without
  // this memo it rebuilds the index and getItem on every search.
  // eslint-disable-next-line no-restricted-syntax
  const find = useMemo(
    () =>
      texts == null
        ? createFind<K, E>(filteredData)
        : createNameFind<K, E>(filteredData, texts),
    [filteredData, texts],
  );
  const getItem = ((key: K | K[]) => {
    if (Array.isArray(key)) {
      const keySet = new Set(key);
      return filteredData.filter((d) => keySet.has(d.key));
    }
    return filteredData.find((d) => d.key === key);
  }) as GetItem<K, E>;
  const keys = term.length > 0 ? find(term) : filteredData.map(({ key }) => key);
  return { getItem, data: keys, search: setTerm };
};

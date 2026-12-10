// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import type { Tree as Base } from "@synnaxlabs/lyra/tree";
import { unique } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";

import { useItems } from "@/platform/tree/context";
import { DefaultItem, type Item } from "@/platform/tree/item";
import type {
  CreateSearchParams,
  Match,
  Matches,
  Placement,
  Search,
  SearchAnswer,
  SearchInput,
  SearchLayout,
  UseSearch,
} from "@/platform/tree/search";
import type { Store } from "@/platform/tree/store";
import type { Resource } from "@/platform/tree/types";

export const LIMIT = 100;
const DEBOUNCE_MS = 120;

type FoundMatches = Extract<Matches, { variant: "success" }>;
type FailedMatches = Extract<Matches, { variant: "error" }>;

const isFound = (matches: Matches): matches is FoundMatches =>
  matches.variant === "success";

const isFailed = (matches: Matches): matches is FailedMatches =>
  matches.variant === "error";

// Puts the folders of each level first. With names, it also sorts each level by name,
// as the tree does.
const foldersFirst = (
  nodes: Base.Node<string>[],
  resolveItem: (type: resource.Type) => Item,
  names?: Map<string, string>,
): Base.Node<string>[] => {
  const isFolder = ({ key }: Base.Node<string>): boolean =>
    resolveItem(resource.parseID(key).type).folder;
  const sorted =
    names == null
      ? nodes
      : nodes.toSorted((a, b) =>
          (names.get(a.key) ?? "").localeCompare(names.get(b.key) ?? ""),
        );
  return [...sorted.filter(isFolder), ...sorted.filter((node) => !isFolder(node))].map(
    (node) =>
      node.children == null
        ? node
        : { ...node, children: foldersFirst(node.children, resolveItem, names) },
  );
};

interface BuildResultsParams {
  matches: Resource[];
  placement: Placement;
  layout: SearchLayout;
  resolveItem: (type: resource.Type) => Item;
  /** Sorts the results by name, for a search with no term to rank them. */
  byName: boolean;
}

interface Built {
  results: Store.Results;
  groups: Map<string, string>;
}

const buildResults = ({
  matches,
  placement: { resources, paths },
  layout,
  resolveItem,
  byName,
}: BuildResultsParams): Built => {
  const names = new Map(resources.map(({ key, name }) => [key, name]));
  const ids = matches.map(({ id }) => id);
  const matched = new Set(resource.idToString(ids));
  const nodes: Base.Node<string>[] = [];
  const above = new Map<string, resource.ID[]>();
  const ancestors = new Map<string, Set<string>>();
  const groups = new Map<string, string>();
  const fixed = new Set<string>();
  const expanded = new Set<string>();
  const toNode = (id: resource.ID): Base.Node<string> => ({
    key: resource.idToString(id),
    children: resolveItem(id.type).hasChildren ? [] : undefined,
  });
  ids.forEach((id) => {
    const key = resource.idToString(id);
    const idPaths = paths[key] ?? [];
    // The tree shows only what sits under its root.
    if (idPaths.length === 0) return;
    const parent = idPaths[0].at(-1);
    above.set(key, idPaths[0].toReversed());
    ancestors.set(key, new Set(idPaths.flatMap((path) => resource.idToString(path))));
    if (layout === "flat") {
      const group = parent == null ? undefined : names.get(resource.idToString(parent));
      if (group != null) groups.set(key, group);
      nodes.push(toNode(id));
      return;
    }
    idPaths.forEach((path) => {
      let level = nodes;
      path.forEach((folderID) => {
        const folderKey = resource.idToString(folderID);
        expanded.add(folderKey);
        if (!matched.has(folderKey)) fixed.add(folderKey);
        let node = level.find((n) => n.key === folderKey);
        if (node == null) {
          node = { key: folderKey, children: [] };
          level.push(node);
        }
        node.children ??= [];
        level = node.children;
      });
      if (!level.some((n) => n.key === key)) level.push(toNode(id));
    });
  });
  return {
    results: {
      nodes: foldersFirst(
        nodes,
        resolveItem,
        byName
          ? new Map([...resources, ...matches].map(({ key, name }) => [key, name]))
          : undefined,
      ),
      fixed,
      expanded: [...expanded],
      paths: above,
      resources: new Map([...resources, ...matches].map((r) => [r.key, r])),
      ancestors,
    },
    groups,
  };
};

interface Held {
  key: string;
  layout: SearchLayout;
  results: Store.Results;
  match: Match;
  more: boolean;
}

const nameKey = ({ key, name }: Resource): string => `${key}\t${name}`;

// Names what the results show, so a change to it rebuilds them.
const keyOf = (
  term: string,
  filter: unknown,
  matches: Resource[],
  placement: Placement,
): string =>
  JSON.stringify([
    term,
    filter ?? null,
    matches.map(nameKey),
    placement.resources.map(nameKey),
    placement.paths,
  ]);

const useDebounced = (value: string): string => {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timeout = setTimeout(() => setDebounced(value), DEBOUNCE_MS);
    return () => clearTimeout(timeout);
  }, [value]);
  return debounced;
};

/**
 * Declares the search of a tree. Call it at module scope, and call the hook it returns
 * where both the search field and the tree can read its state.
 */
export const createSearch = <F = never>({
  noun,
  useMatches,
  usePlacement,
}: CreateSearchParams<F>): UseSearch<F> => {
  const useSearch = (root: resource.ID | null, input?: SearchInput<F>): Search => {
    const items = useItems();
    const [fieldOpen, setOpen] = useState(false);
    const [fieldTerm, setTerm] = useState("");
    const [fieldLayout, setLayout] = useState<SearchLayout>("flat");
    const fieldRef = useRef<HTMLInputElement>(null);
    const resultsRef = useRef<HTMLDivElement>(null);
    const treeRef = useRef<HTMLDivElement>(null);
    const term = input?.term ?? fieldTerm;
    const filter = input?.filter;
    const layout = input?.layout ?? fieldLayout;
    const open = input != null || fieldOpen;
    const searching = open && (term.trim() !== "" || filter != null);
    const trimmed = useDebounced(term).trim();
    const sources = useMatches(
      !open || root == null || (trimmed === "" && filter == null)
        ? null
        : { term: trimmed, root, limit: LIMIT + 1, filter },
    );
    const found = sources.every(isFound)
      ? unique.by(
          sources.flatMap(({ resources }) => resources),
          ({ key }) => key,
        )
      : null;
    const shown = found?.slice(0, LIMIT) ?? null;
    const placed = usePlacement(
      shown == null || root == null ? null : { matches: shown, root },
    );
    const placement = placed.variant === "success" ? placed.placement : null;
    const key =
      shown == null || placement == null
        ? null
        : keyOf(trimmed, filter, shown, placement);
    const more = found != null && found.length > LIMIT;

    // The last answer shows until the next one is placed, so the results never blank
    // between keystrokes.
    const [held, setHeld] = useState<Held | null>(null);
    if (!searching) {
      if (held != null) setHeld(null);
    } else if (
      key != null &&
      shown != null &&
      placement != null &&
      (held?.key !== key || held.layout !== layout || held.more !== more)
    ) {
      const { results, groups: groupNames } = buildResults({
        matches: shown,
        placement,
        layout,
        resolveItem: (type) => items[type] ?? DefaultItem,
        byName: trimmed === "",
      });
      setHeld({
        key,
        layout,
        results,
        match: { term: trimmed, groups: groupNames },
        more,
      });
    }

    const failure =
      sources.find(isFailed) ?? (placed.variant === "error" ? placed : null);
    let answer: SearchAnswer | null = null;
    if (searching && failure != null)
      answer = { variant: "error", description: failure.description };
    else if (searching && held != null)
      answer = {
        variant: "success",
        results: held.results,
        match: held.match,
        more: held.more,
      };
    return {
      noun,
      open,
      term,
      layout,
      loading: searching && failure == null && (key == null || held?.key !== key),
      answer,
      start: () => setOpen(true),
      close: () => {
        // A hidden tree cannot take the focus, so the close renders first.
        flushSync(() => {
          setOpen(false);
          setTerm("");
        });
        treeRef.current?.focus({ preventScroll: true });
      },
      setTerm,
      setLayout,
      fieldRef,
      resultsRef,
      treeRef,
    };
  };
  return useSearch;
};

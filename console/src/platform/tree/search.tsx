// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/tree/search.css";

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import type { Flux } from "@synnaxlabs/pluto";
import type { state } from "@synnaxlabs/x";
import {
  createContext,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
  type RefObject,
  use,
} from "react";

import { CSS } from "@/platform/css";
import { Toolbar } from "@/platform/toolbar";
import type { Store } from "@/platform/tree/store";
import type { Resource } from "@/platform/tree/types";

/** How a search shows its matches: in one list, or inside their groups. */
export type SearchLayout = "flat" | "groups";

/** What a search looks for. */
export interface SearchQuery<F = never> {
  term: string;
  /** The tree root. A match outside it does not show. */
  root: resource.ID;
  /** The most matches a source returns. */
  limit: number;
  /** Narrows the matches. A search with a filter and no term lists every match. */
  filter?: F;
}

/** A match and the node that holds it. */
export interface Hit extends Resource {
  parent: resource.ID;
}

/** The matches one source found, in rank order. */
export type Matches =
  | { variant: "loading" }
  | { variant: "success"; resources: Hit[] }
  | { variant: "error"; description?: string };

/**
 * Returns the matches of each source. The results show the sources in the order
 * given. A null query asks for nothing.
 */
export interface UseMatches<F = never> {
  (query: SearchQuery<F> | null): Matches[];
}

/** Converts a Flux result into the matches of one source, each item to its hits. */
export const toMatches = <T extends state.State>(
  result: Flux.Result<T[]>,
  convert: (item: T) => Hit | Hit[],
): Matches => {
  if (result.variant === "success")
    return {
      variant: "success",
      resources: result.data.flatMap((item) => convert(item)),
    };
  if (result.variant === "error")
    return { variant: "error", description: result.status.description };
  return { variant: "loading" };
};

/** Where the search places its matches. */
export interface Placement {
  /** The folders between the matches and the root. */
  resources: Resource[];
  /**
   * The folders from the root down to the parent of each match, keyed by match key. A
   * match with no path sits outside the root and does not show.
   */
  paths: Record<string, resource.ID[][]>;
}

/** The placement of the matches, or the state of the lookup that finds it. */
export type PlacementResult =
  | { variant: "loading" }
  | { variant: "success"; placement: Placement }
  | { variant: "error"; description?: string };

/** What a search places. */
export interface PlacementQuery {
  matches: Hit[];
  root: resource.ID;
  /** A record whose folders also show at the top, such as the open project. */
  top?: resource.ID;
}

/** Places the matches under the root. A null query places nothing. */
export interface UsePlacement {
  (query: PlacementQuery | null): PlacementResult;
}

export interface CreateSearchParams<F = never> {
  /** What the search finds, in the plural, such as "channels". */
  noun: string;
  useMatches: UseMatches<F>;
  usePlacement: UsePlacement;
}

/** What shows in place of the tree while a search has a term. */
export type SearchAnswer =
  | { variant: "error"; description?: string }
  | { variant: "success"; results: Store.Results; match: Match; more: boolean };

/** The state of the search of one tree. */
export interface Search {
  /** What the search finds, in the plural, such as "channels". */
  noun: string;
  open: boolean;
  term: string;
  layout: SearchLayout;
  /** Whether matches are on their way. */
  loading: boolean;
  /** Null while the tree shows. */
  answer: SearchAnswer | null;
  start: () => void;
  close: () => void;
  setTerm: (term: string) => void;
  setLayout: (layout: SearchLayout) => void;
  /** Takes the focus back from the results on Escape. */
  fieldRef: RefObject<HTMLInputElement | null>;
  /** Takes the focus from the field on ArrowDown. */
  resultsRef: RefObject<HTMLDivElement | null>;
  /** Takes the focus when the search closes. */
  treeRef: RefObject<HTMLDivElement | null>;
}

/**
 * The search a view drives from its own field and filter, in place of the tree's
 * field. The search shows while the term or the filter holds something.
 */
export interface SearchInput<F> {
  term: string;
  filter?: F;
  layout: SearchLayout;
}

/** Runs the search of the tree under root. A null root searches nothing. */
export interface UseSearch<F = never> {
  (root: resource.ID | null, input?: SearchInput<F>): Search;
}

export interface SearchActionProps {
  search: Search;
}

/** The header action that opens the search. */
export const SearchAction = ({ search }: SearchActionProps): ReactElement => (
  <Toolbar.Action onClick={search.start} tooltip={`Search ${search.noun}`}>
    <Icon.Search />
  </Toolbar.Action>
);

export interface SearchFieldProps {
  search: Search;
}

/** Takes the place of the header title while the search is open. */
export const SearchField = ({ search }: SearchFieldProps): ReactElement => {
  const {
    term,
    setTerm,
    layout,
    setLayout,
    close,
    loading,
    noun,
    answer,
    fieldRef,
    resultsRef,
  } = search;
  const enterResults = (e: KeyboardEvent<HTMLInputElement>) => {
    // A key that is part of an IME word, such as the Enter that ends it, stays in the
    // field. Safari marks that Enter only with the keyCode.
    // eslint-disable-next-line @typescript-eslint/no-deprecated
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    const results = resultsRef.current;
    if (results == null || answer?.variant !== "success") return;
    if (answer.results.nodes.length === 0) return;
    if (e.shiftKey || e.altKey || e.ctrlKey || e.metaKey) return;
    e.preventDefault();
    results.focus();
    // The focus comes back to a selected match. With none, the results get a Down key,
    // so they select the first match.
    if (results.querySelector('[aria-selected="true"]') != null) return;
    const down = {
      key: "ArrowDown",
      code: "ArrowDown",
      bubbles: true,
      cancelable: true,
    };
    results.dispatchEvent(new window.KeyboardEvent("keydown", down));
    // A real Down gets its own release. Enter does not, so the Down it sends gets one,
    // or the cursor of the results keeps its repeat of Down.
    if (e.key === "Enter")
      results.dispatchEvent(new window.KeyboardEvent("keyup", down));
  };
  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || e.key === "Enter") return enterResults(e);
    if (e.key !== "Escape") return;
    e.stopPropagation();
    close();
  };
  return (
    <>
      <Input.Text
        ref={fieldRef}
        className={CSS.BE("tree-search", "field")}
        size="small"
        level="p"
        variant="text"
        full="x"
        grow
        autoFocus
        value={term}
        placeholder={`Search ${noun}`}
        onChange={setTerm}
        onKeyDown={handleKeyDown}
        startContent={loading ? <Icon.Loading color={9} /> : <Icon.Search color={9} />}
      />
      <Toolbar.Actions>
        <Toolbar.ToggleAction
          value={layout === "groups"}
          onChange={(groups) => setLayout(groups ? "groups" : "flat")}
          tooltip="Show in folders"
        >
          <Icon.TreeView />
        </Toolbar.ToggleAction>
        <Toolbar.Action onClick={close} tooltip="Close search">
          <Icon.Close />
        </Toolbar.Action>
      </Toolbar.Actions>
    </>
  );
};

/** What a result item shows beside its name. */
export interface Match {
  term: string;
  /** The name of the group to show beside each match, keyed by its ID. */
  groups: Map<string, string>;
}

const MatchContext = createContext<Match | null>(null);
MatchContext.displayName = "Tree.MatchContext";

export interface MatchProviderProps {
  value: Match;
  children: ReactNode;
}

export const MatchProvider = ({ value, children }: MatchProviderProps) => (
  <MatchContext value={value}>{children}</MatchContext>
);

/** Returns the term to tint in an item name, or undefined outside a search. */
export const useHighlight = (): string | undefined => use(MatchContext)?.term;

export interface MatchGroupProps {
  itemKey: string;
}

/** Shows the group of a match in the flat layout. Renders nothing elsewhere. */
export const MatchGroup = ({ itemKey }: MatchGroupProps): ReactElement | null => {
  const name = use(MatchContext)?.groups.get(itemKey);
  if (name == null) return null;
  return (
    <Text.Text
      level="small"
      color={8}
      overflow="fade"
      className={CSS.BE("tree-item", "group")}
    >
      {name}
    </Text.Text>
  );
};

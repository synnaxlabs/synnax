// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { view } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import type { record } from "@synnaxlabs/x";

export interface FormContextValue {
  answered: boolean;
  deselect: (key: record.Key) => void;
}

export const [FormContext, useFormContext] = context.create<FormContextValue>({
  displayName: "View.FormContext",
  providerName: "View.Form",
});

export type View = view.View & { static?: true };

export type StaticView = View & { static: true };

export interface ContextValue {
  resourceType: view.Type;
  selected: view.Key;
  select: (key: view.Key) => void;
  /** True while the permission to select a view loads. */
  selectPending: boolean;
  /** Opens a view in a new tab. Null when the user may not open a tab. */
  openInNewTab: ((key: view.Key) => void) | null;
  editable: boolean;
  staticViews: view.Key[];
  getInitialView: () => view.View;
}

export const [Context, useContext] = context.create<ContextValue>({
  displayName: "View.Context",
  providerName: "View.Frame",
});

/** The search of a frame. It changes on each key, so it has a context of its own. */
export interface SearchContextValue {
  /** The term the lists of every view are searched by. */
  term: string;
  setTerm: (term: string) => void;
  /** Whether the open view reads the records it lists. */
  loading: boolean;
  setLoading: (loading: boolean) => void;
}

export const [SearchContext, useSearchContext] = context.create<SearchContextValue>({
  displayName: "View.SearchContext",
  providerName: "View.Frame",
});

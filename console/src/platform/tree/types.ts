// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import type { destructor } from "@synnaxlabs/x";
import type { FC } from "react";

import type { Panel } from "@/platform/panel";
import type { Store } from "@/platform/tree/store";
import type { Session } from "@/session";

/** A record that a tree shows: its resource ID and name. */
export interface Resource extends resource.Resource {}

export interface GetResource {
  (id: resource.ID | string): Resource;
  (ids: (resource.ID | string)[]): Resource[];
}

export interface TreeState {
  shape: Tree.Shape;
  /** Returns the shown children of an open node, or undefined. */
  getChildren: (key: string) => string[] | undefined;
  /** Returns the key of the node's parent, or undefined for a node not shown. */
  getParent: (key: string) => string | undefined;
  /**
   * Returns the records above a shown node, nearest first. A search result sits in the
   * folders of its path.
   */
  getAncestors: (key: string) => Resource[];
  /** Shows the draft until the returned function ends it. */
  addDraft: (draft: Store.Draft) => destructor.Destructor;
  getResource: GetResource;
  /** Calls the handler when the resource with the given key changes. */
  subscribeResource: (handler: () => void, key: string) => destructor.Destructor;
  setSelection: (keys: string[]) => void;
  expand: (key: string) => void;
  contract: (key: string) => void;
}

export interface BaseProps {
  client: Synnax;
  store: Session.Store;
  openTab: Panel.OpenTab;
  handleError: Status.ErrorHandler;
}

export interface ContextMenuProps extends BaseProps {
  selection: {
    /** Null when the top selected items sit under more than one parent. */
    parentID: resource.ID | null;
    /** The nearest record that holds every top item. It is the root at most. */
    ancestorID: resource.ID;
    rootID: resource.ID;
    ids: resource.ID[];
    /** The selected items that sit inside no other selected item, in tree order. */
    top: resource.ID[];
    /** The ancestors of each top item, nearest first, ending with the root. */
    topAncestors: resource.ID[][];
  };
  state: TreeState;
}

export interface ContextMenu extends FC<ContextMenuProps> {}

export interface RootContextMenuProps {
  root: resource.ID;
  state: TreeState;
}

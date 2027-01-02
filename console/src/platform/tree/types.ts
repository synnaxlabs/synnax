// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource, Synnax } from "@synnaxlabs/client";
import type { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import type { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import type { destructor } from "@synnaxlabs/x";
import type { FC, ReactNode } from "react";

import type { Panel } from "@/platform/panel";
import type { Store } from "@/platform/tree/store";
import type { Session } from "@/session";

/** Where a record sits in its parent, such as a channel on a port of a device. */
export interface Place {
  /** The addresses in the parent, in order. Empty when the record names none. */
  addresses: string[];
  /** Whether every address is out of use for now. */
  disabled: boolean;
  /** Whether the addresses in the parent share a wide column, not a narrow one. */
  wide: boolean;
}

/** A record that a tree shows: its resource ID and name. */
export interface Resource extends resource.Resource {
  /** The key of the node that shows the record. Its ID, unless it has a place. */
  key: string;
  /** Set for a record that can show under several parents. */
  place?: Place;
  /** Where the channel sits on devices. Set for a channel in the list of channels. */
  points?: channel.Point[];
}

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

/** Edits the name of a resource, and saves what the user commits. */
export interface EditName {
  (name: string, save: LyraMenu.SaveName): Promise<void>;
}

export interface MenuProps {
  /** The records that the menu acts on. There is at least one. */
  resources: Resource[];
  /** Renames the record. Without it, Rename is absent. */
  onRename?: (resource: Resource) => void;
  /** Items that the surface adds, such as Move to new folder in a tree. */
  editMenuItems?: ReactNode;
}

/** The menu of the records of one type, on every surface that shows them. */
export interface Menu extends FC<MenuProps> {}

export interface RootContextMenuProps {
  root: resource.ID;
  state: TreeState;
}

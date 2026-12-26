// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, type resource, TooLargeError } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";

import { Impact } from "@/platform/impact";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

/** Maps the resources importItem created to the tabs that open them. */
const resourceTabs = (ids: (resource.ID | void)[]): panel.NewTab[] =>
  ids.filter((id) => id != null).map((resource) => ({ variant: "resource", resource }));

export interface ImportBatchParams<I extends { name: string }> {
  /** The items to import. An item's name identifies it when its import fails. */
  items: I[];
  /** Creates the resource the item describes, or nothing when it opens no tab. TODO:
   * should probably NOT return `void`. */
  importItem: (item: I) => Promise<void | resource.ID>;
  /** Places the tabs in a specific leaf instead of beside the current one. */
  placement?: Panel.Placement;
  /** Called for each item whose import succeeds. */
  onSuccess?: (item: I) => void;
  /**
   * sequential imports the items one after another, so an item that opens a dialog
   * waits for the dialog before it.
   */
  sequential?: boolean;
}

export interface ImportBatch {
  <I extends { name: string }>(params: ImportBatchParams<I>): Promise<void>;
}

const importOne = async <I extends { name: string }>(
  item: I,
  importItem: ImportBatchParams<I>["importItem"],
  onFailure: (error: unknown, name: string) => void,
  onSuccess?: ImportBatchParams<I>["onSuccess"],
): Promise<void | resource.ID> => {
  try {
    const id = await importItem(item);
    onSuccess?.(item);
    return id;
  } catch (e) {
    onFailure(e, item.name);
  }
};

/**
 * Returns a batch importer: it imports every item, concurrently unless sequential, then
 * opens the resources they created as one batch of tabs. An item that fails is reported
 * on its own and leaves the rest of the batch running. When the selected project changes
 * before the batch ends, it opens no tabs.
 */
export const useImportBatch = (): ImportBatch => {
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  const openTabs = Panel.useOpenTabs();
  const store = Session.useStore();
  const onFailure = (error: unknown, name: string): void => {
    const heading = { message: "Failed to import", name };
    if (!TooLargeError.matches(error)) return handleError(error, heading);
    addStatus({ ...heading, variant: "error", description: Impact.IMPORT_TOO_LARGE });
  };
  return async <I extends { name: string }>({
    items,
    importItem,
    placement,
    onSuccess,
    sequential = false,
  }: ImportBatchParams<I>): Promise<void> => {
    const getProject = () => Session.Project.selectOptionalSelected(store.getState());
    const project = getProject();
    let ids: (void | resource.ID)[] = [];
    if (sequential)
      for (const item of items)
        ids.push(await importOne(item, importItem, onFailure, onSuccess));
    else
      ids = await Promise.all(
        items.map((item) => importOne(item, importItem, onFailure, onSuccess)),
      );
    // A panel of another project cannot show what the batch created.
    if (getProject() === project) openTabs(resourceTabs(ids), { placement });
  };
};

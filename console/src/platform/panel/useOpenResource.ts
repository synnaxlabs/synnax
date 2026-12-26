// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { useGetRetrieveProject } from "@/platform/panel/tab";
import { type OpenTabOptions, useOpenTab } from "@/platform/panel/useOpenTab";
import { Session } from "@/session";

/** Opens a resource in a tab, and rejects when its project cannot be retrieved. */
export type OpenResourceAsync = (
  id: resource.ID,
  options?: OpenTabOptions,
) => Promise<void>;

/**
 * Returns a callback that opens a resource in a tab. A panel holds only resources of
 * its own project and Core-wide ones, so a resource of another project first selects
 * that project. {@link useOpenPending} then opens the tab there, without the options,
 * which describe the panel that the user left.
 */
export const useOpenResourceAsync = (): OpenResourceAsync => {
  const client = Synnax.use();
  const store = Session.useStore();
  const openTab = useOpenTab();
  const getRetrieveProject = useGetRetrieveProject();
  return async (id, options) => {
    const retrieveProject = getRetrieveProject(id.type);
    if (client != null && retrieveProject != null) {
      const project = await retrieveProject({ client, key: id.key });
      const selected = Session.Project.selectOptionalSelected(store.getState());
      if (project != null && project !== selected) {
        store.dispatch(Session.Link.setPending({ project, resource: id }));
        store.dispatch(Session.Project.select(project));
        return;
      }
    }
    openTab({ variant: "resource", resource: id }, options);
  };
};

/** Returns {@link useOpenResourceAsync} as a callback that reports its own errors. */
export const useOpenResource = (): ((
  resource: Pick<resource.Resource, "id">,
) => void) => {
  const open = useOpenResourceAsync();
  const handleError = Status.useErrorHandler();
  return ({ id }) => handleError(async () => await open(id), "Failed to open resource");
};

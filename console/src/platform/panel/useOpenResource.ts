// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel, project, resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { useGetRetrieveProject } from "@/platform/panel/tab";
import { type OpenTabOptions, useOpenTab } from "@/platform/panel/useOpenTab";
import { Session } from "@/session";

/**
 * Returns a callback that reports whether a panel of the open project can show what the
 * given project holds. Every panel can show a global resource, which has no project.
 */
export const useGetInOpenProject = (): ((project?: project.Key) => boolean) => {
  const store = Session.useStore();
  return (project) =>
    project == null ||
    project === Session.Project.selectOptionalSelected(store.getState());
};

/** Retrieves the project that holds a resource, or undefined for a global resource. */
export type RetrieveProject = (id: resource.ID) => Promise<project.Key | undefined>;

/** Returns {@link RetrieveProject} for the registered tab types. */
export const useRetrieveProject = (): RetrieveProject => {
  const client = Synnax.use();
  const getRetrieveProject = useGetRetrieveProject();
  return async ({ type, key }) =>
    client == null ? undefined : await getRetrieveProject(type)?.({ client, key });
};

export interface OpenInProjectParams {
  resource: resource.ID;
  /** The project that holds the resource. A global resource has none. */
  project?: project.Key;
  /** The tab that shows the resource. Unused when the open selects another project. */
  key?: panel.TabKey;
}

export type OpenInProject = (
  params: OpenInProjectParams,
  options?: OpenTabOptions,
) => void;

/**
 * Returns a callback that opens a resource in a tab. A panel holds only resources of
 * its own project and global ones, so a resource of another project first selects that
 * project. {@link useOpenPending} then opens the tab there, without the options, which
 * describe the panel that the user left.
 */
export const useOpenInProject = (): OpenInProject => {
  const store = Session.useStore();
  const openTab = useOpenTab();
  const inOpenProject = useGetInOpenProject();
  return ({ resource, project, key }, options) => {
    if (project == null || inOpenProject(project)) {
      openTab({ variant: "resource", resource, key }, options);
      return;
    }
    store.dispatch(Session.Link.setPending({ project, resource }));
    store.dispatch(Session.Project.select(project));
  };
};

/** Opens a resource in a tab, and rejects when its project cannot be retrieved. */
export type OpenResourceAsync = (
  id: resource.ID,
  options?: OpenTabOptions,
) => Promise<void>;

/** Returns {@link useOpenInProject} for a resource whose project the caller lacks. */
export const useOpenResourceAsync = (): OpenResourceAsync => {
  const openInProject = useOpenInProject();
  const retrieveProject = useRetrieveProject();
  return async (id, options) =>
    openInProject({ resource: id, project: await retrieveProject(id) }, options);
};

/** Returns {@link useOpenResourceAsync} as a callback that reports its own errors. */
export const useOpenResource = (): ((
  resource: Pick<resource.Resource, "id">,
) => void) => {
  const open = useOpenResourceAsync();
  const handleError = Status.useErrorHandler();
  return ({ id }) => handleError(async () => await open(id), "Failed to open resource");
};

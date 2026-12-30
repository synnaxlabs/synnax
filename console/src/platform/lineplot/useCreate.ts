// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, type panel } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { LinePlot } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";

import { Analytics } from "@/platform/analytics";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface UseCreateProps {
  tabKey?: panel.TabKey;
}

export interface CreatedTab extends Omit<panel.ResourceTab, "key"> {}

/**
 * Returns a function that creates a line plot and resolves to the tab that shows it, or
 * to undefined when the Core refuses the create. It opens no tab. It throws at once
 * when it has no project to create the plot in.
 */
export const useCreateTab = (): ((
  params?: Partial<lineplot.New>,
) => Promise<CreatedTab | undefined>) => {
  const getActiveProject = Session.Project.useGetSelected();
  const { capture } = Analytics.use();
  const { updateAsync } = LinePlot.useCreate();
  const create = async (
    key: lineplot.Key,
    data: LinePlot.CreateParams,
  ): Promise<CreatedTab | undefined> => {
    if (!(await updateAsync(data))) return undefined;
    capture("plot_created", {});
    return { variant: "resource", resource: lineplot.resourceID(key) };
  };
  return ({ key = uuid.create(), ...params } = {}) =>
    create(key, {
      name: "Line plot",
      ranges: [Session.Range.RECENT_REF],
      ...params,
      key,
      project: params.project ?? getActiveProject(),
    });
};

export const useCreate = ({ tabKey }: UseCreateProps = {}): ((
  params?: Partial<lineplot.New>,
) => void) => {
  const getActiveProject = Session.Project.useGetSelected();
  const openInProject = Panel.useOpenInProject();
  const createTab = useCreateTab();
  const handleError = Status.useErrorHandler();
  // A refused create must not leave a tab for a line plot that does not exist.
  return (params = {}) => {
    const project = params.project ?? getActiveProject();
    const created = createTab({ ...params, project });
    handleError(async () => {
      const tab = await created;
      if (tab != null) openInProject({ resource: tab.resource, project, key: tabKey });
    }, "Failed to open line plot");
  };
};

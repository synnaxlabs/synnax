// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, type panel } from "@synnaxlabs/client";
import { LinePlot } from "@synnaxlabs/pluto";

import { Analytics } from "@/platform/analytics";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface UseCreateProps {
  tabKey?: panel.TabKey;
}

export const useCreate = ({ tabKey }: UseCreateProps = {}): ((
  params?: Partial<lineplot.New>,
) => void) => {
  const getActiveProject = Session.Project.useGetSelected();
  const openInProject = Panel.useOpenInProject();
  const { capture } = Analytics.use();
  const { update } = LinePlot.useCreate({
    // A refused create must not leave a tab for a line plot that does not exist.
    afterSuccess: ({ data }) => {
      openInProject({
        resource: lineplot.resourceID(data.key),
        project: data.project,
        key: tabKey,
      });
      capture("plot_created", {});
    },
  });
  return (params = {}) =>
    update({
      name: "Line plot",
      ranges: [Session.Range.RECENT_REF],
      ...params,
      project: params.project ?? getActiveProject(),
    });
};

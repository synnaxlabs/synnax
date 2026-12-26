// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, type project, schematic } from "@synnaxlabs/client";
import { Schematic } from "@synnaxlabs/pluto";
import { useDispatch } from "react-redux";

import { Analytics } from "@/platform/analytics";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface UseCreateProps {
  project?: project.Key;
  tabKey?: panel.TabKey;
}

export const useCreate = ({ project, tabKey }: UseCreateProps = {}): ((
  params?: Partial<schematic.New>,
) => void) => {
  const getActiveProject = Session.Project.useGetSelected();
  const openInProject = Panel.useOpenInProject();
  const dispatch = useDispatch();
  const { capture } = Analytics.use();
  const { update } = Schematic.useCreate({
    afterOptimistic: ({ data: { key } }) => {
      dispatch(Session.Schematic.create({ key, editable: true }));
    },
    // A refused create must not leave a tab for a schematic that does not exist.
    afterSuccess: ({ data }) => {
      openInProject({
        resource: schematic.resourceID(data.key),
        project: data.project,
        key: tabKey,
      });
      capture("schematic_created", {});
    },
  });
  return (params = {}) =>
    update({
      name: "Schematic",
      ...params,
      project: params.project ?? project ?? getActiveProject(),
    });
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, type panel, type project } from "@synnaxlabs/client";
import { Log } from "@synnaxlabs/pluto";
import { useDispatch } from "react-redux";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface UseCreateProps {
  project?: project.Key;
  tabKey?: panel.TabKey;
}

export const useCreate = ({ project, tabKey }: UseCreateProps = {}): ((
  params?: Partial<log.New>,
) => void) => {
  const getActiveProject = Session.Project.useGetSelected();
  const openInProject = Panel.useOpenInProject();
  const dispatch = useDispatch();
  const { update } = Log.useCreate({
    afterOptimistic: ({ data: { key } }) => {
      dispatch(Session.Log.create({ key }));
    },
    // A refused create must not leave a tab for a log that does not exist.
    afterSuccess: ({ data }) =>
      openInProject({
        resource: log.resourceID(data.key),
        project: data.project,
        key: tabKey,
      }),
  });
  return (params = {}) =>
    update({
      name: "Log",
      ...params,
      project: params.project ?? project ?? getActiveProject(),
    });
};

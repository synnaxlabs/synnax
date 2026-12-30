// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, video } from "@synnaxlabs/client";
import { Video } from "@synnaxlabs/pluto";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";

export interface UseCreateProps {
  tabKey?: panel.TabKey;
}

export const useCreate = ({ tabKey }: UseCreateProps = {}): ((
  params?: Partial<video.New>,
) => void) => {
  const getActiveProject = Session.Project.useGetSelected();
  const openInProject = Panel.useOpenInProject();
  const { update } = Video.useCreate({
    // A refused create must not leave a tab for a view that does not exist.
    afterSuccess: ({ data }) =>
      openInProject({
        resource: video.resourceID(data.key),
        project: data.project,
        key: tabKey,
      }),
  });
  return (params = {}) =>
    update({
      name: "Video",
      ...params,
      project: params.project ?? getActiveProject(),
    });
};

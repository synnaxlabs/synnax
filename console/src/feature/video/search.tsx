// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Video } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/video/ContextMenu";
import { Handle } from "@/platform/handle";
import { Search } from "@/platform/search";

const ICON = <Icon.Video />;

const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const doc = Video.use({ key: resourceKey });
  const { channel, project } = doc;
  return (
    <Search.Fields
      fields={[
        { value: <Handle.GroupedPath record={doc} /> },
        {
          value: channel ? (
            <Search.ChannelList keys={[channel]} />
          ) : (
            <Search.Entry icon={<Icon.Channel />}>No channel</Search.Entry>
          ),
        },
        {
          value: project != null ? <Search.ProjectName projectKey={project} /> : null,
        },
      ]}
    />
  );
};

const ListItem = Search.createPanelListItem({
  icon: ICON,
  typeName: "Video",
  useRename: Video.useRename,
  Fields,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { video: ListItem };

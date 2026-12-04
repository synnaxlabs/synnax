// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Open } from "@/feature/channel/open";
import { Search } from "@/platform/search";

const Folder = ({ resource }: Search.DetailsProps): ReactElement | null => {
  const { data } = Channel.useResult({
    key: Number(resource.id.key),
    includePath: true,
  });
  return data == null ? null : <Channel.Folder channel={data} />;
};

const SearchListItem = Search.createListItem({
  icon: <Icon.Channel />,
  useOnSelect: Open.use,
  Details: Folder,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { channel: SearchListItem };

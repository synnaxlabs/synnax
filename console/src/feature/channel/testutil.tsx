// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax as Client } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { render } from "@testing-library/react";
import type { ReactElement } from "react";

import { Channel } from "@/feature/channel";
import { createConsoleWrapper, type TestStore } from "@/testutil";

const SearchListItem = Channel.SEARCH_LIST_ITEMS.channel;
if (SearchListItem == null) throw new Error("channel SearchListItem is not defined");

export interface RenderSearchItemsParams {
  client: Client;
  items: resource.Resource[];
  /** The width of the list in pixels. The list fills its container when unset. */
  width?: number;
}

/** Renders the channel search items of the palette for items, in order. */
export const renderSearchItems = async ({
  client,
  items,
  width,
}: RenderSearchItemsParams): Promise<TestStore> => {
  const Harness = (): ReactElement => {
    const staticProps = List.useStaticData<string, resource.Resource>({
      data: items,
    });
    return (
      <div style={{ width }}>
        <Select.Frame<string, resource.Resource>
          {...staticProps}
          value={undefined}
          onChange={() => {}}
        >
          {items.map((item, i) => (
            <SearchListItem key={item.key} itemKey={item.key} index={i} />
          ))}
        </Select.Frame>
      </div>
    );
  };
  const { wrapper, store } = await createConsoleWrapper({ client });
  render(<Harness />, { wrapper });
  return store;
};

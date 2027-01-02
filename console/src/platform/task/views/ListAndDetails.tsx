// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { useState } from "react";

import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import type { RowErrors } from "@/platform/task/ChannelList";
import { useInheritFolder } from "@/platform/task/nameFields";
import { type Channel, channelToCopy } from "@/platform/task/types";
import { useIsPreview } from "@/platform/task/useIsPreview";
import {
  CHANNEL_FIELDS,
  ChannelList,
  type ChannelListProps,
  useAdd,
} from "@/platform/task/views/ChannelList";
import { Panes } from "@/platform/task/views/Panes";
import { type PortsProps, type View, ViewSwitch } from "@/platform/task/views/Ports";

export interface CreateChannel<C extends Channel> {
  (channels: C[], channelKeyToCopy?: string): C | null;
}

export interface DetailsProps<C extends Channel> {
  path: deep.Path<C>;
}

export interface ListAndDetailsProps<C extends Channel>
  extends
    Pick<ChannelListProps<C>, "tareable" | "listItem" | "contextMenuItems" | "path">,
    Pick<RowErrors<C>, "rowName" | "devices"> {
  details: Component.RenderProp<DetailsProps<C>>;
  /** Names the selected channel in the details header, typically by its port. */
  detailsTitle?: Component.RenderProp<DetailsProps<C>>;
  createChannel: CreateChannel<C>;
  /** The channels by port. A "List" and "Ports" switch in the header shows it. */
  ports?: Component.RenderProp<PortsProps<C>>;
}

export const ListAndDetails = <C extends Channel>({
  details,
  detailsTitle,
  createChannel,
  ports,
  rowName,
  devices,
  ...rest
}: ListAndDetailsProps<C>) => {
  const { path } = rest;
  const [selected, setSelected] = useState<string[]>([]);
  const [view, setView] = useState<View>("list");
  const inheritFolder = useInheritFolder();
  const handleDuplicateChannels = (allChannels: C[], keys: string[]) => {
    const newlyMade: C[] = [];
    keys.forEach((key) => {
      const made = createChannel([...allChannels, ...newlyMade], key);
      if (made != null)
        newlyMade.push(inheritFolder(made, channelToCopy(allChannels, key)));
    });
    return newlyMade;
  };
  const handleAdd = useAdd({ path, createChannel, onSelect: setSelected });
  // The list shows a status at its own path. Selecting a channel shows its details,
  // where its fields show their statuses.
  Form.useFocusHandler(path, (target) => {
    if (target === String(path)) return;
    setSelected([deep.element(target, String(path).split(".").length)]);
  });
  const isPreview = useIsPreview();
  const detailsPath = selected.length > 0 ? path[selected[0]] : null;
  return (
    <Panes
      listTitle="Channels"
      listActions={
        ports == null ? undefined : <ViewSwitch value={view} onChange={setView} />
      }
      list={
        <ChannelList<C>
          {...rest}
          grow
          header={null}
          rowErrors={{
            rowName,
            devices,
            fields: CHANNEL_FIELDS,
            detailed: selected[0],
          }}
          ports={
            ports != null && view === "ports"
              ? ports({ path, selected, onSelect: setSelected })
              : undefined
          }
          selected={selected}
          onSelect={setSelected}
          createChannel={createChannel}
          createChannels={handleDuplicateChannels}
        />
      }
      detailsPath={detailsPath}
      title={detailsPath != null && detailsTitle?.({ path: detailsPath })}
    >
      {detailsPath != null ? (
        <Flex.Box y className={CSS.BE("details", "form")} empty grow>
          {details({ path: detailsPath })}
        </Flex.Box>
      ) : (
        <Empty.Action
          grow
          message="No channel selected"
          action={isPreview ? undefined : "Add channel"}
          onClick={handleAdd}
        />
      )}
    </Panes>
  );
};

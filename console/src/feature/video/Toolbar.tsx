// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/video/Toolbar.css";

import { type channel, type ranger, video } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Access, Channel, Panel as PPanel, Ranger, Video } from "@synnaxlabs/pluto";
import { DataType, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Sift } from "@/feature/sift";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import type { Panel } from "@/platform/panel";
import { Range } from "@/platform/range";
import { Toolbar as Base } from "@/platform/toolbar";

const CHANNEL_QUERY: Channel.ListQuery = {
  where: { dataType: { eq: DataType.VIDEO } },
};

const RANGE_QUERY: ranger.RetrieveMultipleParams = { order: Range.NEWEST };

/** Selects live video. As the zero key, it names no range for the select to read. */
const LIVE = "";
const LIVE_FOOTER = (
  <Select.Item<ranger.Key> itemKey={LIVE} label="Live" textValue="Live">
    <Icon.None />
    Live
  </Select.Item>
);

const RangeMenu = ({ keys, editName }: Menu.ContextMenuMenuProps): ReactElement => {
  const range = Ranger.useResult({ key: keys[0] }).data;
  return (
    <Range.ContextMenu
      keys={keys}
      editName={editName}
      extraMenuItems={
        range != null && (
          <Sift.Range.UploadMenuItem rangeKey={range.key} rangeName={range.name} />
        )
      }
    />
  );
};

const rangeMenu = Component.renderProp(RangeMenu);

const RANGE_TRIGGER_PROPS: Select.SingleTriggerProps = { menu: rangeMenu };

const Internal = (): ReactElement => {
  const key = Video.useKey();
  const name = Video.useName();
  const channel = Video.useChannel();
  const range = Video.useRange();
  const dispatch = Video.useSingleDispatch();
  const id = video.resourceID(key);
  const editable = Access.useUpdateGranted(id);
  const handleChannelChange = (value: channel.Key | null): void =>
    dispatch(video.set({ path: ["channel"], value: value ?? undefined }));
  const handleRangeChange = (value: ranger.Key | null): void =>
    dispatch(
      video.set({
        path: ["range"],
        value: primitive.isZero(value) ? undefined : value,
      }),
    );
  return (
    <Base.Content className={CSS.B("video-toolbar")}>
      <Base.Header>
        <Base.Title>
          <Icon.Video />
          {name}
        </Base.Title>
        <Flex.Box x align="center" gap="small">
          <Export.ToolbarButton id={id} />
          <Core.CopyLinkToolbarButton name={name} resourceID={id} />
        </Flex.Box>
      </Base.Header>
      <Base.Body>
        <Flex.Box y className={CSS.BE("video-toolbar", "body")}>
          <Input.Item label="Channel" className={CSS.BE("video-toolbar", "field")}>
            <Channel.SelectSingle
              value={channel}
              onChange={handleChannelChange}
              allowNone
              query={CHANNEL_QUERY}
              disabled={!editable}
            />
          </Input.Item>
          <Input.Item label="Range" className={CSS.BE("video-toolbar", "field")}>
            <Ranger.Select
              value={range ?? LIVE}
              onChange={handleRangeChange}
              allowNone
              query={RANGE_QUERY}
              footer={LIVE_FOOTER}
              disabled={!editable}
              menu={rangeMenu}
              closeOnMenuItem
              triggerProps={RANGE_TRIGGER_PROPS}
            />
          </Input.Item>
        </Flex.Box>
      </Base.Body>
    </Base.Content>
  );
};

export const Toolbar: Panel.Toolbar = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Video.Suspended videoKey={key}>
      <Internal />
    </Video.Suspended>
  );
};

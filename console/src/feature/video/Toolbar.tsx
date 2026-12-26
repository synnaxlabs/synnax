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
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Access, Channel, Panel as PPanel, Ranger, Video } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import type { Panel } from "@/platform/panel";
import { Range } from "@/platform/range";
import { Toolbar as Base } from "@/platform/toolbar";

const QUERY: Channel.ListQuery = {
  where: { dataType: { eq: DataType.VIDEO } },
};

const RANGE_QUERY: ranger.RetrieveMultipleParams = { order: Range.NEWEST };
const LIVE_TRIGGER_PROPS = { placeholder: "Live" };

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
    dispatch(video.set({ path: ["range"], value: value ?? undefined }));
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
              query={QUERY}
              disabled={!editable}
            />
          </Input.Item>
          <Input.Item label="Range" className={CSS.BE("video-toolbar", "field")}>
            <Ranger.Select
              value={range}
              onChange={handleRangeChange}
              allowNone
              query={RANGE_QUERY}
              triggerProps={range == null ? LIVE_TRIGGER_PROPS : undefined}
              disabled={!editable}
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

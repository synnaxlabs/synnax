// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { Access, Panel as PPanel, Video as Base } from "@synnaxlabs/pluto";
import { useState } from "react";

import { Controls } from "@/feature/video/Controls";
import { ContextMenu } from "@/platform/context-menu";
import { Empty } from "@/platform/empty";
import type { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const EXTRA_CONTEXT_MENU_ITEMS = <ContextMenu.ReloadConsoleItem />;

const Internal: Panel.Content = () => {
  const key = Base.useKey();
  const dispatch = Session.useDispatch();
  const visible = Session.Panel.useSelectIsTabVisible();
  const channel = Base.useChannel();
  const hasChannel = Boolean(channel);
  const editable = Access.useUpdateGranted(video.resourceID(key));
  // A tab that opens again holds no old picture, so it always opens live.
  const [paused, setPaused] = useState(false);
  // The held picture is of the old channel, so a new channel opens live too.
  const [shown, setShown] = useState(channel);
  if (shown !== channel) {
    setShown(channel);
    setPaused(false);
  }
  const showToolbar = () => {
    dispatch(Session.Nav.showBottom({}));
  };
  return (
    <Base.Video
      onDoubleClick={showToolbar}
      editable={editable}
      visible={visible}
      paused={paused}
      onPausedChange={hasChannel ? setPaused : undefined}
      extraContextMenuItems={EXTRA_CONTEXT_MENU_ITEMS}
      emptyContent={
        hasChannel ? undefined : (
          <Empty.Action
            message="No channel selected"
            action={editable ? "Select channel" : undefined}
            onClick={showToolbar}
          />
        )
      }
    >
      {hasChannel && <Controls paused={paused} onPausedChange={setPaused} />}
    </Base.Video>
  );
};

export const Video: Panel.Content = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Vis.GPUBoundary name="Video views">
      <Base.Suspended videoKey={key}>
        <Internal />
      </Base.Suspended>
    </Vis.GPUBoundary>
  );
};

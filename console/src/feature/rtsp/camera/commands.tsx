// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { useConnectModal } from "@/feature/rtsp/camera/Connect";
import { Command } from "@/platform/command";

const ConnectCommand = Command.create({
  key: "rtsp_connect_camera",
  name: "Connect RTSP camera",
  aliases: ["IP camera", "video"],
  icon: <Icon.Video />,
  useOnSelect: useConnectModal,
  useVisible: () => Access.useCreateGranted(rtsp.camera.TYPE_RESOURCE_ID),
});

export const COMMANDS = [ConnectCommand];

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Video } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";
import { Video as PlatformVideo } from "@/platform/video";

const RECORDING = "Click a video that has a recording";

const CreateCommand = Command.create({
  key: "video_create",
  name: "Create video",
  aliases: ["new", "camera"],
  icon: <Video.CreateIcon />,
  useOnSelect: PlatformVideo.useCreate,
  useVisible: () => Access.useCreateGranted(video.TYPE_RESOURCE_ID),
});

const PauseCommand = Command.create({
  key: Video.PAUSE_COMMAND,
  name: "Pause or play video",
  aliases: ["stop", "resume", "hold"],
  icon: <Icon.Pause />,
  keys: ["H"],
  job: "View",
  requires: "Click a video that has a channel",
});

const StepBackCommand = Command.create({
  key: Video.STEP_BACK_COMMAND,
  name: "Step video back one frame",
  aliases: ["previous"],
  icon: <Icon.StepBack />,
  keys: ["ArrowLeft"],
  job: "View",
  requires: RECORDING,
});

const StepForwardCommand = Command.create({
  key: Video.STEP_FORWARD_COMMAND,
  name: "Step video forward one frame",
  aliases: ["next"],
  icon: <Icon.StepForward />,
  keys: ["ArrowRight"],
  job: "View",
  requires: RECORDING,
});

export const COMMANDS = [
  CreateCommand,
  PauseCommand,
  StepBackCommand,
  StepForwardCommand,
];

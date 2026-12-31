// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, LinePlot } from "@synnaxlabs/pluto";

import { Hold } from "@/feature/lineplot/hold";
import { Command } from "@/platform/command";
import { LinePlot as PlatformLinePlot } from "@/platform/lineplot";

const MEASURE = "Click a line plot with its measure tool open";

const CreateCommand = Command.create({
  key: "lineplot_create",
  name: "Create line plot",
  aliases: ["new", "chart", "graph"],
  icon: <LinePlot.CreateIcon />,
  useOnSelect: PlatformLinePlot.useCreate,
  useVisible: () => Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID),
});

// A plot provides each of these while it applies, so the palette lists it only then.
const HoldCommand = Command.create({
  key: Hold.COMMAND,
  name: "Pause or resume live plotting",
  aliases: ["hold", "freeze", "stop"],
  icon: <Icon.Pause />,
  keys: ["H"],
  job: "View",
  requires: "Click a line plot that you can edit",
});

const FirstPointCommand = Command.create({
  key: LinePlot.Measure.FIRST_POINT_COMMAND,
  name: "Select first measure point",
  aliases: ["ruler", "delta"],
  icon: <Icon.Rule />,
  keys: ["1"],
  job: "View",
  requires: MEASURE,
});

const SecondPointCommand = Command.create({
  key: LinePlot.Measure.SECOND_POINT_COMMAND,
  name: "Select second measure point",
  aliases: ["ruler", "delta"],
  icon: <Icon.Rule />,
  keys: ["2"],
  job: "View",
  requires: MEASURE,
});

export const COMMANDS = [
  CreateCommand,
  HoldCommand,
  FirstPointCommand,
  SecondPointCommand,
];

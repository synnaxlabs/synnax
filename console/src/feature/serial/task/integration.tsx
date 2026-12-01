// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { ReadSelectable } from "@/feature/serial/task/create";
import { PREFIX, READ_TYPE } from "@/feature/serial/task/types";
import { Task } from "@/platform/task";

const readPlotChannels: Task.PlotChannels = (config) =>
  serial.readConfigZ
    .parse(config)
    .entries.filter(({ disabled }) => !disabled)
    .flatMap(({ icd, messages }) => Task.readChannels(icd, messages));

export const INTEGRATION: Task.Integration = {
  prefix: PREFIX,
  name: "Serial",
  icon: <Icon.Serial />,
  selectables: [ReadSelectable],
  plotChannels: { [READ_TYPE]: readPlotChannels },
};

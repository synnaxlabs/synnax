// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren } from "react";

import { Library } from "@/app/library";
import { Selector } from "@/app/selector";
import { Settings } from "@/app/settings";
import { Arc } from "@/feature/arc";
import { Channel } from "@/feature/channel";
import { ICD } from "@/feature/icd";
import { LinePlot } from "@/feature/lineplot";
import { Log } from "@/feature/log";
import { Range } from "@/feature/range";
import { Schematic } from "@/feature/schematic";
import { Status } from "@/feature/status";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { Video } from "@/feature/video";
import { Panel } from "@/platform/panel";
import { View } from "@/platform/view";

const TABS: Panel.Tabs = {
  ...Status.TABS,
  ...Channel.TABS,
  ...Arc.TABS,
  ...ICD.TABS,
  ...Range.TABS,
  ...Selector.TABS,
  ...LinePlot.TABS,
  ...Log.TABS,
  ...Schematic.TABS,
  ...Table.TABS,
  ...Video.TABS,
  ...Task.TABS,
  ...Settings.TABS,
  ...Library.TABS,
  [View.TAB_TYPE]: View.createTab({
    range: Range.Explorer.TAB,
    status: Status.Explorer.TAB,
    channel: Channel.Explorer.TAB,
  }),
};

export interface ContextProps extends PropsWithChildren {}

export const Context = ({ children }: ContextProps) => (
  <Panel.RendererContext value={TABS}>
    <Panel.NamesProvider>{children}</Panel.NamesProvider>
  </Panel.RendererContext>
);

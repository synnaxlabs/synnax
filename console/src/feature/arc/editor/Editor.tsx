// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/arc/editor/Editor.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Status } from "@synnaxlabs/lyra/status";
import { Arc, Panel as PPanel } from "@synnaxlabs/pluto";

import { TaskControls } from "@/feature/arc/editor/controls";
import { Path } from "@/feature/arc/editor/path";
import { Text } from "@/feature/arc/editor/Text";
import { Units } from "@/feature/arc/editor/Units";
import { CSS } from "@/platform/css";
import type { Panel } from "@/platform/panel";

const GraphUnsupported = () => (
  <>
    <Status.Summary
      center
      variant="warning"
      message="This graph Arc cannot be edited"
      description="To change it, write it again as text. To see what the graph does, export it with the toolbar at the bottom: the file lists its nodes and connections. If your Core is older than 0.63, update it first: the update converts most graph Arcs."
    />
    <TaskControls.TaskControls />
  </>
);

const Internal = () => {
  const mode = Arc.useMode();
  return mode === "graph" ? <GraphUnsupported /> : <Text />;
};

export const Editor: Panel.Content = () => {
  const { key } = PPanel.useTabResource();
  return (
    <Arc.Suspended arcKey={key}>
      <Flex.Box y empty full>
        <Path.Path />
        <Units />
        <Flex.Box y empty grow className={CSS.BE("arc-editor", "body")}>
          <Internal />
        </Flex.Box>
      </Flex.Box>
    </Arc.Suspended>
  );
};

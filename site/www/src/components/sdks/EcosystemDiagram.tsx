// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Logo } from "@synnaxlabs/lyra/logo";
import type { CSSProperties, ReactElement } from "react";

import type { CalcDiagramState } from "@/components/stream/calcTimeline";
import { Diagram, type DiagramDef } from "@/components/stream/diagrams";

const SynnaxIcon = ({ style }: { style?: CSSProperties }): ReactElement => (
  <Logo.Logo
    variant="icon"
    style={{ ...style, "--logo-color": "black" } as CSSProperties}
  />
);

export const DIAGRAM: DiagramDef = {
  viewBox: "-100 -30 1100 360",
  variant: "pill",
  nodes: [
    {
      id: "hardware_daq",
      x: 110,
      y: 40,
      w: 130,
      h: 50,
      narrowHeight: 62,
      label: "hardware_daq",
      icon: Icon.Logo.NI,
    },
    {
      id: "ext_ecu",
      x: 110,
      y: 150,
      w: 130,
      h: 50,
      narrowHeight: 62,
      label: "ext_ecu",
      icon: Icon.Logo.EtherCAT,
    },
    {
      id: "custom_io",
      x: 110,
      y: 260,
      w: 130,
      h: 50,
      narrowHeight: 62,
      label: "custom_io",
      icon: Icon.Logo.Modbus,
    },
    {
      id: "synnax",
      x: 450,
      y: 150,
      w: 76,
      h: 76,
      label: "synnax",
      icon: SynnaxIcon,
    },
    {
      id: "ml_pipeline",
      x: 790,
      y: 40,
      w: 130,
      h: 50,
      label: "ml_pipeline",
      icon: Icon.Python,
    },
    {
      id: "dashboard",
      x: 790,
      y: 150,
      w: 130,
      h: 50,
      label: "dashboard",
      icon: Icon.TypeScript,
    },
    {
      id: "test_runner",
      x: 790,
      y: 260,
      w: 130,
      h: 50,
      label: "test_runner",
      icon: Icon.Terminal,
    },
  ],
  edges: [
    { from: "hardware_daq", to: "synnax" },
    { from: "ext_ecu", to: "synnax" },
    { from: "custom_io", to: "synnax" },
    { from: "synnax", to: "ml_pipeline" },
    { from: "synnax", to: "dashboard" },
    { from: "synnax", to: "test_runner" },
  ],
};

const STATE: CalcDiagramState = {
  activeNodes: ["synnax"],
  nodeValues: {
    hardware_daq: "NI · LabJack",
    ext_ecu: "EtherCAT · OPC UA",
    custom_io: "Modbus · serial",
    synnax: "",
    ml_pipeline: "Python",
    dashboard: "TypeScript",
    test_runner: "CI/CD",
  },
  excludedNodes: [],
  alarmNodes: [],
};

export const EcosystemDiagram = (): ReactElement => (
  <div className="sdks-ecosystem">
    <Diagram def={DIAGRAM} state={STATE} />
  </div>
);

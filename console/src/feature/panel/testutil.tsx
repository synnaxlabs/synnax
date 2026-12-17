// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel, resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Panel as PPanel } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { Mosaic } from "@/feature/panel/Mosaic";
import { Panel } from "@/platform/panel";

/** The text a probe tab shows for its resource key, or for its type on a view tab. */
export const probeText = (key: string): string => `opened ${key}`;

const ProbeContent = (): ReactElement => {
  const tab = PPanel.useTab({});
  return (
    <Text.Text>
      {probeText(tab.variant === "resource" ? tab.resource.key : tab.type)}
    </Text.Text>
  );
};

const PROBE: Panel.Tab = {
  title: "Probe",
  Content: ProbeContent,
  Name: () => <Text.Text>probe</Text.Text>,
  Icon: () => <Icon.Visualize />,
};

const createTab = (): panel.NewTab => ({
  variant: "view",
  key: uuid.create(),
  type: "probe",
});

export interface ProbeMosaicProps {
  /** The resource and view types whose tabs show {@link probeText}. */
  types: (resource.Type | string)[];
}

// Fixed over the right half of the viewport, so a pointer drag can reach the layout
// whatever the spec renders beside it.
const LAYOUT_STYLE: CSSProperties = {
  position: "fixed",
  top: 0,
  right: 0,
  width: "50vw",
  height: "100vh",
  display: "flex",
};

/** Renders the layout, so a spec can drop a resource into it and see its tab open. */
export const ProbeMosaic = ({ types }: ProbeMosaicProps): ReactElement => (
  <Panel.RendererContext value={Object.fromEntries(types.map((t) => [t, PROBE]))}>
    <div style={LAYOUT_STYLE}>
      <Mosaic onCreateTab={createTab} />
    </div>
  </Panel.RendererContext>
);

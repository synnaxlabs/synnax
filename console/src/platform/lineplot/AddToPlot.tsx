// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/lineplot/AddToPlot.css";

import { lineplot, panel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { LinePlot, Panel as PPanel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Panel } from "@/platform/panel";

export interface AddToPlotProps {
  /** Whether the plot already shows everything the item would add. */
  isAdded: (plot: lineplot.LinePlot) => boolean;
  /** Why the plot cannot take what the item would add, if it cannot. */
  refuse?: (plot: lineplot.LinePlot) => string | undefined;
  onAdd: (plot: lineplot.Key) => void;
}

/**
 * The Add to plot submenu, which lists the line plots open in the panel. A plot that
 * already shows everything stays in the list, checked. Absent with none open.
 */
export const AddToPlot = (props: AddToPlotProps): ReactElement | null => {
  const panelKey = Panel.useActiveKey();
  return panelKey == null ? null : <Plots {...props} panelKey={panelKey} />;
};

interface PlotsProps extends AddToPlotProps {
  panelKey: panel.Key;
}

const Plots = ({
  isAdded,
  refuse,
  onAdd,
  panelKey,
}: PlotsProps): ReactElement | null => {
  const root = PPanel.useRoot({ key: panelKey });
  const keys = panel
    .tabs(root)
    .flatMap((t) =>
      t.variant === "resource" && t.resource.type === lineplot.TYPE_RESOURCE_ID.type
        ? [t.resource.key]
        : [],
    );
  const plots = LinePlot.useResultMultiple({ keys }).data ?? [];
  if (keys.length === 0) return null;
  return (
    <Menu.Sub itemKey="addToPlot" textValue="Add to plot">
      <Menu.SubTrigger>
        <Icon.LinePlot />
        Add to plot
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Add to plot">
        <Menu.Menu gap="small">
          {plots.map((plot) => {
            const added = isAdded(plot);
            const refusal = added ? undefined : refuse?.(plot);
            return (
              <Menu.Item
                key={plot.key}
                itemKey={plot.key}
                textValue={plot.name}
                disabled={added || refusal != null}
                tooltip={refusal}
                tooltipLocation="right"
                onClick={() => onAdd(plot.key)}
              >
                <Icon.LinePlot />
                <Text.Text overflow="fade" className={CSS.BE("add-to-plot", "name")}>
                  {plot.name}
                </Text.Text>
                {added && <Icon.Check className={CSS.BE("add-to-plot", "check")} />}
              </Menu.Item>
            );
          })}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};

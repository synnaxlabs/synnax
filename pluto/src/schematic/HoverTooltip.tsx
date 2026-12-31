// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { useOptionsStore } from "@xyflow/react";
import { type ReactElement, useEffect, useState } from "react";

import { Control } from "@/schematic/control";
import { Node } from "@/schematic/node";
import { useElementConfig } from "@/schematic/queries";
import { Tooltip } from "@/schematic/tooltip";
import { Diagram } from "@/vis/diagram";
import { Problem } from "@/vis/problem";

const CONTROL_ICON_SELECTOR = `.${Control.ICON_CLASS}`;

type ConfigTooltipProps = Omit<Tooltip.PanelProps, "stateChannels" | "commandChannels">;

const ConfigTooltip = ({ config, ...rest }: ConfigTooltipProps): ReactElement => (
  <Tooltip.Panel
    {...rest}
    config={config}
    stateChannels={Node.channelsOf(config)}
    commandChannels={Node.useCommandChannels(config)}
  />
);

interface SymbolTooltipProps {
  anchor: HTMLElement;
  nodeKey: string;
}

const SymbolTooltip = ({
  anchor,
  nodeKey,
}: SymbolTooltipProps): ReactElement | null => {
  const config = useElementConfig({ elKey: nodeKey });
  const causes = Problem.useCauses().filter(({ parts }) =>
    parts.some(({ key }) => key === nodeKey),
  );
  if (config == null || !Node.isConfig(config)) return null;
  const reasons = causes.map((cause) => (
    <Problem.Reason key={cause.key} cause={cause} part={nodeKey} />
  ));
  return (
    <ConfigTooltip
      anchor={anchor}
      config={config}
      header={reasons.length > 0 ? <Flex.Box y>{reasons}</Flex.Box> : null}
      deletedExplained={causes.some(({ kind }) => kind === "deleted")}
    />
  );
};

/**
 * HoverTooltip shows the configuration of the symbol under the pointer. It holds the
 * hover itself, so a move of the pointer over the canvas draws nothing else. Render it
 * inside the diagram.
 */
export const HoverTooltip = (): ReactElement | null => {
  const domNode = useOptionsStore((s) => s.domNode);
  const hidden = Tooltip.useIsHidden();
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  useEffect(() => {
    if (domNode == null) return;
    // The control icon is inside the node and has a tooltip of its own. A pointer that
    // rests on a symbol while the schematic leaves edit mode sends moves, but no enter.
    const handleMove = ({ target }: MouseEvent): void => {
      const el = target instanceof Element ? target : null;
      const overControl = el?.closest(CONTROL_ICON_SELECTOR) != null;
      setAnchor(
        overControl ? null : (el?.closest<HTMLElement>(Diagram.NODE_SELECTOR) ?? null),
      );
    };
    const handleLeave = (): void => setAnchor(null);
    domNode.addEventListener("mousemove", handleMove);
    domNode.addEventListener("mouseleave", handleLeave);
    return () => {
      domNode.removeEventListener("mousemove", handleMove);
      domNode.removeEventListener("mouseleave", handleLeave);
    };
  }, [domNode]);
  const nodeKey = anchor?.getAttribute("data-id");
  if (hidden || anchor == null || nodeKey == null) return null;
  return <SymbolTooltip key={nodeKey} anchor={anchor} nodeKey={nodeKey} />;
};

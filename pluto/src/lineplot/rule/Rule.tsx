// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/rule/Rule.css";

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { state } from "@synnaxlabs/lyra/state";
import { Text } from "@synnaxlabs/lyra/text";
import { box, color } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef } from "react";
import { createPortal } from "react-dom";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { useContext } from "@/lineplot/Frame";
import { rule } from "@/lineplot/rule/aether";

/**
 * Formats the position of a rule.
 * @param position - The position in the unit that the rule shows.
 * @returns The position with at least two decimals and three significant digits.
 */
export const formatPosition = (position: number): string => {
  const magnitude = position === 0 ? 0 : Math.floor(Math.log10(Math.abs(position)));
  return position.toFixed(Math.min(Math.max(2 - magnitude, 2), 100));
};

export interface RuleProps
  extends
    Omit<
      z.input<typeof rule.ruleStateZ>,
      "drag" | "pixelPosition" | "value" | "proposal"
    >,
    Omit<Flex.BoxProps, "color">,
    Aether.ComponentProps {
  label?: string;
  onLabelChange?: (label: string) => void;
  units?: string;
  onUnitsChange?: (label: string) => void;
  onPositionChange?: (position: number) => void;
  onSelect?: () => void;
}

export const Rule = ({
  aetherKey,
  label,
  position: propsPosition,
  onLabelChange,
  onPositionChange,
  onUnitsChange,
  units = "",
  color: colorVal,
  lineWidth,
  lineDash,
  className,
  onSelect,
  style,
  ...rest
}: RuleProps): ReactElement | null => {
  const [internalLabel, setInternalLabel] = state.usePurePassthrough({
    value: label,
    onChange: onLabelChange,
    initialValue: "",
  });

  const onPositionChangeRef = useSyncedRef(onPositionChange);
  const proposalKeyRef = useRef<number | null>(null);

  const [, { pixelPosition, drag, value }, setState] = Aether.use({
    aetherKey,
    type: rule.Rule.TYPE,
    schema: rule.ruleStateZ,
    initialState: {
      color: colorVal,
      position: propsPosition,
      lineWidth,
      lineDash,
    },
    onAetherChange: ({ proposal }: z.infer<typeof rule.ruleStateZ>) => {
      if (proposal == null || proposal.key === proposalKeyRef.current) return;
      proposalKeyRef.current = proposal.key;
      onPositionChangeRef.current?.(proposal.position);
    },
  });

  const pixelPosRef = useSyncedRef(pixelPosition);

  const { viewportElement } = useContext("Rule.Rule");

  const dragStartRef = useRef(pixelPosition);

  useEffect(() => {
    setState((p) => ({
      ...p,
      position: propsPosition,
      color: colorVal,
      lineWidth,
      lineDash,
    }));
  }, [propsPosition, colorVal, lineWidth, lineDash]);

  const handleDragStart = Cursor.useDrag({
    onStart: () => {
      onSelect?.();
      dragStartRef.current = pixelPosRef.current;
    },
    onMove: (b: box.Box) => {
      setState((p) => ({
        ...p,
        drag: (dragStartRef.current ?? 0) + box.signedHeight(b),
      }));
    },
    onEnd: () => {
      setState((p) => ({ ...p, drag: null }));
    },
  });

  const topStyle = { top: `calc(${drag ?? pixelPosition}px - 0.5rem)` };

  const borderColor = color.cssString(colorVal);
  const colorStyles = {
    tag: {
      borderColor,
      backgroundColor: color.hex(color.setOpacity(colorVal, 0.75)),
      ...style,
    },
    divider: { borderColor },
  };

  if (propsPosition == null || pixelPosition == null) return null;

  const textColor = color.pickByContrast(colorVal, "black", "white");
  const draggable = onPositionChange != null;
  const shownPosition = formatPosition(value ?? propsPosition);

  const content = (
    <div className={CSS.B("rule")} style={topStyle}>
      <div
        className={CSS.cls(
          CSS.BE("rule", "drag-handle"),
          draggable && Cursor.DRAG_CLASS,
        )}
        onPointerDown={draggable ? handleDragStart : undefined}
      />
      <Flex.Box
        x
        align="center"
        className={CSS.cls(className, CSS.BE("rule", "tag"))}
        bordered
        onClick={onSelect}
        empty
        rounded
        style={colorStyles.tag}
        {...rest}
      >
        <Text.MaybeEditable
          className={CSS.BE("rule", "label")}
          level="small"
          value={onLabelChange == null ? (label ?? "") : internalLabel}
          onChange={onLabelChange == null ? undefined : setInternalLabel}
          color={textColor}
        />
        <Divider.Divider y style={colorStyles.divider} />
        <Flex.Box x align="center" className={CSS.BE("rule", "value")}>
          <Text.MaybeEditable
            value={shownPosition}
            onChange={
              onPositionChange == null
                ? undefined
                : (v) => {
                    const num = Number(v);
                    if (!isFinite(num)) return false;
                    onPositionChange(num);
                    // A text that formats to the shown value would stay on screen,
                    // as the value it waits for never changes.
                    return formatPosition(num) !== shownPosition;
                  }
            }
            level="small"
            color={textColor}
          />
          {units.length > 0 && (
            <Text.MaybeEditable
              level="small"
              color={textColor}
              value={units}
              onChange={onUnitsChange}
            />
          )}
        </Flex.Box>
      </Flex.Box>
    </div>
  );

  if (viewportElement == null) return content;
  return createPortal(content, viewportElement);
};

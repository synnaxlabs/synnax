// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import type { schematic } from "@synnaxlabs/client";
import { Color as Base } from "@synnaxlabs/lyra/color";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { position } from "@synnaxlabs/lyra/position";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Color, Schematic } from "@synnaxlabs/pluto";
import { color } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/platform/css";

type Value = schematic.symbol.Paint;
type Kind = "drawing" | Value["type"];

export interface PaintProps {
  value?: Value;
  onChange: (value?: Value) => void;
  /** entryState is the state whose entries color `entry` paint, if it has any. */
  entryState?: string;
  /** drawingColor is the color that the drawing gives the shapes. */
  drawingColor?: color.Crude;
  /** entryColor is the color of the entry that the editor shows. */
  entryColor?: color.Crude;
  /**
   * lock says why Drawing cannot clear the paint, if it cannot: another look gives the
   * paint and the part sets none of its own.
   */
  lock?: string;
  "aria-label": string;
}

const NAMES: Record<Kind, string> = {
  drawing: "Drawing",
  color: "Color",
  entry: "State color",
  contrast: "Contrast",
  node: "Node color",
  theme: "Theme gray",
};

const KINDS: Kind[] = ["drawing", "color", "entry", "contrast", "node", "theme"];

const NOTES: Record<Kind, string> = {
  drawing: "The shapes keep the colors of the drawing.",
  color: "One color in every state.",
  entry: "Each state draws the color of its enumeration entry.",
  contrast: "Black or white, whichever reads on the entry color.",
  node: "Each node on a schematic sets this color.",
  theme: "A gray of the theme by its use, so the shapes follow the theme.",
};

const NO_ENUMERATION =
  "The state has no enumeration. Select it under States to add one.";

const ICONS: Record<Kind, ReactElement> = {
  drawing: <Icon.Schematic />,
  color: <Icon.Swatches />,
  entry: <Icon.Enumeration />,
  contrast: <Icon.Contrast />,
  node: <Icon.Node />,
  theme: <Icon.Opacity />,
};

const { GRAY_ROLE_NAMES, grayOf } = Schematic.Node.Custom;

const ROLES = Object.keys(GRAY_ROLE_NAMES) as schematic.symbol.GrayRole[];

/** DEFAULT_ROLE is the role that a paint takes when its kind turns to a theme gray. */
const DEFAULT_ROLE: schematic.symbol.GrayRole = "wall";

// The dialog is wider than the field, so it lines up with the right edge of the field
// and grows left, over the labels, to stay inside the editor.
const RIGHT_EDGE: position.LocationPreference = {
  targetCorner: "right",
  dialogCorner: "right",
};

// The trigger shows the color that the paint draws, so only a paint with no single
// color here shows its icon.
const TRIGGER_ICONS: Partial<Record<Kind, ReactElement>> = {
  entry: ICONS.entry,
  contrast: ICONS.contrast,
  node: ICONS.node,
};

/**
 * Paint picks the paint of a fill or stroke: the color of the drawing, a color, the
 * color of the entry of a state, black or white on that color, the color of the node,
 * or a gray of the theme.
 */
export const Paint = ({
  value,
  onChange,
  entryState,
  drawingColor,
  entryColor,
  lock,
  "aria-label": ariaLabel,
}: PaintProps): ReactElement => {
  const t = Theming.use();
  const { gray } = t.colors;
  const kind: Kind = value?.type ?? "drawing";
  const binding = Color.useBinding(
    value?.type === "color" ? value.value : undefined,
    (ref) => onChange(ref == null ? undefined : { type: "color", value: ref }),
  );
  let shown: color.Crude | undefined;
  if (kind === "drawing") shown = drawingColor;
  else if (kind === "color") shown = binding.value;
  else if (kind === "entry") shown = entryColor;
  else if (value?.type === "theme") shown = grayOf(value.role, t);
  const handleKindChange = (next: Kind) => {
    if (next === kind) return;
    if (next === "drawing") return onChange(undefined);
    if (next === "node") return onChange({ type: "node" });
    if (next === "theme") return onChange({ type: "theme", role: DEFAULT_ROLE });
    if (next === "entry" || next === "contrast") {
      if (entryState != null) onChange({ type: next, state: entryState });
      return;
    }
    const start = shown == null || color.opacity(shown) === 0 ? gray.l8 : shown;
    onChange({
      type: "color",
      value: { type: "fixed", value: color.construct(start) },
    });
  };
  let text = NAMES[kind];
  if (kind === "color" && shown != null) text = color.hex(shown).toUpperCase();
  else if (value?.type === "theme") text = `${GRAY_ROLE_NAMES[value.role]} gray`;
  return (
    <Dialog.Frame
      variant="floating"
      location={RIGHT_EDGE}
      className={CSS.BE("symbol-editor", "paint-frame")}
    >
      <Dialog.Trigger
        hideCaret
        variant="outlined"
        justify="start"
        aria-label={ariaLabel}
        className={CSS.BE("symbol-editor", "paint")}
      >
        {(shown == null ? TRIGGER_ICONS[kind] : undefined) ?? (
          <span
            className={CSS.BE("symbol-editor", "swatch")}
            style={
              shown == null
                ? undefined
                : ({
                    "--console-symbol-editor-swatch": color.cssString(shown),
                  } as CSSProperties)
            }
          />
        )}
        {text}
      </Dialog.Trigger>
      <Dialog.Dialog
        aria-label={`Options for ${ariaLabel}`}
        className={CSS.BE("symbol-editor", "paint-dialog")}
      >
        <Flex.Box y gap={0} className={CSS.BE("symbol-editor", "paint-kinds")}>
          <Menu.Menu value={kind} onChange={(k: string) => handleKindChange(k as Kind)}>
            {KINDS.map((k) => {
              const noEntry = (k === "entry" || k === "contrast") && entryState == null;
              const drawingLocked = k === "drawing" && lock != null;
              return (
                <Menu.Item
                  key={k}
                  itemKey={k}
                  disabled={noEntry || drawingLocked}
                  tooltip={drawingLocked ? lock : noEntry ? NO_ENUMERATION : undefined}
                >
                  {ICONS[k]}
                  {NAMES[k]}
                </Menu.Item>
              );
            })}
          </Menu.Menu>
        </Flex.Box>
        {kind === "color" && (
          <Base.Picker
            value={binding.value}
            onChange={binding.onChange}
            library={binding.library}
            className={CSS.BE("symbol-editor", "paint-picker")}
          />
        )}
        {value?.type === "theme" && (
          <Flex.Box y gap={0} className={CSS.BE("symbol-editor", "paint-roles")}>
            <Menu.Menu
              value={value.role}
              onChange={(role: string) =>
                onChange({ type: "theme", role: role as schematic.symbol.GrayRole })
              }
            >
              {ROLES.map((role) => (
                <Menu.Item key={role} itemKey={role}>
                  <span
                    className={CSS.BE("symbol-editor", "swatch")}
                    style={
                      {
                        "--console-symbol-editor-swatch": color.cssString(
                          grayOf(role, t),
                        ),
                      } as CSSProperties
                    }
                  />
                  {GRAY_ROLE_NAMES[role]}
                </Menu.Item>
              ))}
            </Menu.Menu>
          </Flex.Box>
        )}
        {kind !== "color" && (
          <Text.Text
            level="small"
            color={9}
            className={CSS.BE("symbol-editor", "paint-note")}
          >
            {NOTES[kind]}
          </Text.Text>
        )}
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Schematic } from "@synnaxlabs/pluto";
import { type bounds, type location, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Pane } from "@/feature/schematic/symbol/edit/pane";

const path = Schematic.Symbol.formPath;

const PERCENT: bounds.Bounds = { lower: 0, upper: 100 };

/** SIDE_ICONS show the side of the drawing that a handle faces. */
export const SIDE_ICONS: Record<location.Outer, ReactElement> = {
  left: <Icon.Arrow.Left />,
  right: <Icon.Arrow.Right />,
  top: <Icon.Arrow.Up />,
  bottom: <Icon.Arrow.Down />,
};

const SIDES: location.Outer[] = ["left", "right", "top", "bottom"];

export interface HandleInspectorProps {
  handle: string;
}

/** HandleInspector edits where one handle sits on the drawing and the side it faces. */
export const HandleInspector = ({
  handle: key,
}: HandleInspectorProps): ReactElement | null => {
  const handles = Form.useFieldValue(path.data.handles);
  const { get, set } = Form.useContext();
  const index = handles.findIndex((h) => h.key === key);
  const handle = handles.at(index);
  if (index < 0 || handle == null) return null;
  // A late commit of a number field reads the handle as it is then.
  const update = (
    next: (current: schematic.symbol.Handle) => Partial<schematic.symbol.Handle>,
  ) => {
    const current = get(path.data.handles[key], { optional: true })?.value;
    if (current != null) set(path.data.handles[key], { ...current, ...next(current) });
  };
  const axis = (a: "x" | "y") => (
    <Input.Numeric
      aria-label={a.toUpperCase()}
      value={Math.round(handle.position[a] * 100)}
      onChange={(v) =>
        update(({ position }) => ({ position: { ...position, [a]: v / 100 } }))
      }
      bounds={PERCENT}
      endContent="%"
    />
  );
  return (
    <Pane.Pane>
      <Pane.Header
        title={`Handle ${index + 1}`}
        detail="Drag it on the drawing to move it"
      />
      <Pane.Body>
        <Form.Section title="Connection">
          <Input.Item label="Faces" padHelpText={false}>
            <Select.Buttons<location.Outer>
              aria-label="Faces"
              value={handle.orientation}
              onChange={(orientation: location.Outer) =>
                update(() => ({ orientation }))
              }
            >
              {SIDES.map((s) => (
                <Select.Item<location.Outer>
                  key={s}
                  itemKey={s}
                  tooltip={strings.capitalize(s)}
                  aria-label={strings.capitalize(s)}
                >
                  {SIDE_ICONS[s]}
                </Select.Item>
              ))}
            </Select.Buttons>
          </Input.Item>
          <Input.Item label="Across" padHelpText={false}>
            {axis("x")}
          </Input.Item>
          <Input.Item label="Down" padHelpText={false}>
            {axis("y")}
          </Input.Item>
        </Form.Section>
      </Pane.Body>
    </Pane.Pane>
  );
};

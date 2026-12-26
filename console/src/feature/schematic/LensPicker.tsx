// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Schematic } from "@synnaxlabs/pluto";
import { location, TimeSpan } from "@synnaxlabs/x";
import { type PointerEvent, type ReactElement, useEffect, useRef } from "react";

import { Session } from "@/session";

interface Entry {
  key: Session.Schematic.Lens;
  name: string;
  tooltip: string;
}

const LENSES: Entry[] = [
  { key: "all", name: "All", tooltip: "Show everything" },
  {
    key: "active",
    name: "Active",
    tooltip: "Highlight active symbols and off-nominal readings",
  },
  {
    key: "controls",
    name: "Controls",
    tooltip: "Highlight controls and readings",
  },
];

// A pointer that only crosses a button on its way to another control shows nothing.
const PREVIEW_DELAY = TimeSpan.milliseconds(120);

export interface LensPickerProps {
  /** The lens that shows while the pointer rests on its button, or null for none. */
  preview: Session.Schematic.Lens | null;
  onPreview: (lens: Session.Schematic.Lens | null) => void;
}

/**
 * Picks what stays bright on a schematic that a person watches. A click keeps a lens,
 * and Escape goes back to the one that shows everything.
 */
export const LensPicker = ({ preview, onPreview }: LensPickerProps): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const lens = Session.Schematic.useSelectLens();
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  // A picker that goes away under the pointer gets no pointer leave.
  useEffect(
    () => () => {
      clearTimeout(timer.current);
      onPreview(null);
    },
    [onPreview],
  );
  const show = (next: Session.Schematic.Lens | null): void => {
    clearTimeout(timer.current);
    onPreview(next);
  };
  const keep = (next: Session.Schematic.Lens): void => {
    show(null);
    dispatch(Session.Schematic.setLens({ key, lens: next }));
  };
  const handleEnter = (e: PointerEvent, next: Session.Schematic.Lens): void => {
    // A finger has no hover, so a tap only keeps the lens.
    if (e.pointerType === "touch") return;
    clearTimeout(timer.current);
    if (preview != null) onPreview(next);
    else timer.current = setTimeout(() => onPreview(next), PREVIEW_DELAY.milliseconds);
  };
  return (
    <>
      {lens !== "all" && (
        <Shortcut.Handler command={Shortcut.CANCEL_COMMAND} onRun={() => keep("all")} />
      )}
      <Select.Buttons
        variant="outlined"
        value={lens}
        onChange={keep}
        onPointerLeave={() => show(null)}
      >
        {LENSES.map(({ key, name, tooltip }) => (
          <Select.Item
            key={key}
            itemKey={key}
            size="small"
            onPointerEnter={(e) => handleEnter(e, key)}
            tooltip={tooltip}
            tooltipLocation={location.BOTTOM_CENTER}
          >
            {name}
          </Select.Item>
        ))}
      </Select.Buttons>
    </>
  );
};

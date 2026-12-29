// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/Problems.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import { location, strings, unique } from "@synnaxlabs/x";
import { type FocusEvent, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";

const LIST_LOCATION = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

const MAX_NAMES = 3;

const namesOf = ({ symbols }: Schematic.Problem.Cause): string =>
  unique
    .unique(symbols.flatMap(({ name }) => (name === "" ? [] : name)))
    .slice(0, MAX_NAMES)
    .join(", ");

interface LineProps {
  cause: Schematic.Problem.Cause;
  /** Called with whether the pointer or the keyboard is on the line. */
  onPoint: (pointed: boolean) => void;
  onOpen?: () => void;
}

const Line = ({ cause, onPoint, onOpen }: LineProps): ReactElement => {
  const { kind, source, message } = cause;
  const Glyph = Schematic.Problem.ICONS[kind];
  // A click that opens the list moves the focus into it, which points at nothing.
  const handleFocus = ({ currentTarget }: FocusEvent): void => {
    if (currentTarget.matches(":focus-visible")) onPoint(true);
  };
  return (
    <Button.Button
      variant="text"
      size="small"
      full="x"
      className={CSS.BE("schematic-problems", "line")}
      preventClick={onOpen == null}
      onClick={onOpen}
      onPointerEnter={() => onPoint(true)}
      onPointerLeave={() => onPoint(false)}
      onFocus={handleFocus}
      onBlur={() => onPoint(false)}
    >
      <Text.Text el="span" level="small" status="warning">
        <Glyph />
      </Text.Text>
      <Text.Text el="span" level="small" weight={500} color={11}>
        {source ?? message}
      </Text.Text>
      <Text.Text el="span" level="small" color={10} overflow="fade">
        {source == null ? namesOf(cause) : message}
      </Text.Text>
      <Text.Text
        el="span"
        level="small"
        variant="numeric"
        color={9}
        className={CSS.BE("schematic-problems", "count")}
      >
        {Schematic.Problem.countSymbols(cause)}
      </Text.Text>
    </Button.Button>
  );
};

interface ListProps {
  causes: Schematic.Problem.Cause[];
  onOpen: () => void;
}

// Pointing at a line keeps only the symbols that its cause touches bright.
const List = ({ causes, onOpen }: ListProps): ReactElement => {
  const [pointed, setPointed] = useState<string | null>(null);
  const symbols = causes.find(({ key }) => key === pointed)?.symbols;
  const parts = symbols == null ? null : new Set(symbols.map(({ key }) => key));
  Schematic.Lens.useFocus(parts, { fadesLost: true });
  const open = Panel.useOpenResource();
  return (
    <Flex.Box y empty className={CSS.BE("schematic-problems", "list")}>
      {causes.map((cause) => {
        const { key, opens } = cause;
        const handleOpen = (): void => {
          if (opens == null) return;
          onOpen();
          open({ id: opens });
        };
        return (
          <Line
            key={key}
            cause={cause}
            onPoint={(on) =>
              setPointed((prev) => (on ? key : prev === key ? null : prev))
            }
            onOpen={opens == null ? undefined : handleOpen}
          />
        );
      })}
    </Flex.Box>
  );
};

// The frame gives the focus back to the button when Escape closes the list.
const Count = (props: Button.ButtonProps): ReactElement => {
  const { triggerRef } = Dialog.useContext();
  return <Button.Button ref={triggerRef} size="small" status="warning" {...props} />;
};

interface CausesProps {
  causes: Schematic.Problem.Cause[];
}

const Causes = ({ causes }: CausesProps): ReactElement => {
  const { close, frame, trigger, dialog } = Dialog.useHoverOpen();
  return (
    <div className={CSS.cls(CSS.B("schematic-problems"), Vis.CONTROLS_PINNED_CLASS)}>
      <Dialog.Frame {...frame} location={LIST_LOCATION}>
        <Count aria-label={strings.count(causes.length, "data problem")} {...trigger}>
          <Icon.Warning />
          {causes.length}
        </Count>
        <Dialog.Dialog
          rounded="medium"
          className={CSS.BE("schematic-problems", "dialog")}
          {...dialog}
        >
          <List causes={causes} onOpen={close} />
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

/**
 * How many causes keep symbols of the schematic from good data, under its toolbar. It
 * stays when the toolbar fades out. Its list names them, and opens what to fix.
 */
export const Problems = (): ReactElement | null => {
  const causes = Schematic.Problem.useCauses();
  // The open list leaves with the last cause, so it never opens by itself later.
  return causes.length === 0 ? null : <Causes causes={causes} />;
};

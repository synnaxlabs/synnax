// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/vis/Problems.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Problem } from "@synnaxlabs/pluto";
import { location, strings, unique } from "@synnaxlabs/x";
import { type FocusEvent, type ReactElement, type Ref, useState } from "react";

import { CSS } from "@/platform/css";
import { Panel } from "@/platform/panel";
import { CONTROLS_PINNED_CLASS } from "@/platform/vis/Controls";

const LIST_LOCATION = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

const MAX_NAMES = 3;

const namesOf = ({ parts }: Problem.Cause): string =>
  unique
    .unique(parts.flatMap(({ name }) => (name === "" ? [] : name)))
    .slice(0, MAX_NAMES)
    .join(", ");

interface LineProps {
  cause: Problem.Cause;
  /** Called with whether the pointer or the keyboard is on the line. */
  onPoint: (pointed: boolean) => void;
  onOpen?: () => void;
}

const Line = ({ cause, onPoint, onOpen }: LineProps): ReactElement => {
  const { kind, source, message } = cause;
  const Glyph = Problem.ICONS[kind];
  // A click that opens the list moves the focus into it, which points at nothing.
  const handleFocus = ({ currentTarget }: FocusEvent): void => {
    if (currentTarget.matches(":focus-visible")) onPoint(true);
  };
  return (
    <Button.Button
      variant="text"
      size="small"
      full="x"
      className={CSS.BE("problems", "line")}
      preventClick={onOpen == null}
      onClick={onOpen}
      onPointerEnter={() => onPoint(true)}
      onPointerLeave={() => onPoint(false)}
      onFocus={handleFocus}
      onBlur={() => onPoint(false)}
    >
      <Text.Text el="span" level="small" {...Problem.toneOf(kind)}>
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
        className={CSS.BE("problems", "count")}
      >
        {Problem.countParts(cause)}
      </Text.Text>
    </Button.Button>
  );
};

interface ListProps {
  causes: Problem.Cause[];
  onOpen: () => void;
}

// Pointing at a line keeps only the parts that its cause touches bright.
const List = ({ causes, onOpen }: ListProps): ReactElement => {
  const [pointed, setPointed] = useState<string | null>(null);
  const touched = causes.find(({ key }) => key === pointed)?.parts;
  const focus = touched == null ? null : new Set(touched.map(({ key }) => key));
  Problem.useFocus(focus);
  const open = Panel.useOpenResource();
  return (
    <Flex.Box y empty className={CSS.BE("problems", "list")}>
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
  return <Button.Button ref={triggerRef} size="small" {...props} />;
};

export interface ProblemsProps {
  /**
   * Whether the count stays when the toolbar fades out. While its list is open, it
   * always does.
   */
  pinned: boolean;
  /** Receives the element of the count while it shows. */
  ref?: Ref<HTMLDivElement>;
}

interface CausesProps extends ProblemsProps {
  causes: Problem.Cause[];
}

const Causes = ({ causes, pinned, ref }: CausesProps): ReactElement => {
  const { close, frame, trigger, dialog } = Dialog.useHoverOpen();
  // Yellow says that data is lost, and a part with no channel lost none.
  const isLost = causes.some(({ kind }) => kind !== "unset");
  return (
    <div
      ref={ref}
      className={CSS.cls(
        CSS.B("problems"),
        (pinned || frame.visible) && CONTROLS_PINNED_CLASS,
      )}
    >
      <Dialog.Frame {...frame} location={LIST_LOCATION}>
        <Count
          status={isLost ? "warning" : undefined}
          aria-label={strings.count(causes.length, "data problem")}
          {...trigger}
        >
          <Icon.Warning />
          {causes.length}
        </Count>
        <Dialog.Dialog
          aria-label="Data problems"
          rounded="medium"
          className={CSS.BE("problems", "dialog")}
          {...dialog}
        >
          <List causes={causes} onOpen={close} />
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

/**
 * How many causes keep parts of the view from good data, under its toolbar. Its list
 * names them, and opens what to fix. Render it in the {@link Controls} of the view.
 */
export const Problems = (props: ProblemsProps): ReactElement | null => {
  const causes = Problem.useCauses();
  // The open list leaves with the last cause, so it never opens by itself later.
  return causes.length === 0 ? null : <Causes causes={causes} {...props} />;
};

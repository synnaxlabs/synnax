// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/log/Controls.css";

import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Log as Base } from "@synnaxlabs/pluto";
import { location, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

// Keeps a press or a copy in the search box from reaching the log around it.
const stopPropagation = (e: React.SyntheticEvent): void => e.stopPropagation();

const NEXT_BINDING = Shortcut.parse("Enter");
const PREVIOUS_BINDING = Shortcut.parse("Shift+Enter");

// A read shows only once it lasts this long, and then stays for at least MIN_SHOWN,
// so a fast read does not flash.
const SHOW_DELAY = TimeSpan.milliseconds(200);
const MIN_SHOWN = TimeSpan.milliseconds(300);

const useShownAfterDelay = (active: boolean): boolean => {
  const [shown, setShown] = useState(false);
  const shownAt = useRef(0);
  useEffect(() => {
    if (active === shown) return;
    const wait = active
      ? SHOW_DELAY.milliseconds
      : Math.max(0, MIN_SHOWN.milliseconds - (performance.now() - shownAt.current));
    const timeout = setTimeout(() => {
      if (active) shownAt.current = performance.now();
      setShown(active);
    }, wait);
    return () => clearTimeout(timeout);
  }, [active, shown]);
  return shown;
};

// A button that opens a box to find and filter the lines of a log.
const Search = (): ReactElement => {
  const key = Base.useKey();
  const dispatch = Session.useDispatch();
  const search = Session.Log.useSelectSearch();
  const { jump, status } = Base.useJump();
  const reading = useShownAfterDelay(status === "reading");
  const searchedTo = Base.useSearchedTo();
  // A stored search shows, so the lines it hides are never a surprise.
  const [open, setOpen] = useState(search.text !== "");
  const set = (change: Partial<Session.Log.SearchState>): void => {
    dispatch(Session.Log.setSearch({ key, ...change }));
  };
  const close = (): void => {
    set({ text: "" });
    setOpen(false);
  };
  if (!open)
    return (
      <Button.Button
        size="small"
        onClick={() => setOpen(true)}
        tooltip="Search"
        tooltipLocation={location.BOTTOM_LEFT}
        aria-label="Search"
      >
        <Icon.Search />
      </Button.Button>
    );
  const invalid = Base.search.invalid(search);
  return (
    <Flex.Box
      y
      gap="tiny"
      className={CSS.cls(
        CSS.BE("log", "search"),
        search.text !== "" && Vis.CONTROLS_PINNED_CLASS,
      )}
      onMouseDown={stopPropagation}
      onCopy={stopPropagation}
    >
      <Flex.Box x gap="tiny" align="center">
        <Input.Text
          value={search.text}
          onChange={(text) => set({ text })}
          size="small"
          autoFocus
          placeholder="Search"
          aria-label="Search text"
          status={invalid ? "error" : undefined}
          onKeyDown={(e) => {
            if (e.key === "Escape") close();
            else if (e.key === "Enter" && !e.nativeEvent.isComposing)
              jump(e.shiftKey ? "previous" : "next");
          }}
        />
        <Button.Button
          size="small"
          variant="text"
          onClick={() => jump("previous")}
          tooltip={
            <Text.Text level="small" color={11}>
              Previous match
              <Shortcut.Text binding={PREVIOUS_BINDING} level="small" />
            </Text.Text>
          }
          aria-label="Previous match"
        >
          <Icon.Caret.Up />
        </Button.Button>
        <Button.Button
          size="small"
          variant="text"
          onClick={() => jump("next")}
          tooltip={
            <Text.Text level="small" color={11}>
              Next match
              <Shortcut.Text binding={NEXT_BINDING} level="small" />
            </Text.Text>
          }
          aria-label="Next match"
        >
          <Icon.Caret.Down />
        </Button.Button>
        <Button.Toggle
          value={search.mode === "regex"}
          onChange={(regex) => set({ mode: regex ? "regex" : "text" })}
          size="small"
          tooltip="Use regex"
          aria-label="Use regex"
        >
          .*
        </Button.Toggle>
        <Button.Toggle
          value={search.filtered}
          onChange={(filtered) => set({ filtered })}
          size="small"
          tooltip="Show only matching lines"
          aria-label="Show only matching lines"
        >
          <Icon.Filter />
        </Button.Toggle>
        <Button.Button
          size="small"
          variant="text"
          onClick={close}
          tooltip={
            <Text.Text level="small" color={11}>
              Close
              <Shortcut.Text command={Shortcut.CANCEL_COMMAND} level="small" />
            </Text.Text>
          }
          aria-label="Close search"
        >
          <Icon.Close />
        </Button.Button>
      </Flex.Box>
      {invalid && <Input.HelpText variant="error">Invalid regex</Input.HelpText>}
      {reading && status !== "none" && (
        <Input.HelpText>Reading stored lines</Input.HelpText>
      )}
      {status === "none" && <Input.HelpText>No more matches</Input.HelpText>}
      {searchedTo !== "" && (
        <Text.Text level="small" color={9}>
          Searched back to {searchedTo}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

export const Controls = (): ReactElement => {
  const key = Base.useKey();
  const hold = Session.Log.useSelectHold();
  const newLines = Base.useNewLines();
  const dispatch = Session.useDispatch();
  const handleHoldChange = (hold: boolean): void => {
    dispatch(Session.Log.setHold({ key, hold }));
  };
  return (
    <Vis.Controls x align="start">
      <Search />
      <Button.Toggle
        value={hold}
        onChange={handleHoldChange}
        size="small"
        aria-label="Pause scrolling"
        className={CSS.cls(hold && Vis.CONTROLS_PINNED_CLASS)}
        tooltipLocation={location.BOTTOM_LEFT}
        tooltip={
          <Text.Text level="small" color={11}>
            {`${hold ? "Resume" : "Pause"} scrolling`}
            <Shortcut.Text command={Base.HOLD_COMMAND} level="small" />
          </Text.Text>
        }
      >
        {hold ? <Icon.Play /> : <Icon.Pause />}
        {hold && newLines > 0 && (
          <Badge.Badge status="success" className={CSS.BE("log-controls", "new-lines")}>
            {`${newLines} new ${newLines === 1 ? "line" : "lines"}`}
          </Badge.Badge>
        )}
      </Button.Toggle>
    </Vis.Controls>
  );
};
Controls.displayName = "Controls";

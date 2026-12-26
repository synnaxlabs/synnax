// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/log/Controls.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Log as Base } from "@synnaxlabs/pluto";
import { location, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

// Right edges aligned, so a tip never covers the field or the other buttons.
const TOOLTIP_LOCATION = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

// The open search sits under the first row, so the tips of that row go above it.
const ROW_TOOLTIP_LOCATION = {
  targetCorner: location.TOP_RIGHT,
  dialogCorner: location.BOTTOM_RIGHT,
};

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

interface CloseProps {
  onClose: () => void;
}

const CloseCommand = ({ onClose }: CloseProps): null => {
  Shortcut.useCommand(Shortcut.CANCEL_COMMAND, onClose);
  return null;
};

interface SearchProps extends CloseProps {
  autoFocus: boolean;
}

// The box that finds and filters the lines of a log.
const Search = ({ onClose, autoFocus }: SearchProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const key = Base.useKey();
  const dispatch = Session.useDispatch();
  const search = Session.Log.useSelectSearch();
  const { jump, status } = Base.useJump();
  const reading = useShownAfterDelay(status === "reading");
  const searchedTo = Base.useSearchedTo();
  const set = (change: Partial<Session.Log.SearchState>): void => {
    dispatch(Session.Log.setSearch({ key, ...change }));
  };
  const invalid = Base.search.invalid(search);
  return (
    // While the box holds the focus, it wins Cancel over the areas around it.
    <Shortcut.Area active focus={ref}>
      <CloseCommand onClose={onClose} />
      <Flex.Box
        ref={ref}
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
            autoFocus={autoFocus}
            // The field blurs and keeps Escape, so the Cancel command never hears it.
            onKeyDown={(e) => {
              if (e.key === "Escape") onClose();
              else if (e.key === "Enter" && !e.nativeEvent.isComposing)
                jump(e.shiftKey ? "previous" : "next");
            }}
            placeholder="Search"
            aria-label="Search text"
            status={invalid ? "error" : undefined}
          />
          <Button.Button
            size="small"
            onClick={() => jump("previous")}
            tooltipLocation={TOOLTIP_LOCATION}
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
            onClick={() => jump("next")}
            tooltipLocation={TOOLTIP_LOCATION}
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
            tooltipLocation={TOOLTIP_LOCATION}
            aria-label="Use regex"
          >
            .*
          </Button.Toggle>
          <Button.Toggle
            value={search.filtered}
            onChange={(filtered) => set({ filtered })}
            size="small"
            tooltip="Show only matching lines"
            tooltipLocation={TOOLTIP_LOCATION}
            aria-label="Show only matching lines"
          >
            <Icon.Filter />
          </Button.Toggle>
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
    </Shortcut.Area>
  );
};

export const Controls = (): ReactElement => {
  const key = Base.useKey();
  const hold = Session.Log.useSelectHold();
  const unseen = Base.useUnseen();
  const dispatch = Session.useDispatch();
  const search = Session.Log.useSelectSearch();
  // A stored search shows, so the lines it hides are never a surprise. Only a
  // press of the toggle takes the focus, so a remount leaves the log's keys alone.
  const [searchView, setSearchView] = useState<"closed" | "restored" | "opened">(
    search.text !== "" ? "restored" : "closed",
  );
  const closeSearch = (): void => {
    dispatch(Session.Log.setSearch({ key, text: "" }));
    setSearchView("closed");
  };
  const rowTooltipLocation =
    searchView === "closed" ? TOOLTIP_LOCATION : ROW_TOOLTIP_LOCATION;
  const handleHoldChange = (hold: boolean): void => {
    dispatch(Session.Log.setHold({ key, hold }));
  };
  return (
    <Vis.Controls y align="end">
      <Flex.Box x gap="small">
        <Button.Toggle
          value={searchView !== "closed"}
          onChange={(open) => (open ? setSearchView("opened") : closeSearch())}
          size="small"
          className={CSS.cls(search.text !== "" && Vis.CONTROLS_PINNED_CLASS)}
          tooltip={
            searchView === "closed" ? (
              "Search"
            ) : (
              <Text.Text level="small" color={11}>
                Close search
                <Shortcut.Text command={Shortcut.CANCEL_COMMAND} level="small" />
              </Text.Text>
            )
          }
          tooltipLocation={rowTooltipLocation}
          aria-label="Search"
        >
          <Icon.Search />
        </Button.Toggle>
        <div
          className={CSS.cls(
            CSS.BE("log-controls", "hold"),
            hold && Vis.CONTROLS_PINNED_CLASS,
          )}
        >
          <Button.Toggle
            value={hold}
            onChange={handleHoldChange}
            size="small"
            aria-label="Pause scrolling"
            tooltipLocation={rowTooltipLocation}
            tooltip={
              <Text.Text level="small" color={11}>
                {`${hold ? "Resume" : "Pause"} scrolling`}
                <Shortcut.Text command={Base.HOLD_COMMAND} level="small" />
              </Text.Text>
            }
          >
            {hold ? <Icon.Play /> : <Icon.Pause />}
          </Button.Toggle>
          {hold && unseen && (
            <Status.Indicator
              variant="success"
              aria-label="New lines"
              className={CSS.BE("log-controls", "unseen")}
            />
          )}
        </div>
      </Flex.Box>
      {searchView !== "closed" && (
        <Search onClose={closeSearch} autoFocus={searchView === "opened"} />
      )}
    </Vis.Controls>
  );
};
Controls.displayName = "Controls";

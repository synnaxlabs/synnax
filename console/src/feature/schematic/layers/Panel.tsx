// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/layers/Layers.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Resize } from "@synnaxlabs/lyra/resize";
import { Theming } from "@synnaxlabs/lyra/theming";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { type Diagram, Schematic } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import {
  type AnimationEvent,
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  useState,
} from "react";

import { Body } from "@/feature/schematic/layers/Body";
import { CSS } from "@/platform/css";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

const WIDTH_BOUNDS = { lower: 180, upper: 480 };

// The name of the keyframes in Layers.css that fold the panel into its button.
const FOLD = "console-schematic-layers-fold";

const SEARCH_ICON = <Icon.Search color={9} />;

// The panel owns every right-click on it, so the canvas opens no menu of its own.
const stopMenu = (e: MouseEvent): void => {
  e.preventDefault();
  e.stopPropagation();
};

/**
 * useInset returns the part of the canvas that the open panel covers, for a fit of the
 * schematic to leave, or undefined while the panel is closed.
 */
export const useInset = (): Diagram.Inset | undefined => {
  const { hidden, width } = Session.Schematic.useSelectLayers();
  const { sizes } = Theming.use();
  // Layers.css places the panel 1rem in from the left edge of the canvas.
  return hidden ? undefined : { left: sizes.base + width };
};

/**
 * Panel lists the layers of the schematic in an island over the top left of the canvas,
 * built like the Console's toolbars. Its button keeps one place, open or closed. Render
 * it as a child of the schematic.
 */
export const Panel = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const layers = Session.Schematic.useSelectLayers();
  const [closing, setClosing] = useState(false);
  const [searching, setSearching] = useState(false);
  const [term, setTerm] = useState("");
  const open = !layers.hidden;
  const shown = open && !closing;
  const setLayers = (next: Partial<Session.Schematic.LayersState>) =>
    dispatch(Session.Schematic.setLayers({ key, layers: { ...layers, ...next } }));
  const handleToggle = () => {
    if (open) setClosing(!closing);
    else setLayers({ hidden: false });
  };
  const handleAnimationEnd = (e: AnimationEvent) => {
    if (e.target !== e.currentTarget || e.animationName !== FOLD) return;
    setClosing(false);
    setLayers({ hidden: true });
  };
  const closeSearch = () => {
    setSearching(false);
    setTerm("");
  };
  const handleSearchKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Escape") return;
    e.stopPropagation();
    closeSearch();
  };
  const toggle = (
    <Button.Button
      variant={open ? "text" : "outlined"}
      size="small"
      textColor={9}
      className={CSS.BE("schematic-layers", "toggle")}
      aria-label={shown ? "Hide layers" : "Show layers"}
      aria-expanded={shown}
      tooltip={shown ? "Hide layers" : "Show layers"}
      tooltipLocation={location.BOTTOM_RIGHT}
      onClick={handleToggle}
    >
      <Icon.Layers />
    </Button.Button>
  );
  let header: ReactElement | null = null;
  if (open && searching)
    header = (
      <>
        <Input.Text
          size="small"
          level="p"
          variant="text"
          full="x"
          grow
          autoFocus
          value={term}
          placeholder="Search layers"
          onChange={setTerm}
          onKeyDown={handleSearchKeyDown}
          startContent={SEARCH_ICON}
        />
        <Toolbar.Actions>
          <Toolbar.Action onClick={closeSearch} tooltip="Close search">
            <Icon.Close />
          </Toolbar.Action>
        </Toolbar.Actions>
      </>
    );
  else if (open)
    header = (
      <Toolbar.Actions>
        <Toolbar.Action onClick={() => setSearching(true)} tooltip="Search layers">
          <Icon.Search />
        </Toolbar.Action>
      </Toolbar.Actions>
    );
  const island = {
    className: CSS.cls(
      CSS.B("schematic-layers"),
      open && CSS.BM("schematic-layers", "open"),
      closing && CSS.BM("schematic-layers", "closing"),
    ),
    onContextMenu: stopMenu,
    onDoubleClick: stopPropagation,
  };
  const content = (
    <Toolbar.Content {...(open ? null : island)} full={open}>
      <Toolbar.Header>
        <Flex.Box
          x
          align="center"
          gap={0.75}
          className={CSS.BE("schematic-layers", "title")}
        >
          {toggle}
          {open && !searching && <Toolbar.Title>Layers</Toolbar.Title>}
        </Flex.Box>
        {header}
      </Toolbar.Header>
      {open && (
        <Toolbar.Body>
          <Body term={term} />
        </Toolbar.Body>
      )}
    </Toolbar.Content>
  );
  if (!open) return content;
  return (
    <Resize.Single
      location="left"
      size={layers.width}
      sizeBounds={WIDTH_BOUNDS}
      onResizeEnd={(width) => setLayers({ width })}
      onAnimationEnd={handleAnimationEnd}
      {...island}
    >
      {content}
    </Resize.Single>
  );
};

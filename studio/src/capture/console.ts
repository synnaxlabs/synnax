// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Locator, Page } from "playwright";

import { type CaptureSession, CREDENTIALS } from "@/capture/rig";

/**
 * PROJECT names the project every capture works in. It is on screen in the panel bar,
 * the resources tree, and the project badge, so it reads as a real user's project.
 * Every capture gets its own empty core, so it needs no uniquifier.
 */
export const PROJECT = "Synnax";

/**
 * PARK is a point on the top bar with no control under it, where the cursor rests
 * clear of the shot. Over a plot, the cursor raises a crosshair.
 */
export const PARK = { x: 900, y: 24 };

/**
 * NAV_PARK is a point on the empty part of the main nav, where the cursor shows no
 * hover state.
 */
export const NAV_PARK = { x: 26, y: 600 };

/** SHOT_START is where the cursor rests as a shot starts, mid-window. */
const SHOT_START = { x: 800, y: 450 };

export interface StartShotOptions {
  /** at is where the cursor rests as the shot starts. */
  at?: { x: number; y: number };
  /** hold is how long, in ms, the shot opens on a still frame. */
  hold?: number;
}

/** startShot rests the cursor, starts recording, and holds on the first frame. */
export const startShot = async (
  session: CaptureSession,
  { at = SHOT_START, hold = 1500 }: StartShotOptions = {},
): Promise<void> => {
  await session.moveTo(at);
  session.startRecording();
  await session.hold(hold);
};

export interface StillWindowOptions {
  /** wall is how long, in ms, live content draws on wall time, which ticks outrun. */
  wall?: number;
  /** settle is how far, in ms, virtual time advances before the still. */
  settle?: number;
  /** regions are the elements whose boxes the still saves, keyed by region. */
  regions?: Record<string, Locator | Locator[]>;
}

/**
 * stillWindow parks the cursor at NAV_PARK, lets live content draw, and saves the
 * window as the still "window".
 */
export const stillWindow = async (
  session: CaptureSession,
  { wall = 1500, settle = 1200, regions }: StillWindowOptions = {},
): Promise<void> => {
  await session.moveTo(NAV_PARK);
  await session.settleWall(wall);
  await session.settle(settle);
  await session.still("window", regions);
};

/** MODAL selects an open modal dialog, such as a create form. */
export const MODAL = ".lyra-dialog__dialog.lyra--modal";

/**
 * logIn fills the Console login form, passes the projects screen (selecting or
 * creating `project`), and waits for the workspace shell. Runs before recording
 * starts, so it fills fields directly instead of typing.
 */
export const logIn = async (
  session: CaptureSession,
  project = PROJECT,
): Promise<void> => {
  const { page } = session;
  const { username, password } = CREDENTIALS;
  await session.waitFor(page.locator(".lyra-field__username input"));
  await page.locator(".lyra-field__username input").first().fill(username);
  await page.locator(".lyra-field__password input").first().fill(password);
  await page.getByRole("button", { name: "Log In" }).click();

  const palette = page.locator(".console-palette button");
  const newProject = page.getByText("Create project").first();
  for (let i = 0; i < 900; i++) {
    if (await palette.isVisible().catch(() => false)) break;
    if (await newProject.isVisible().catch(() => false)) break;
    await session.settle(1000 / 60);
  }
  if (!(await palette.isVisible().catch(() => false))) {
    // The splash's project list loads asynchronously after the create button renders,
    // so give the existing card time to appear before falling back.
    const existing = page
      .locator(".console-project-splash__items [data-menu-key]")
      .filter({ hasText: project })
      .first();
    for (let i = 0; i < 300; i++) {
      if (await existing.isVisible().catch(() => false)) break;
      await session.settle(1000 / 60);
    }
    if (await existing.isVisible().catch(() => false))
      await existing.click({ timeout: 5000 });
    else {
      await newProject.click({ timeout: 5000 });
      const nameInput = page.getByLabel("Name *", { exact: true }).first();
      await session.waitFor(nameInput, 300);
      await nameInput.fill(project);
      await session.settle(300);
      await page
        .getByRole("button", { name: "Create", exact: true })
        .click({ timeout: 5000 });
    }
  }
  await session.waitFor(palette, 900);
  await session.settle(1000);
};

/**
 * contextMenu right-clicks the target in the full frame, zooms on the target and its
 * menu together, and picks `option`. Call it with no zoom open. The zoom stays open
 * after the pick: the next zoom replaces it, and a pick that swaps the view ends it
 * with `session.endZoom()`. A string matches the option's exact text; an option with a
 * shortcut needs a RegExp.
 */
export const contextMenu = async (
  session: CaptureSession,
  target: Locator,
  option: string | RegExp,
): Promise<void> => {
  const { page } = session;
  await session.rightClick(target, { text: true, zoom: false });
  const menu = page.locator(".lyra-menu-context").first();
  await session.waitFor(menu);
  await session.zoom([target, menu]);
  await session.hold(500);
  await session.click(menu.getByText(option, { exact: true }).first(), { text: true });
};

/**
 * openToolbar opens a resource toolbar (e.g. "range", "task", "cluster") by clicking
 * its main-nav icon, as recorded input. No-op when already open.
 */
export const openToolbar = async (
  session: CaptureSession,
  resource: string,
): Promise<void> => {
  const { page } = session;
  const button = page
    .locator("button.console-main-nav__item")
    .filter({ has: page.locator(`svg.lyra-icon--${resource}`) })
    .first();
  if ((await button.getAttribute("class"))?.includes("selected") ?? false) return;
  await session.click(button);
  await session.waitFor(
    page.locator(".console-nav__drawer.lyra--visible:not(.lyra--location-bottom)"),
  );
};

/**
 * openSettings opens the Settings tab from the gear in the top bar and selects
 * `section` (e.g. "Users") in its section list, as recorded input.
 */
export const openSettings = async (
  session: CaptureSession,
  section: string,
): Promise<void> => {
  const { page } = session;
  await session.click(page.getByRole("button", { name: "Settings", exact: true }), {
    zoom: false,
  });
  const item = page.getByRole("menuitem", { name: section, exact: true }).first();
  await session.waitFor(item);
  await session.click(item, { text: true, zoom: false });
  await session.waitFor(page.getByRole("heading", { name: section, exact: true }));
};

/**
 * resizeToolbar sets the open left drawer's width by dragging its resize handle, then
 * returns the cursor to the drawer's main-nav icon. The width is per-rail state, so a
 * setup-time resize persists for every toolbar opened on that rail during recording.
 * Clamped by the active toolbar's min/max size.
 */
export const resizeToolbar = async (
  session: CaptureSession,
  width: number,
): Promise<void> => {
  const { page } = session;
  const drawer = page
    .locator(".console-nav__drawer.lyra--visible:not(.lyra--location-bottom)")
    .first();
  await session.waitFor(drawer);
  const handle = await drawer.locator(".lyra-resize__handle").first().boundingBox();
  const current = (await drawer.boundingBox())?.width;
  if (handle == null || current == null)
    throw new Error("drawer resize handle not found");
  const x = handle.x + handle.width / 2;
  const y = handle.y + handle.height / 2;
  await session.drag({ x, y }, { x: x + width - current, y }, { zoom: false });
  // Left on the handle, the cursor would paint its hover state into the shot.
  await session.moveTo(page.locator("button.console-main-nav__item.lyra--selected"));
  await session.settle(300);
};

/**
 * hideBottomToolbar closes the bottom visualization drawer, so a shot starts on
 * an unobstructed visualization. No-op when it is already closed.
 */
export const hideBottomToolbar = async (session: CaptureSession): Promise<void> => {
  const { page } = session;
  const drawer = page
    .locator(".console-nav__drawer.lyra--visible.lyra--location-bottom")
    .first();
  if (!(await drawer.isVisible().catch(() => false))) return;
  await session.click(page.locator(".console-main-nav__item").last(), { zoom: false });
  await session.waitForHidden(drawer);
};

/** closeToolbar closes the open side toolbar by clicking its selected nav icon. */
export const closeToolbar = async (session: CaptureSession): Promise<void> => {
  const selected = session.page
    .locator("button.console-main-nav__item.lyra--selected")
    .first();
  if (!(await selected.isVisible().catch(() => false))) return;
  await session.click(selected);
};

/**
 * clickToolbarCreate clicks the "+" create action in the open toolbar's header, as
 * recorded input. The create action is always the last header action.
 */
export const clickToolbarCreate = async (session: CaptureSession): Promise<void> => {
  const action = session.page
    .locator(".console-nav__drawer .console-toolbar__action")
    .last();
  await session.click(action);
};

/**
 * clearPanel closes every open mosaic tab, leaving the panel on its empty state. Run
 * before recording so a create shot starts from nothing.
 */
export const clearPanel = async (session: CaptureSession): Promise<void> => {
  const { page } = session;
  // Scoped to the mosaic: the window's panel bar renders tabs of its own.
  const tab = page.locator(".console-mosaic .lyra-tabs__tab").first();
  const menu = page.locator(".lyra-menu-context");
  while (await tab.isVisible().catch(() => false)) {
    // Panel tabs carry no close button; closing runs through the tab menu.
    await tab.click({ button: "right", timeout: 5000 });
    await session.waitFor(menu.first());
    // Prefix match: the item's text carries its shortcut indicator too.
    await menu
      .getByText(/^Close/)
      .first()
      .click({ timeout: 5000 });
    await session.settle(300);
  }
  await session.waitFor(page.getByText("No components open").first());
};

/**
 * clickPanelCreate clicks the "+" in the panel's tab bar, opening the "Create
 * component" selector, as recorded input.
 */
export const clickPanelCreate = async (session: CaptureSession): Promise<void> => {
  const { page } = session;
  // No zoom: the click swaps the panel to the selector, so the camera stays wide.
  await session.click(page.locator(".pluto-panel-mosaic__create").first(), {
    zoom: false,
  });
  await session.waitFor(page.locator(".console-layout-selector__frame").first());
};

/**
 * createComponent clicks a component button (e.g. "Line plot") in the "Create
 * component" selector tab, as recorded input.
 */
export const createComponent = async (
  session: CaptureSession,
  title: string,
): Promise<void> => {
  const { page } = session;
  const button = page
    .locator(".console-layout-selector__frame")
    .getByRole("button", { name: title })
    .first();
  await session.waitFor(button);
  await session.click(button, { zoom: false });
};

/**
 * clearPaletteInput empties the palette input when it retains the previous query; the
 * palette keeps its text across opens, so typing without clearing appends to the stale
 * query and searches for garbage.
 */
const clearPaletteInput = async (
  session: CaptureSession,
  input: Locator,
): Promise<void> => {
  if ((await input.inputValue().catch(() => "")) === "") return;
  await session.press("ControlOrMeta+a");
  await session.press("Delete");
};

/**
 * searchPalette opens the palette in search mode, types the query, and selects
 * the first matching result, as recorded input.
 */
export const searchPalette = async (
  session: CaptureSession,
  query: string,
  { typeSpeed = 1 }: CommandPaletteOptions = {},
): Promise<void> => {
  const dialog = await openPalette(session);
  session.setSpeed(typeSpeed);
  await session.type(query);
  session.setSpeed(1);
  await session.hold(PALETTE_READ_MS);
  await session.click(dialog.locator(".lyra-list__item").first(), { text: true });
};

/** Holds long enough for a viewer to read the palette. */
const PALETTE_READ_MS = 700;

/**
 * openPalette clicks the palette button, clears any stale query, and holds so the
 * viewer sees it open. Returns the palette's dialog.
 */
export const openPalette = async (session: CaptureSession): Promise<Locator> => {
  const { page } = session;
  // No zoom: the dialog spans most of the window, so any zoom deep enough to read as
  // one crops its edges.
  await session.click(page.locator(".console-palette button").first(), {
    zoom: false,
  });
  const input = page.locator(".console-palette__input input[role='textbox']");
  await session.waitFor(input);
  await clearPaletteInput(session, input);
  const dialog = page
    .locator(".lyra-dialog__dialog:has(.console-palette__input)")
    .first();
  await session.hold(PALETTE_READ_MS);
  return dialog;
};

/**
 * pickChannel fills the search of the open channel dropdown with `channel` and clicks
 * the match. It fills instead of typing, so it suits setup, not a recorded beat.
 */
export const pickChannel = async (
  session: CaptureSession,
  channel: string,
): Promise<void> => {
  const { page } = session;
  const search = page.locator("input[placeholder*='Search']").first();
  await session.waitFor(search);
  await search.fill(channel);
  const item = page
    .locator(".lyra-list__item:not(.lyra-tree__item)")
    .filter({ hasText: channel })
    .first();
  await session.waitFor(item);
  await session.click(item.getByText(channel, { exact: true }).first(), {
    text: true,
    zoom: false,
  });
};

/** clickButton clicks the button whose accessible name is exactly `label`. */
export const clickButton = async (
  session: CaptureSession,
  label: string,
): Promise<void> => {
  await session.click(
    session.page.getByRole("button", { name: label, exact: true }).first(),
  );
};

/** tab returns the mosaic tab with the given title. */
export const tab = (page: Page, name: string): Locator =>
  page
    .locator(".lyra-tabs__tab")
    .filter({ has: page.getByText(name, { exact: true }) })
    .first();

/**
 * treeItem returns a resource-tree item by its resource type prefix (e.g. "range:",
 * "user:", "channel:") and display name, for clicks, drags, and context menus.
 */
export const treeItem = (page: Page, prefix: string, name: string): Locator =>
  page.locator(`div[id^='${prefix}']`).filter({ hasText: name }).first();

export interface CommandPaletteOptions {
  /** Presentation speed while the query types; 1 is natural cadence. */
  typeSpeed?: number;
}

/**
 * commandPalette opens the palette and executes a command, as recorded input: the
 * palette click, query typing, and selection all land on the timeline. Typing plays at
 * `typeSpeed` and returns to natural speed before selection. The camera frames the
 * palette dialog while the query types.
 */
export const commandPalette = async (
  session: CaptureSession,
  command: string,
  { typeSpeed = 1 }: CommandPaletteOptions = {},
): Promise<void> => {
  const { page } = session;
  await openPalette(session);
  session.setSpeed(typeSpeed);
  await session.type(`>${command}`);
  session.setSpeed(1);
  await session.hold(PALETTE_READ_MS);
  // Click the exactly-matching command: fuzzy ranking can put a different command first
  // (e.g. "Create calculated channel" above "Create channel"), so Enter on the top
  // result is not safe.
  const item = page
    .locator(".lyra-list__item")
    .filter({ has: page.getByText(command, { exact: true }) })
    .first();
  await session.waitFor(item);
  await session.click(item.getByText(command, { exact: true }).first(), {
    text: true,
  });
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Locator } from "playwright";

import { capture } from "@/index";

import { AREA_ZOOM, choose, fieldItem, setText } from "./task";

/** The selector of the entries, targets, or endpoints of a task and their details. */
export const PANES = ".console-panes";

/** details returns the details of the selected entry, target, or field. */
export const details = (form: Locator): Locator =>
  form.locator(".console-panes__details").first();

/** add clicks the button below the entries or targets, such as "Add entry". */
export const add = async (
  session: capture.CaptureSession,
  form: Locator,
  label: string,
): Promise<void> => {
  await session.click(form.getByRole("button", { name: label, exact: true }).first(), {
    text: true,
  });
  await session.waitFor(form.getByRole("treeitem").first());
  await session.hold(800);
};

/** selectMessage selects the first entry or target, which shows its message. */
export const selectMessage = async (
  session: capture.CaptureSession,
  form: Locator,
): Promise<void> => {
  await session.click(form.getByRole("treeitem").first(), { text: true });
  await session.waitFor(details(form).getByRole("button", { name: "Add field" }));
  await session.hold(600);
};

/** selectField selects the field with the given name, which shows its channel. */
export const selectField = async (
  session: capture.CaptureSession,
  form: Locator,
  name: string,
): Promise<void> => {
  const text = form.page().getByText(name, { exact: true });
  await session.click(form.getByRole("treeitem").filter({ has: text }).first(), {
    text: true,
  });
  await session.waitFor(details(form).getByText(name, { exact: true }).first());
  await session.hold(1000);
};

/** newMessage selects a new message of the given format in Message format. */
export const newMessage = async (
  session: capture.CaptureSession,
  form: Locator,
  format: "JSON" | "text" | "binary",
): Promise<void> => {
  await choose(session, details(form), "Message format", `Create ${format} message`);
  await session.hold(600);
};

/** setPrefix sets the prefix of the selected text message. */
export const setPrefix = async (
  session: capture.CaptureSession,
  form: Locator,
  prefix: string,
): Promise<void> => await setText(session, details(form), "Prefix", prefix);

/**
 * addField clicks "Add field" on the selected message, names the new field, and leaves
 * it selected. `set` then sets the rest of the field in its details.
 */
export const addField = async (
  session: capture.CaptureSession,
  form: Locator,
  name: string,
  set?: FieldSet,
): Promise<void> => {
  const pane = details(form);
  await session.click(pane.getByRole("button", { name: "Add field", exact: true }), {
    text: true,
  });
  await session.waitFor(fieldItem(pane, "Name"));
  await session.hold(600);
  await setText(session, pane, "Name", name);
  await set?.(session, pane);
  await session.hold(600);
};

/**
 * setFraming opens the ICD of the selected entry or target in the ICD editor, sets its
 * framing, and goes back to the task. A delimiter is in the escapes of the editor, such
 * as `\r\n`.
 */
export const setFraming = async (
  session: capture.CaptureSession,
  form: Locator,
  { task, type, delimiter }: { task: string; type: string; delimiter?: string },
): Promise<void> => {
  const { page } = session;
  session.endZoom();
  await session.click(details(form).getByRole("button", { name: "Open in editor" }), {
    zoom: false,
  });
  const framing = page.locator(".console-icd-editor__framing").first();
  await session.waitFor(framing);
  await session.hold(1000);
  await capture.zoomCenter(session, framing, AREA_ZOOM);
  await session.hold(400);
  await choose(session, framing, "Type", type);
  if (delimiter != null) await setText(session, framing, "Delimiter", delimiter);
  await session.hold(1000);
  session.endZoom();
  await session.click(capture.tab(page, task), { text: true, zoom: false });
  await session.waitFor(form);
  await session.hold(800);
  await capture.zoomCenter(session, form.locator(PANES).first(), AREA_ZOOM);
  await session.hold(400);
};

/** FieldSet sets a field in its details, after addField names it. */
export type FieldSet = (
  session: capture.CaptureSession,
  pane: Locator,
) => Promise<void>;

/** readByTag returns a FieldSet that reads a text field by the tag before its value. */
export const readByTag =
  (tag: string): FieldSet =>
  async (session, pane) => {
    await session.click(fieldItem(pane, "Read by").getByText("Tag", { exact: true }), {
      text: true,
    });
    await session.waitFor(fieldItem(pane, "Tag"));
    await session.hold(400);
    await setText(session, pane, "Tag", tag);
  };

/**
 * floatBits returns a FieldSet that reads a binary field as a 32-bit float from
 * `start`, on a float32 channel.
 */
export const floatBits =
  (start: number): FieldSet =>
  async (session, pane) => {
    if (start !== 0) await setText(session, pane, "Start bit", String(start));
    await setText(session, pane, "Bit length", "32");
    await choose(session, pane, "Type", "Float");
    await choose(session, pane, "Data type", "float32");
  };

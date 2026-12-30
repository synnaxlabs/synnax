// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { TimeStamp } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect } from "vitest";

/**
 * Creates a client that holds an old list of the channels that match the filter, as
 * when a dialog closed some time ago. Later channels and folders are not in it.
 */
export const createTestClientWithOldList = async (
  where: channel.Where,
): Promise<Synnax> => {
  const client = createTestClient();
  // Nothing subscribes to these lists, so no change reaches them.
  await Promise.all([
    client.channels.watch({ where: { builtin: { eq: false }, ...where } }).retrieve(),
    client.groups.watch({ where: { scope: { eq: "channel" } } }).retrieve(),
  ]);
  return client;
};

/** @returns the open download dialog. */
export const findDownloadDialog = async (): Promise<HTMLElement> => {
  const label = await screen.findByText("Downsample factor");
  const dialog = label.closest("dialog");
  if (dialog == null) throw new Error("the downsample factor is not in a dialog");
  return dialog;
};

/**
 * @returns the buttons that leave a time out of the download, one for each time when
 * the dialog has several.
 */
export const listedTimes = (): HTMLElement[] =>
  screen.queryAllByRole("button", { name: /^Leave out / });

/** Picks a kind of time, such as "All time", in a dialog of saved data. */
export const chooseTime = async (kind: string): Promise<void> => {
  fireEvent.click(await screen.findByText(kind));
};

/**
 * Types a time, or text such as "3s", into a time field, such as the one that says "Set
 * a start time".
 */
export const typeTime = async (
  trigger: HTMLElement,
  time: TimeStamp | string,
): Promise<void> => {
  const value = typeof time === "string" ? time : time.toPreciseString("local");
  fireEvent.click(trigger);
  const field = await waitFor(() => {
    const { activeElement } = document;
    if (!(activeElement instanceof HTMLInputElement)) throw new Error("no time field");
    return activeElement;
  });
  fireEvent.change(field, { target: { value } });
  fireEvent.keyDown(field, { key: "Enter", code: "Enter" });
};

/** A place for a pointer event. */
export interface PointerAt {
  clientX: number;
  clientY: number;
  pointerId: number;
  button: number;
  shiftKey?: boolean;
}

/** The timeline of saved data in a dialog. */
export interface Surface {
  surface: HTMLElement;
  /** @returns a pointer over the bars, at the part of the width from the left. */
  at: (part: number) => PointerAt;
}

export const findSurface = async (): Promise<Surface> => {
  await screen.findByText(/^Saved data per/);
  const surface = screen.getByRole("group", { name: "Saved data over time" });
  // A zoom moves the times under the pointer until it ends.
  await waitFor(() => expect(surface.getAttribute("aria-busy")).toBe("false"));
  const { left, top, width, height } = surface.getBoundingClientRect();
  return {
    surface,
    at: (part) => ({
      clientX: left + width * part,
      clientY: top + height / 2,
      pointerId: 1,
      button: 0,
    }),
  };
};

export const drag = ({ surface, at }: Surface, from: number, to: number): void => {
  fireEvent.pointerDown(surface, at(from));
  fireEvent.pointerMove(surface, at((from + to) / 2));
  fireEvent.pointerMove(surface, at(to));
  fireEvent.pointerUp(surface, at(to));
};

export const click = (surface: HTMLElement, at: PointerAt): void => {
  fireEvent.pointerDown(surface, at);
  fireEvent.pointerUp(surface, at);
};

/** Clicks the name of a range on the timeline. */
export const clickRange = async (
  { surface, at }: Surface,
  name: string,
  keys: Pick<PointerAt, "shiftKey"> = {},
): Promise<void> => {
  const label = await within(surface).findByText(name);
  const { left, top, width, height } = label.getBoundingClientRect();
  const middle = { clientX: left + width / 2, clientY: top + height / 2 };
  click(surface, { ...at(0), ...middle, ...keys });
};

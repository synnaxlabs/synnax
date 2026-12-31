// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Feedback } from "@/components/feedback";

describe("feedback", () => {
  let fetch: ReturnType<typeof vi.fn>;
  let unmount: (() => void) | null = null;

  const open = (): HTMLButtonElement => {
    ({ unmount } = render(<Feedback.Button />));
    fireEvent.click(screen.getByText("Stuck? Let us know!"));
    return screen.getByText("Send").closest("button") as HTMLButtonElement;
  };

  const fill = (name: string, email: string, description: string): void => {
    fireEvent.change(screen.getByPlaceholderText("Gaal Dornik"), {
      target: { value: name },
    });
    fireEvent.change(screen.getByPlaceholderText("gaal@streeling.edu"), {
      target: { value: email },
    });
    fireEvent.change(screen.getByPlaceholderText("What can we improve?"), {
      target: { value: description },
    });
  };

  beforeEach(() => {
    fetch = vi.fn(async () => ({ ok: true }));
    vi.stubGlobal("fetch", fetch);
  });

  afterEach(() => {
    act(() => unmount?.());
    unmount = null;
    document.body.replaceChildren();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  const disabled = (send: HTMLButtonElement): boolean =>
    send.getAttribute("aria-disabled") === "true";

  it("names its dialog", () => {
    open();
    expect(screen.getByRole("dialog", { name: "Feedback" })).toBeDefined();
  });

  it("names its message field and its close button", () => {
    open();
    expect(screen.getByRole("textbox", { name: "Feedback" })).toBeDefined();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("disables send until every field is filled", () => {
    const send = open();
    expect(disabled(send)).toBe(true);
    fill("Gaal", "gaal@streeling.edu", "   ");
    expect(disabled(send)).toBe(true);
    fireEvent.click(send);
    expect(fetch).not.toHaveBeenCalled();
    fill("Gaal", "gaal@streeling.edu", "Rename undone on deploy");
    expect(disabled(send)).toBe(false);
  });

  it("rejects an invalid email without posting", () => {
    const send = open();
    fill("Gaal", "not-an-email", "Rename undone on deploy");
    fireEvent.click(send);
    expect(screen.getByText("Enter a valid email")).toBeDefined();
    expect(fetch).not.toHaveBeenCalled();
  });

  it("posts name, email, and description", async () => {
    const send = open();
    fill("Gaal", "gaal@streeling.edu", "Rename undone on deploy");
    fireEvent.click(send);
    await waitFor(() => expect(fetch).toHaveBeenCalledOnce());
    const body = fetch.mock.calls[0][1].body as FormData;
    expect(body.get("name")).toBe("Gaal");
    expect(body.get("email")).toBe("gaal@streeling.edu");
    expect(body.get("description")).toBe("Rename undone on deploy");
  });

  it("tells the reader and stops loading when the network fails", async () => {
    fetch.mockRejectedValue(new TypeError("Failed to fetch"));
    const alert = vi.fn();
    vi.stubGlobal("alert", alert);
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const send = open();
    fill("Gaal", "gaal@streeling.edu", "Rename undone on deploy");
    fireEvent.click(send);
    await waitFor(() => expect(alert).toHaveBeenCalledOnce());
    await waitFor(() => expect(disabled(send)).toBe(false));
    error.mockRestore();
  });

  describe("after a successful send", () => {
    beforeEach(() => {
      // Vitest's browser runner needs real timers of its own, so fake only the form's.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    });

    const send = async (): Promise<void> => {
      const button = open();
      fill("Gaal", "gaal@streeling.edu", "Rename undone on deploy");
      await act(async () => fireEvent.click(button));
    };

    it("closes after 300 ms", async () => {
      await send();
      act(() => {
        vi.advanceTimersByTime(299);
      });
      expect(screen.queryByPlaceholderText("Gaal Dornik")).not.toBeNull();
      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(screen.queryByPlaceholderText("Gaal Dornik")).toBeNull();
    });

    it("cancels the close when it unmounts", async () => {
      await send();
      act(() => unmount?.());
      unmount = null;
      expect(vi.getTimerCount()).toBe(0);
    });
  });
});

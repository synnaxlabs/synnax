// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, type RenderResult } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { TestProvider } from "@/schematic/control/testutil";
import { renderNode } from "@/schematic/node/fieldtest";
import { Button } from "@/schematic/node/general/button";
import { Tooltip } from "@/schematic/tooltip";
import { createControl, SELF } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";

const COMMAND: channel.Key = 7;

interface RenderOptions {
  editable?: boolean;
  /** holder is who has control of the command channel. */
  holder?: string;
}

const TooltipProbe = (): ReactElement => (
  <span>{Tooltip.useIsHidden() ? "Tooltip hidden" : "Tooltip shown"}</span>
);

const renderButton = async (
  config: Partial<schematic.ButtonNodeConfig>,
  { editable = false, holder = SELF }: RenderOptions = {},
) => {
  const { factory, sinks } = TelemTest.createChannels();
  const control = createControl();
  const Synnax = createSynnaxWrapper({
    client: null,
    additionalRegistry: { ...button.REGISTRY, ...control.registry },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Synnax>
      <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
        <Shortcut.Provider>
          <TestProvider editable={editable}>
            <Tooltip.Provider>
              <div style={{ padding: 200 }}>{children}</div>
              <TooltipProbe />
            </Tooltip.Provider>
            <span>Elsewhere</span>
          </TestProvider>
        </Shortcut.Provider>
      </Theming.Provider>
    </Synnax>
  );
  const nodeOf = (c: Partial<schematic.ButtonNodeConfig>): ReactElement => (
    <Button.spec.Node
      nodeKey="n1"
      name="Start"
      selected={false}
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.buttonNodeConfigZ.parse({
        variant: "button",
        commandChannel: COMMAND,
        ...c,
      })}
    />
  );
  const result: RenderResult = renderNode(Wrapper, nodeOf(config));
  await control.hold({ channel: COMMAND, key: holder });
  const sent = (): number[] => sinks.get(COMMAND)?.values ?? [];
  const press = async (name: string): Promise<void> =>
    await act(async () => await userEvent.click(result.getByRole("button", { name })));
  const dialog = (): HTMLElement | null => result.queryByRole("dialog");
  // The dialog places itself in a later render, which act would hold back while a press
  // in it waits for that place.
  const expectAsked = async (): Promise<void> =>
    await expect.poll(() => dialog()?.classList.contains("lyra--visible")).toBe(true);
  return { ...result, sent, press, dialog, expectAsked };
};

describe("Button.Symbol confirm", () => {
  it("should write on a click with no confirm when the option is off", async () => {
    const { sent, press, dialog } = await renderButton({});
    await press("Start");
    expect(dialog()).toBeNull();
    await expect.poll(sent).toEqual([1]);
  });

  it.each<[schematic.ButtonNodeConfig["mode"], number[]]>([
    ["fire", [1]],
    ["pulse", [1, 0]],
  ])("should write in %s mode only after the confirm", async (mode, values) => {
    const { sent, press, dialog, expectAsked } = await renderButton({
      mode,
      confirmRequired: true,
    });
    await press("Start");
    await expectAsked();
    expect(dialog()?.getAttribute("aria-label")).toBe('Send "Start"?');
    expect(sent()).toEqual([]);
    await press("Send");
    await expect.poll(sent).toEqual(values);
    expect(dialog()).toBeNull();
  });

  it("should write on press and release in momentary mode, with no confirm", async () => {
    const { sent, press, dialog } = await renderButton({
      mode: "momentary",
      confirmRequired: true,
    });
    await press("Start");
    expect(dialog()).toBeNull();
    await expect.poll(sent).toEqual([1, 0]);
  });

  describe.each(["fire", "pulse"] as const)("in %s mode", (mode) => {
    it.each<[string, (s: RenderResult) => Promise<void>]>([
      ["Cancel", (s) => userEvent.click(s.getByRole("button", { name: "Cancel" }))],
      ["Escape", () => userEvent.keyboard("{Escape}")],
      ["a click away", (s) => userEvent.click(s.getByText("Elsewhere"))],
    ])("should write nothing after %s", async (_, dismiss) => {
      const s = await renderButton({ mode, confirmRequired: true });
      await s.press("Start");
      await s.expectAsked();
      await act(async () => await dismiss(s));
      await expect.poll(s.dialog).toBeNull();
      // The next command is the first one to arrive, so the dismissed one never went.
      await s.press("Start");
      await s.expectAsked();
      await s.press("Send");
      await expect.poll(s.sent).toEqual(mode === "fire" ? [1] : [1, 0]);
    });
  });

  it("should write nothing on a double click or a repeated Enter", async () => {
    const { sent, expectAsked, getByRole } = await renderButton({
      confirmRequired: true,
    });
    await act(
      async () => await userEvent.dblClick(getByRole("button", { name: "Start" })),
    );
    await expectAsked();
    await act(async () => await userEvent.keyboard("{Enter}{Enter}"));
    await expectAsked();
    expect(sent()).toEqual([]);
  });

  it("should hide the tooltip of the symbol while the confirm is open", async () => {
    const { press, expectAsked, getByText } = await renderButton({
      confirmRequired: true,
    });
    expect(getByText("Tooltip shown")).toBeDefined();
    await press("Start");
    await expectAsked();
    expect(getByText("Tooltip hidden")).toBeDefined();
    await press("Cancel");
    expect(getByText("Tooltip shown")).toBeDefined();
  });

  it("should send once on a double click on Send", async () => {
    const { sent, press, expectAsked, getByRole } = await renderButton({
      confirmRequired: true,
    });
    await press("Start");
    await expectAsked();
    await act(
      async () => await userEvent.dblClick(getByRole("button", { name: "Send" })),
    );
    // The next command arrives second, so the double click sent only one.
    await press("Start");
    await expectAsked();
    await press("Send");
    await expect.poll(sent).toEqual([1, 1]);
  });

  it("should open no search when a person types in the confirm", async () => {
    const { press, dialog, expectAsked } = await renderButton({
      confirmRequired: true,
    });
    await press("Start");
    await expectAsked();
    const text = dialog()?.textContent;
    await act(async () => await userEvent.keyboard("st"));
    expect(dialog()?.textContent).toBe(text);
    expect(dialog()?.querySelector("input")).toBeNull();
  });

  it.each<[string, (s: RenderResult) => Promise<void>]>([
    ["Send", (s) => userEvent.click(s.getByRole("button", { name: "Send" }))],
    ["Cancel", (s) => userEvent.click(s.getByRole("button", { name: "Cancel" }))],
    ["Escape", () => userEvent.keyboard("{Escape}")],
  ])("should give the focus back to the button after %s", async (_, close) => {
    const s = await renderButton({ confirmRequired: true });
    await s.press("Start");
    await s.expectAsked();
    expect(document.activeElement).toBe(s.dialog());
    await act(async () => await close(s));
    await expect.poll(s.dialog).toBeNull();
    expect(document.activeElement).toBe(s.getByRole("button", { name: "Start" }));
  });

  it("should ask only after the hold when the button has a delay", async () => {
    const { sent, press, dialog, expectAsked, getByRole } = await renderButton({
      confirmRequired: true,
      onClickDelay: TimeSpan.milliseconds(200).nanoseconds,
    });
    const el = getByRole("button", { name: "Start" });
    await act(async () => void fireEvent.click(el));
    expect(dialog()).toBeNull();
    const hold = async (): Promise<void> => {
      await act(async () => await userEvent.click(el, { delay: 400 }));
      // The timer of the hold opens the dialog as this act ends, and the browser places
      // it in the next frame.
      await act(async () => await new Promise((r) => requestAnimationFrame(() => r())));
      await expectAsked();
    };
    await hold();
    expect(sent()).toEqual([]);
    await press("Send");
    // The next command arrives second, so the first hold sent only one.
    await hold();
    await press("Send");
    await expect.poll(sent).toEqual([1, 1]);
  });

  it("should not ask while another has control", async () => {
    const { sent, press, dialog } = await renderButton(
      { confirmRequired: true },
      { holder: "purge" },
    );
    await press("Start");
    expect(dialog()).toBeNull();
    expect(sent()).toEqual([]);
  });

  it("should not ask while a person edits the schematic", async () => {
    const { sent, press, dialog } = await renderButton(
      { confirmRequired: true },
      { editable: true },
    );
    await press("Start");
    expect(dialog()).toBeNull();
    expect(sent()).toEqual([]);
  });
});

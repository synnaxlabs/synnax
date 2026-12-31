// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, framer } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { color } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render as baseRender,
  type RenderResult,
  within,
} from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Control } from "@/schematic/control";
import { TestProvider } from "@/schematic/control/testutil";
import { Lens } from "@/schematic/lens";
import { Control as BaseControl } from "@/telem/control";
import {
  click,
  createControl,
  type Held,
  SELF,
  type TestControl,
} from "@/telem/control/parts/testutil";
import { createAsyncSynnaxWrapper, render } from "@/testutil";
import { Problem } from "@/vis/problem";

const PURGE: Omit<Held, "channel"> = { key: "purge", name: "Purge sequence" };

interface PartProps {
  part: string;
  channel: number;
  name?: string;
  lost?: boolean;
  /** rename is the name that a click on Rename gives the part. */
  rename?: string;
}

const Part = ({
  part,
  channel,
  name = part.toUpperCase(),
  lost,
  rename,
}: PartProps): ReactElement => {
  const [renamed, setRenamed] = useState(false);
  BaseControl.Parts.usePart(part, renamed ? (rename ?? name) : name, [channel]);
  Lens.useReport(part, { control: true, lost });
  return (
    <div data-testid={part} data-faded={Lens.useFaded(part)}>
      <Control.Icon
        part={part}
        side="bottom"
        floating
        movable={false}
        concealed={false}
      />
      {rename != null && <button onClick={() => setRenamed(true)}>Rename</button>}
    </div>
  );
};

const UNFED = new Set(["xv1"]);

/** Stands in for a line of the list of problems, which touches the first part. */
const ProblemLine = (): ReactElement => {
  const [pointed, setPointed] = useState(false);
  Problem.useFocus(pointed ? UNFED : null);
  return (
    <div
      data-testid="problem"
      onPointerEnter={() => setPointed(true)}
      onPointerLeave={() => setPointed(false)}
    />
  );
};

describe("schematic/control/Legend", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });

  interface Mounted extends RenderResult {
    lines: () => HTMLElement[];
    /** texts returns what each line reads, such as "You 1". */
    texts: () => string[];
    iconOf: (line: number) => HTMLElement;
  }

  const mount = (
    props: Partial<Control.LegendProps> = {},
    disabled?: boolean,
    third: Partial<PartProps> = {},
    draw: (ui: ReactElement) => RenderResult = (ui) =>
      render(ui, { registry: control.registry, synnax: { props: null } }),
  ): Mounted => {
    const result = draw(
      <Menu.Menu>
        <TestProvider disabled={disabled}>
          <Problem.Provider visible editable={false}>
            <Lens.Provider lens="all">
              <Lens.Focus />
              <Part part="xv1" channel={1} />
              <Part part="xv2" channel={2} />
              <Part part="xv3" channel={3} {...third} />
            </Lens.Provider>
            <ProblemLine />
          </Problem.Provider>
          <Control.Legend {...props} />
        </TestProvider>
      </Menu.Menu>,
    );
    const lines = (): HTMLElement[] => [
      ...result.container.querySelectorAll<HTMLElement>(".pluto-control-legend__entry"),
    ];
    return {
      ...result,
      lines,
      texts: () => lines().map((l) => l.innerText.replace(/\s+/g, " ").trim()),
      iconOf: (line) => {
        const icon = lines()[line].querySelector<HTMLElement>(".pluto-holder-button");
        if (icon == null) throw new Error("no icon in the legend line");
        return icon;
      },
    };
  };

  it("should show nothing while nobody has control", () => {
    const { container } = mount();
    expect(container.querySelector(".pluto-control-legend")).toBeNull();
  });

  it("should list this schematic first, and absolute control apart", async () => {
    const { texts } = mount();
    await control.hold(
      { ...PURGE, channel: 1 },
      { ...PURGE, channel: 2, authority: 255 },
      { channel: 3, key: SELF },
    );
    expect(texts()).toEqual(["You 1", "Purge sequence 1", "Purge sequence Absolute 1"]);
  });

  it("should take every part of a line", async () => {
    const { iconOf } = mount();
    await control.hold({ ...PURGE, channel: 1 }, { ...PURGE, channel: 3 });
    expect(iconOf(0).getAttribute("aria-label")).toEqual(
      "Purge sequence has control of 2. Click to take all 2.",
    );
    await click(iconOf(0));
    expect(control.takes).toEqual([{ channels: [1, 3], absolute: false }]);
  });

  it("should return every part of the line of this schematic", async () => {
    const { iconOf } = mount();
    await control.hold({ channel: 1, key: SELF }, { channel: 2, key: SELF });
    await click(iconOf(0));
    expect(control.returns).toEqual([[1, 2]]);
  });

  it.each<[number, string]>([
    [255, "Purge sequence has absolute control of XV1. It can\u2019t be taken."],
    [254, "Purge sequence has control of XV1. Only absolute control can take it."],
  ])("should not take from another at %d", async (authority, text) => {
    const { iconOf } = mount();
    await control.hold({ ...PURGE, channel: 1, authority });
    expect(iconOf(0).getAttribute("aria-label")).toEqual(text);
    await click(iconOf(0));
    expect(control.takes).toEqual([]);
  });

  it("should offer no action to a person who cannot take control", async () => {
    const { iconOf } = mount({}, true);
    await control.hold({ ...PURGE, channel: 1 });
    expect(iconOf(0).getAttribute("aria-label")).toEqual(
      "Purge sequence has control of XV1.",
    );
    await click(iconOf(0));
    expect(control.takes).toEqual([]);
  });

  it("should offer no take of a line whose symbols the person may not command", async () => {
    const as = await createTestClientWithPolicy(createTestClient(), [
      {
        name: "read",
        objects: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
        actions: ["retrieve"],
      },
      { name: "command", objects: [framer.resourceID("1")], actions: ["create"] },
    ]);
    const wrapper = await createAsyncSynnaxWrapper({
      client: as,
      additionalRegistry: control.registry,
    });
    const draw = (ui: ReactElement) => baseRender(ui, { wrapper });
    const { iconOf } = mount({}, false, {}, draw);
    await control.need(1, 2);
    await control.hold(
      { ...PURGE, channel: 1 },
      { key: "vent", name: "Vent sequence", channel: 2 },
    );
    await expect
      .poll(() => iconOf(1).getAttribute("aria-label"))
      .toEqual("Vent sequence has control of XV2.");
    await click(iconOf(1));
    expect(control.takes).toEqual([]);
    await click(iconOf(0));
    expect(control.takes).toEqual([{ channels: [1], absolute: false }]);
  });

  it("should fade every part but those of the line under the pointer", async () => {
    const { lines, getByTestId } = mount();
    await control.hold({ ...PURGE, channel: 1 }, { channel: 2, key: SELF });
    const faded = (): boolean[] =>
      ["xv1", "xv2", "xv3"].map((k) => getByTestId(k).dataset.faded === "true");
    fireEvent.pointerEnter(lines()[1]);
    expect(faded()).toEqual([false, true, true]);
    fireEvent.pointerLeave(lines()[1]);
    expect(faded()).toEqual([false, false, false]);
  });

  it("should not fade a part that lost its data", async () => {
    const { lines, getByTestId } = mount({}, false, { lost: true });
    await control.hold({ ...PURGE, channel: 1 });
    fireEvent.pointerEnter(lines()[0]);
    expect(getByTestId("xv2").dataset.faded).toEqual("true");
    expect(getByTestId("xv3").dataset.faded).toEqual("false");
  });

  it("should fade the rest for a line of the problems and one of its own in turn", async () => {
    const { lines, getByTestId } = mount({}, false, { lost: true });
    await control.hold({ ...PURGE, channel: 2 });
    const faded = (): string[] =>
      ["xv1", "xv2", "xv3"].filter((id) => getByTestId(id).dataset.faded === "true");
    const problem = getByTestId("problem");
    for (let i = 0; i < 2; i++) {
      fireEvent.pointerEnter(problem);
      // The other lost parts fade too, as the line is about one cause.
      expect(faded()).toEqual(["xv2", "xv3"]);
      fireEvent.pointerLeave(problem);
      expect(faded()).toEqual([]);
      fireEvent.pointerEnter(lines()[0]);
      expect(faded()).toEqual(["xv1"]);
      fireEvent.pointerLeave(lines()[0]);
      expect(faded()).toEqual([]);
    }
  });

  it("should name no symbol in the line of one with no name", async () => {
    const { iconOf } = mount({}, false, { name: "" });
    await control.hold({ ...PURGE, channel: 3 });
    expect(iconOf(0).getAttribute("aria-label")).toEqual(
      "Purge sequence has control. Click to take it.",
    );
  });

  it("should follow the name of a symbol", async () => {
    const { iconOf, getByText } = mount({}, false, { rename: "XV-30" });
    await control.hold({ ...PURGE, channel: 3 });
    expect(iconOf(0).getAttribute("aria-label")).toContain("control of XV3.");
    await click(getByText("Rename"));
    expect(iconOf(0).getAttribute("aria-label")).toContain("control of XV-30.");
  });

  it("should mark the line of the icon under the pointer", async () => {
    const { lines, getByTestId } = mount();
    await control.hold({ ...PURGE, channel: 1 }, { channel: 2, key: SELF });
    const icon = getByTestId("xv1").querySelector(".pluto-control-icon");
    if (icon == null) throw new Error("no icon");
    const marked = (): boolean[] =>
      lines().map((l) => l.classList.contains("pluto-control-legend__entry--pointed"));
    fireEvent.pointerEnter(icon);
    expect(marked()).toEqual([false, true]);
    fireEvent.pointerLeave(icon);
    expect(marked()).toEqual([false, false]);
  });

  it("should end the focus of a line that goes away under the pointer", async () => {
    const { lines, getByTestId } = mount();
    await control.hold({ ...PURGE, channel: 1 });
    fireEvent.pointerEnter(lines()[0]);
    expect(getByTestId("xv2").dataset.faded).toEqual("true");
    await control.hold();
    expect(getByTestId("xv2").dataset.faded).toEqual("false");
  });

  it("should change the color of a holder and keep the others", async () => {
    const onColorsChange = vi.fn();
    const colors = { other: color.construct("#010203") };
    const { lines, findByRole } = mount({ colors, onColorsChange });
    await control.hold({ ...PURGE, channel: 1 });
    const name = lines()[0].querySelector<HTMLElement>(".pluto-control-legend__name");
    await click(name);
    const picker = await findByRole("dialog", { name: "Color picker" });
    const hex = await within(picker).findByRole("textbox", { name: /hex/i });
    await act(async () => {
      fireEvent.change(hex, { target: { value: "00FF00" } });
      fireEvent.blur(hex);
    });
    expect(onColorsChange).toHaveBeenLastCalledWith({
      ...colors,
      purge: color.construct("#00FF00"),
    });
  });
});

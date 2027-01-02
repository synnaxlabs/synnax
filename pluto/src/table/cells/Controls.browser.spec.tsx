// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import { type channel, DataType, type Synnax, table } from "@synnaxlabs/client";
import { createTestClient, SyntheticCore } from "@synnaxlabs/client/testutil";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import {
  createRenderCounter,
  preloadMath,
  settleMath,
} from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import {
  box,
  color,
  id,
  Rate,
  scale,
  scheduler,
  text,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import type { aether } from "@/aether/aether";
import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Cell } from "@/table/cells";
import { TestCell } from "@/table/cells/testutil";
import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import {
  click,
  createControl,
  type Held,
  SELF,
  TestProvider,
} from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const COMMAND = 11;
const STATE = 12;
const OTHER = 13;

const LAYOUT = {
  region: box.construct(xy.ZERO, 260, 36),
  canvases: ["upper2d" as const],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

const client = createTestClient();

const createChannels = async (count: number, unit = ""): Promise<channel.Key[]> => {
  const channels = Array.from({ length: count }, () => ({
    name: id.create(),
    dataType: DataType.FLOAT32,
    virtual: true,
    unit,
  }));
  return (await client.channels.create(channels)).map(({ key }) => key);
};

const SEQUENCE: Held = { channel: COMMAND, key: "sequence", name: "Heater sequence" };

type Control = Extract<
  table.CellConfig,
  { variant: "button" | "switch" | "setpoint" | "select" }
>;

interface Options {
  /** values holds what each channel reads. */
  values?: Record<number, number>;
  held?: Held[];
  width?: number;
  height?: number;
  editable?: boolean;
  fill?: color.Color;
  borderRadius?: number;
  client?: Synnax | null;
  /** factory serves the samples in place of values. */
  factory?: telem.Factory;
}

const setup = async (
  config: Partial<Control> & Pick<Control, "variant">,
  {
    values,
    held = [],
    width = 260,
    height = 36,
    editable = false,
    fill,
    borderRadius,
    client = null,
    factory,
  }: Options = {},
) => {
  const onClick = vi.fn();
  let copied: string | null | undefined;
  const publish: Cell.PublishText = (_, text) => {
    copied = text;
    return () => (copied = undefined);
  };
  const control = createControl();
  const { factory: channels, sources, sinks } = TelemTest.createChannels(values);
  const { Counted, counts, reset } = createRenderCounter();
  let number: () => string | undefined = () => undefined;
  let checked: () => boolean = () => false;
  let commandUnits: string | undefined;
  // Reads the number that a cell draws on the canvas.
  class NumberProbe extends readout.Numeric {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      number = () => this.layout(LAYOUT)?.text;
      checked = () => this.layout(LAYOUT)?.check != null;
    }
    override afterDelete(): void {
      super.afterDelete();
      number = () => undefined;
    }
  }
  class SetpointProbe extends setpoint.Setpoint {
    override afterUpdate(ctx: aether.Context): void {
      super.afterUpdate(ctx);
      commandUnits = this.state.sink.props.units;
    }
  }
  const Wrapper = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      [readout.Numeric.TYPE]: NumberProbe,
      [setpoint.Setpoint.TYPE]: SetpointProbe,
      ...button.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...control.registry,
    },
    telemFactories: [factory ?? channels],
    renderContext: canvasTest.record(),
  });
  const element = (config: Partial<Control> & Pick<Control, "variant">) => (
    <Wrapper>
      <TestProvider>
        <div className="pluto-table-frame">
          <table className="pluto-table" onClick={onClick}>
            <tbody>
              <tr className="pluto-table__row">
                <Cell.ShownText value={publish}>
                  <Counted id="c1">
                    <TestCell
                      config={{ commandChannel: COMMAND, ...config }}
                      box={box.construct(0, 0, width, height)}
                      fill={fill}
                      borderRadius={borderRadius}
                      editable={editable}
                    />
                  </Counted>
                </Cell.ShownText>
              </tr>
            </tbody>
          </table>
        </div>
      </TestProvider>
    </Wrapper>
  );
  const { container, unmount, rerender } = await renderThemed(element(config));
  await act(async () => {});
  await control.hold(...held);
  return {
    ...screen,
    container,
    unmount,
    configure: async (next: Partial<Control> & Pick<Control, "variant">) => {
      await rerender(element(next));
      await act(async () => {});
    },
    control,
    onClick,
    find: (selector: string): Element => {
      const el = container.querySelector(selector);
      if (el == null) throw new Error(`expected ${selector}`);
      return el;
    },
    /** Every value that the cell sent, in order. */
    sent: () => sinks.get(config.commandChannel ?? COMMAND)?.values ?? [],
    /** The unit that the cell sends its values in. */
    commandUnits: () => commandUnits,
    receive: async (channel: number, sample: number) =>
      await act(async () => sources.get(channel)?.setValue(sample)),
    number: () => number(),
    /** Whether a check follows the number. */
    checked: () => checked(),
    /** What the page gives a copy of the cell. */
    copied: () => copied,
    renders: () => counts.get("c1") ?? 0,
    resetRenders: reset,
  };
};

describe("Cell.Switch", () => {
  const SWITCH = { variant: "switch", stateChannel: STATE } as const;

  type Setup = Awaited<ReturnType<typeof setup>>;
  const shown = (cell: Setup) => {
    const { checked, indeterminate } = cell.getByRole<HTMLInputElement>("checkbox");
    return indeterminate ? "unknown" : checked ? "on" : "off";
  };
  const choices = (cell: Setup) =>
    cell.queryAllByRole("menuitem").map((el) => el.textContent);

  it.each([
    [1, "off", 0],
    [0, "on", 1],
  ])("should send %d when the device reports %s", async (sent, state, reported) => {
    const s = await setup(SWITCH, { values: { [STATE]: reported } });
    expect(shown(s)).toBe(state);
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([sent]);
    expect(choices(s)).toEqual([]);
  });

  it("should never show a command as the state", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0 } });
    await s.receive(COMMAND, 1);
    expect(shown(s)).toBe("off");
    await s.receive(STATE, 1);
    expect(shown(s)).toBe("on");
  });

  it.each([
    ["with no state channel", { stateChannel: 0 }, {}],
    ["before the first sample", {}, {}],
    ["with a state that is neither", {}, { [STATE]: 7 }],
  ])("should ask for the value %s", async (_, config, values) => {
    const s = await setup({ ...SWITCH, ...config }, { values });
    expect(shown(s)).toBe("unknown");
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([]);
    expect(choices(s)).toEqual(["Off", "On"]);
    await click(s.getByRole("menuitem", { name: "Off" }));
    expect(s.sent()).toEqual([0]);
    expect(choices(s)).toEqual([]);
  });

  it("should ask for the value while the device does not follow", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0, [COMMAND]: 1 } });
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([]);
    expect(choices(s)).toEqual(["Off", "On"]);
  });

  it("should ask on a second press before the first command comes back", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0 } });
    await click(s.getByRole("checkbox"));
    expect(shown(s)).toBe("off");
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([1]);
    expect(choices(s)).toEqual(["Off", "On"]);
  });

  it("should render once for a sent command", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0 } });
    s.resetRenders();
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([1]);
    expect(s.renders()).toBe(1);
  });

  it("should send the other value once the device follows the command", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0 } });
    await click(s.getByRole("checkbox"));
    await s.receive(COMMAND, 1);
    await s.receive(STATE, 1);
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([1, 0]);
    expect(choices(s)).toEqual([]);
  });

  it("should not remember a press that another's control blocked", async () => {
    const s = await setup(SWITCH, { values: { [STATE]: 0 }, held: [SEQUENCE] });
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([]);
    await s.control.hold({ channel: COMMAND, key: SELF });
    await click(s.getByRole("checkbox"));
    expect(s.sent()).toEqual([1]);
    expect(choices(s)).toEqual([]);
  });

  it.each([260, 100])(
    "should hold its place in a %d px cell while its state is stale",
    async (width) => {
      const s = await setup(
        { ...SWITCH, stalenessTimeout: TimeSpan.SECOND.nanoseconds },
        { width },
      );
      await s.receive(STATE, 1);
      const badge = box.construct(
        await s.findByRole("img", { name: "Stale" }, { timeout: 5000 }),
      );
      const control = box.construct(s.find(".pluto-table__switch"));
      const cell = box.construct(s.find(".pluto-table__cell"));
      expect(box.center(control).x).toBeCloseTo(box.center(cell).x, 0);
      expect(box.right(badge)).toBeLessThan(box.left(control));
      expect(box.topLeft(badge)).toEqual(box.topLeft(cell));
    },
  );

  it("should take its color while it is on", async () => {
    const look = async (config: Partial<table.SwitchCellConfig>, state: number) => {
      const s = await setup({ ...SWITCH, ...config }, { values: { [STATE]: state } });
      const track = s.find(".lyra-input__switch-indicator");
      const colors = {
        track: getComputedStyle(track).backgroundColor,
        knob: getComputedStyle(track, "::before").backgroundColor,
      };
      await s.unmount();
      return colors;
    };
    const fillColor = { type: "fixed", value: color.construct("#C2410C") } as const;
    const plain = await look({}, 1);
    const colored = await look({ fillColor }, 1);
    expect(colored.track).not.toBe(plain.track);
    expect(await look({ fillColor }, 0)).toEqual(await look({}, 0));
  });

  it.each([
    ["dark", "#C2410C", 1],
    ["light", "#FDE047", -1],
  ])("should shade the knob of a %s color from its track", async (_, hex, sign) => {
    const fillColor = { type: "fixed", value: color.construct(hex) } as const;
    const s = await setup({ ...SWITCH, fillColor }, { values: { [STATE]: 1 } });
    const track = s.find(".lyra-input__switch-indicator");
    const oklch = (pseudo?: string): number[] =>
      getComputedStyle(track, pseudo)
        .backgroundColor.replace(/^oklch\(|\)$/g, "")
        .split(" ")
        .map(Number);
    const [lightness, ...hue] = oklch();
    await expect
      .poll(() => (oklch("::before")[0] - lightness) * sign)
      .toBeCloseTo(0.12, 2);
    expect(oklch("::before").slice(1)).toEqual(hue);
  });

  describe("with a hold", () => {
    afterEach(() => vi.useRealTimers());

    it("should send only after the hold", async () => {
      const s = await setup(
        { ...SWITCH, onClickDelay: TimeSpan.milliseconds(500).nanoseconds },
        { values: { [STATE]: 0 } },
      );
      const el = s.getByRole("checkbox");
      vi.useFakeTimers();
      fireEvent.mouseDown(el);
      act(() => void vi.advanceTimersByTime(400));
      fireEvent.mouseUp(document);
      act(() => void vi.advanceTimersByTime(1000));
      expect(s.sent()).toEqual([]);
      fireEvent.mouseDown(el);
      act(() => void vi.advanceTimersByTime(500));
      vi.useRealTimers();
      await act(async () => {});
      expect(s.sent()).toEqual([1]);
    });
  });
});

describe("Cell.Button", () => {
  it("should send 1 on a click", async () => {
    const s = await setup({ variant: "button", label: "Reset" });
    await click(s.getByRole("button", { name: "Reset" }));
    expect(s.sent()).toEqual([1]);
  });

  it("should show its type when it has no label", async () => {
    const s = await setup({ variant: "button" });
    expect(s.getByRole("button", { name: "Button" })).toBeDefined();
  });

  it.each([
    ["a release", () => fireEvent.mouseUp(document)],
    ["a drag", () => fireEvent.dragStart(document)],
    ["a window that loses focus", () => fireEvent.blur(window)],
  ])("should send 0 for a momentary button on %s", async (_, release) => {
    const s = await setup({ variant: "button", label: "Purge", mode: "momentary" });
    await act(async () => {
      fireEvent.mouseDown(s.getByRole("button", { name: "Purge" }));
    });
    expect(s.sent()).toEqual([1]);
    await act(async () => {
      release();
    });
    expect(s.sent()).toEqual([1, 0]);
  });
});

describe("Cell.Button confirm", () => {
  const PURGE = { variant: "button", label: "Purge", confirmRequired: true } as const;

  type Setup = Awaited<ReturnType<typeof setup>>;
  const dialog = (s: Setup) => s.queryByRole("dialog");
  // The dialog places itself in a later render, and takes no press until then.
  const ask = async (s: Setup): Promise<void> => {
    await click(s.getByRole("button", { name: "Purge" }));
    await expect.poll(() => dialog(s)?.classList.contains("lyra--visible")).toBe(true);
  };

  it.each([
    ["fire", [1]],
    ["pulse", [1, 0]],
  ] as const)("should send in %s mode only after the confirm", async (mode, values) => {
    const s = await setup({ ...PURGE, mode });
    await ask(s);
    expect(dialog(s)?.getAttribute("aria-label")).toBe('Send "Purge"?');
    expect(s.sent()).toEqual([]);
    await click(s.getByRole("button", { name: "Send" }));
    await expect.poll(s.sent).toEqual(values);
    expect(dialog(s)).toBeNull();
  });

  it("should send nothing after Cancel", async () => {
    const s = await setup(PURGE);
    await ask(s);
    await click(s.getByRole("button", { name: "Cancel" }));
    expect(dialog(s)).toBeNull();
    expect(s.sent()).toEqual([]);
  });

  it("should not ask while another has control", async () => {
    const s = await setup(PURGE, { held: [SEQUENCE] });
    await click(s.getByRole("button", { name: "Purge" }));
    expect(dialog(s)).toBeNull();
    expect(s.sent()).toEqual([]);
  });
});

// The color of the bar under a control, or null for a control with no bar.
const barOf = (s: Awaited<ReturnType<typeof setup>>): string | null => {
  const fill = s.container.querySelector(".pluto-table__state");
  return fill == null ? null : getComputedStyle(fill).backgroundColor;
};
const EMPTY = "rgba(0, 0, 0, 0)";

describe("Cell.Button with a state", () => {
  const BUTTON = { variant: "button", label: "Purge", stateChannel: STATE } as const;

  it("should draw no bar without a state channel", async () => {
    expect(barOf(await setup({ ...BUTTON, stateChannel: 0 }))).toBeNull();
  });

  it("should show on in the primary color, and off in none", async () => {
    const s = await setup(BUTTON);
    expect(barOf(s)).toBe(EMPTY);
    await s.receive(STATE, 1);
    await expect.poll(() => barOf(s)).toBe(resolve("var(--pluto-primary-z)"));
    await s.receive(STATE, 0);
    await expect.poll(() => barOf(s)).toBe(EMPTY);
  });

  it("should show what the device reports, and not what it sends", async () => {
    const s = await setup(BUTTON, { values: { [STATE]: 0 } });
    await click(s.getByRole("button", { name: "Purge" }));
    expect(s.sent()).toEqual([1]);
    await s.receive(COMMAND, 1);
    expect(barOf(s)).toBe(EMPTY);
  });

  it("should take the color of the entry that the device reports", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const fixed = { type: "fixed", value: color.construct("#ffaa00") } as const;
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Closed", 0),
      createEntry("Opening", 1, { color: fixed }),
    ]);
    const s = await setup(
      { ...BUTTON, stateChannel, commandChannel, enumeration },
      { client },
    );
    await s.receive(stateChannel, 1);
    await expect.poll(() => barOf(s)).toBe(resolve("#ffaa00"));
  });

  it("should leave the bar empty for an entry with no color beside one with a color", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const fixed = { type: "fixed", value: color.construct("#ffaa00") } as const;
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Closed", 0),
      createEntry("Opening", 1),
      createEntry("Open", 2, { color: fixed }),
    ]);
    const s = await setup(
      { ...BUTTON, stateChannel, commandChannel, enumeration },
      { client },
    );
    await s.receive(stateChannel, 2);
    await expect.poll(() => barOf(s)).toBe(resolve("#ffaa00"));
    await s.receive(stateChannel, 1);
    await expect.poll(() => barOf(s)).toBe(EMPTY);
  });

  it("should show an entry other than zero in the primary color when none has a color", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Closed", 0),
      createEntry("Open", 1),
    ]);
    const s = await setup(
      { ...BUTTON, stateChannel, commandChannel, enumeration },
      { client },
    );
    await s.receive(stateChannel, 1);
    await expect.poll(() => barOf(s)).toBe(resolve("var(--pluto-primary-z)"));
  });

  it("should still send, and wait for nothing, when the Core deletes only its state channel", async () => {
    const [commandChannel, stateChannel] = await createChannels(2);
    await client.channels.delete(stateChannel);
    const s = await setup({ ...BUTTON, commandChannel, stateChannel }, { client });
    await expect
      .poll(() => s.queryByRole("img", { name: "Deleted channel" }))
      .not.toBeNull();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    onTestFinished(() => void vi.useRealTimers());
    await click(s.getByRole("button", { name: "Purge" }));
    expect(s.sent()).toEqual([1]);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(s.container.querySelector(".pluto-command-light")).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });
    expect(s.queryByRole("img", { name: "Not applied" })).toBeNull();
  });

  it("should draw its bar under it, as wide as it is, inside the cell", async () => {
    const s = await setup(BUTTON);
    const face = box.construct(s.getByRole("button", { name: "Purge" }));
    const bar = box.construct(s.find(".pluto-table__control-bar"));
    expect(box.top(bar)).toBeGreaterThan(box.bottom(face));
    expect(box.width(bar)).toBeCloseTo(box.width(face), 0);
    expect(box.height(bar)).toBe(3);
    expect(box.bottom(bar)).toBeLessThan(box.bottom(s.find("td")));
  });
});

// The least widths of a setpoint whose text has the default size.
const WIDTHS = Cell.SETPOINT_WIDTHS[Cell.defaultConfig("setpoint").level];

describe("Cell.Setpoint", () => {
  preloadMath();
  const SETPOINT = { variant: "setpoint", stateChannel: STATE, units: "psi" } as const;

  it("should hold the last commanded number", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70, [STATE]: 68 } });
    const input = s.getByRole<HTMLInputElement>("textbox");
    expect(input.value).toBe("70");
    await s.receive(STATE, 69);
    expect(input.value).toBe("70");
    await s.receive(COMMAND, 80);
    expect(input.value).toBe("80");
  });

  it("should show a float32 command as the number that a person sent", async () => {
    const now = TimeStamp.now();
    const core = new SyntheticCore({ rate: Rate.hz(10), start: now, now });
    const [{ key: commandChannel }] = core.data;
    const factory = telemTest.createRemoteFactory(core);
    const s = await setup({ ...SETPOINT, commandChannel }, { factory });
    await expect.poll(() => core.streams(commandChannel)).toBe(true);
    await act(async () => core.advance(TimeSpan.SECOND));
    const [command] = core.readLatest([commandChannel], 1).get(commandChannel).series;
    const number = command.asString(-1, true);
    expect(number).not.toBe(String(command.at(-1)));
    await expect
      .poll(() => s.getByRole<HTMLInputElement>("textbox").value)
      .toBe(number);
  });

  it("should show a badge in the corner while its state is stale", async () => {
    const s = await setup({
      ...SETPOINT,
      stalenessTimeout: TimeSpan.SECOND.nanoseconds,
    });
    await s.receive(STATE, 68);
    const badge = await s.findByRole("img", { name: "Stale" }, { timeout: 5000 });
    expect(box.topLeft(badge)).toEqual(box.topLeft(s.find(".pluto-table__cell")));
    expect(s.number()).toBe("68.00");
  });

  it("should send a typed number once, on Set", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70 } });
    const input = s.getByRole<HTMLInputElement>("textbox");
    expect(s.queryByText("Set")).toBeNull();
    fireEvent.focus(input);
    fireEvent.input(input, { target: { value: "90" } });
    fireEvent.blur(input);
    expect(s.sent()).toEqual([]);
    await click(s.getByText("Set"));
    expect(s.sent()).toEqual([90]);
  });

  // A press on Set blurs the input, which commits what was typed.
  const typeAndPressSet = async (
    s: Awaited<ReturnType<typeof setup>>,
    ...typed: string[]
  ) => {
    const input = s.getByRole("textbox");
    fireEvent.focus(input);
    typed.forEach((value) => fireEvent.input(input, { target: { value } }));
    const set = s.getByText("Set");
    await act(async () => {
      fireEvent.mouseDown(set);
      fireEvent.blur(input);
    });
    return set;
  };

  // A row can be as low as the smallest one, and a new one has the default height.
  it.each([table.MIN_CELL_DIM, table.rowZ.parse({}).size])(
    "should show the whole field of the largest size in a row of %i px",
    async (height) => {
      const s = await setup({ ...SETPOINT, level: "h1" }, { height });
      await typeAndPressSet(s, "90");
      const cell = box.construct(s.find(".pluto-table__cell"));
      expect(box.height(cell)).toBe(height);
      const ring = parseFloat(
        resolve("calc(var(--pluto-focus-ring-offset) + 1px)", "width"),
      );
      for (const selector of ["control", "set"]) {
        const part = box.construct(s.find(`.pluto-command-field__${selector}`));
        expect(box.top(part)).toBeGreaterThanOrEqual(box.top(cell) + ring);
        expect(box.bottom(part)).toBeLessThanOrEqual(box.bottom(cell) - ring);
      }
    },
  );

  const LEVELS = text.levelZ.options;

  it.each(LEVELS)(
    "should show a typed number whole beside the state in a narrow cell of size %s",
    async (level) => {
      const s = await setup(
        { ...SETPOINT, level },
        {
          values: { [COMMAND]: 70, [STATE]: 68 },
          width: Cell.SETPOINT_WIDTHS[level].state,
        },
      );
      await typeAndPressSet(s, "1000.5");
      const { scrollWidth, clientWidth } = s.getByRole("textbox");
      expect(scrollWidth).toBeLessThanOrEqual(clientWidth);
      expect(s.find(".pluto-table__control-state")).toBeTruthy();
    },
  );

  it.each(LEVELS)(
    "should show a number whole beside its units in a narrow cell of size %s",
    async (level) => {
      const s = await setup(
        { ...SETPOINT, level },
        { values: { [COMMAND]: 1000.5 }, width: Cell.SETPOINT_WIDTHS[level].units },
      );
      const input = s.getByRole<HTMLInputElement>("textbox");
      await expect.poll(() => input.value).toBe("1000.5");
      expect(input.scrollWidth).toBeLessThanOrEqual(input.clientWidth);
      expect(s.queryByText("psi")).not.toBeNull();
    },
  );

  it.each(LEVELS.flatMap((level) => [5, 888, 12.5].map((step) => ({ level, step }))))(
    "should show a typed number whole beside steps of $step in size $level",
    async ({ level, step }) => {
      const config = { ...SETPOINT, level, step } as const;
      const { number, state } = Cell.SETPOINT_WIDTHS[level];
      const width = Cell.setpointWidth(config);
      // The narrowest cell with a state, and the narrowest one with no state channel.
      for (const [stateChannel, narrowest] of [
        [STATE, width],
        [0, width - state + number],
      ]) {
        const s = await setup(
          { ...config, stateChannel },
          { values: { [COMMAND]: 70, [STATE]: 68 }, width: narrowest },
        );
        await typeAndPressSet(s, "1000.5");
        const { scrollWidth, clientWidth } = s.getByRole("textbox");
        expect(scrollWidth).toBeLessThanOrEqual(clientWidth);
        expect(s.getByRole("button", { name: `Increase by ${step}` })).toBeDefined();
        await s.unmount();
      }
    },
  );

  it("should step the field, and give a press to Set to send it", async () => {
    const s = await setup(
      { ...SETPOINT, step: 5 },
      { values: { [COMMAND]: 70 }, width: 400 },
    );
    await expect.poll(() => s.getByRole<HTMLInputElement>("textbox").value).toBe("70");
    await click(s.getByRole("button", { name: "Increase by 5" }));
    expect(s.getByRole<HTMLInputElement>("textbox").value).toBe("75");
    expect(s.sent()).toEqual([]);
    await click(s.getByText("Set"));
    expect(s.sent()).toEqual([75]);
  });

  it.each([
    ["the state and the steps", 0, true, true],
    ["only the state", 1, true, false],
    ["only the state", 120, true, false],
    ["neither", 121, false, false],
  ])("should keep %s in a cell %d px too narrow", async (_, less, state, steps) => {
    const config = { ...SETPOINT, level: "h1", step: 5 } as const;
    const width = Cell.setpointWidth(config) - less;
    const s = await setup(config, { width });
    expect(s.container.querySelector(".pluto-table__control-state") != null).toBe(
      state,
    );
    expect(s.queryByRole("button", { name: "Increase by 5" }) != null).toBe(steps);
  });

  it("should check the state while it is what was asked", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70, [STATE]: 70 } });
    await expect.poll(s.checked).toBe(true);
    fireEvent.input(s.getByRole("textbox"), { target: { value: "9" } });
    await expect.poll(s.checked).toBe(false);
  });

  it("should send the last commanded number again", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70, [STATE]: 68 } });
    const set = await typeAndPressSet(s, "7", "70");
    expect(set.isConnected).toBe(true);
    await click(set);
    expect(s.sent()).toEqual([70]);
    expect(s.queryByText("Set")).toBeNull();
    expect(s.queryByText("psi")).not.toBeNull();
  });

  it("should send the result of a typed expression", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70 } });
    const set = await typeAndPressSet(s, "2 * 40");
    await settleMath();
    expect(s.getByRole<HTMLInputElement>("textbox").value).toBe("80");
    expect(set.isConnected).toBe(true);
    await click(set);
    expect(s.sent()).toEqual([80]);
  });

  it("should give the room of the units to a typed number", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70 } });
    expect(s.queryByText("psi")).not.toBeNull();
    fireEvent.input(s.getByRole("textbox"), { target: { value: "90" } });
    expect(s.queryByText("psi")).toBeNull();
  });

  it("should not render for a new state of the same width", async () => {
    const s = await setup(SETPOINT, { values: { [COMMAND]: 70, [STATE]: 68 } });
    // rendersOf counts the renders until the cell holds still for a few frames.
    const rendersOf = async (sample: number): Promise<number> => {
      s.resetRenders();
      await s.receive(STATE, sample);
      let last = -1;
      while (last !== s.renders()) {
        last = s.renders();
        await act(async () => {
          for (let i = 0; i < 5; i++) await scheduler.nextFrame();
        });
      }
      return last;
    };
    await rendersOf(69);
    expect(await rendersOf(70)).toBe(0);
    expect(await rendersOf(123456)).toBeGreaterThan(0);
  });

  it("should show dashes until the device reports a state", async () => {
    const s = await setup(SETPOINT);
    await expect.poll(s.number).toBe("--");
    await s.receive(STATE, 68);
    await expect.poll(s.number).toBe("68.00");
  });

  it.each([
    ["both", WIDTHS.state, true, true],
    ["only the units", WIDTHS.state - 1, false, true],
    ["neither", WIDTHS.units - 1, false, false],
  ])("should show %s in a cell of %d px", async (_, width, hasState, hasUnits) => {
    const s = await setup(SETPOINT, { width });
    const state = s.container.querySelector(".pluto-table__control-state");
    expect(state != null).toBe(hasState);
    expect(s.queryByText("psi") != null).toBe(hasUnits);
  });

  const createPSI = async (): Promise<channel.Key> => {
    const { key } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    return key;
  };

  it.each([
    ["its own unit", "bar", "bar"],
    ["the unit of its channel when it names none", "", "psi"],
    ["the unit of its channel when its own does not convert", "°C", "psi"],
  ])("should show and send its command in %s", async (_, units, expected) => {
    const commandChannel = await createPSI();
    const s = await setup({ variant: "setpoint", commandChannel, units }, { client });
    await expect.poll(s.commandUnits).toBe(expected);
    await expect.poll(() => s.queryByText(expected)).not.toBeNull();
  });

  it("should keep the units in a narrow cell that converts its number", async () => {
    const commandChannel = await createPSI();
    const s = await setup(
      { variant: "setpoint", commandChannel, units: "bar" },
      { client, width: WIDTHS.units - 1 },
    );
    await expect.poll(() => s.queryByText("bar")).not.toBeNull();
  });
});

describe("Cell.Select", () => {
  it("should send the picked option, and show the state beside it", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client, values: { [stateChannel]: 1, [commandChannel]: 1 } },
    );
    const state = () => s.find(".pluto-table__control-state").textContent;
    const field = () => s.find(".pluto-table__field");
    await expect.poll(state).toBe("Slow");
    await expect.poll(() => field().textContent).toBe("Slow");
    await click(field().querySelector(".lyra-dialog__trigger"));
    await click(await s.findByRole("option", { name: "Fast" }));
    expect(s.sent()).toEqual([]);
    await click(s.getByText("Set"));
    await expect.poll(s.sent).toEqual([2]);
    expect(state()).toBe("Slow");
    await s.receive(stateChannel, 2);
    await expect.poll(state).toBe("Fast");
  });

  it("should check the state while it is what was asked", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client, values: { [stateChannel]: 1, [commandChannel]: 1 } },
    );
    const checked = () => s.container.querySelector(".pluto-table__check") != null;
    await expect.poll(checked).toBe(true);
    await s.receive(commandChannel, 2);
    await expect.poll(checked).toBe(false);
    await s.receive(stateChannel, 2);
    await expect.poll(checked).toBe(true);
    expect(barOf(s)).toBeNull();
  });

  it("should draw a bar in the color of the state once an entry has one", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const fixed = { type: "fixed", value: color.construct("#ffaa00") } as const;
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2, { color: fixed }),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client },
    );
    await expect.poll(() => barOf(s)).toBe(EMPTY);
    await s.receive(stateChannel, 2);
    await expect.poll(() => barOf(s)).toBe(resolve("#ffaa00"));
    await s.receive(stateChannel, 1);
    await expect.poll(() => barOf(s)).toBe(EMPTY);
  });

  it("should show the option whose nearest float32 the channel holds", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [createEntry("Slow", 4.2)]);
    const sample = Math.fround(4.2);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client, values: { [stateChannel]: sample, [commandChannel]: sample } },
    );
    const textOf = (part: string) => s.find(`.pluto-table__${part}`).textContent;
    await expect.poll(() => textOf("control-state")).toBe("Slow");
    await expect.poll(() => textOf("field")).toBe("Slow");
  });

  // 50 psi is 3.44737865 bar. A person can type more digits than a float32 keeps.
  it.each([
    ["in its own unit for a channel in another", "bar", "psi", 50, 3.44737865],
    ["of ten digits for a channel with no unit", "", "", 3.141592654, 3.141592654],
  ])("should send and show an option %s", async (_, unit, units, entry, sample) => {
    const [stateChannel, commandChannel] = await createChannels(2, unit);
    const { key } = await createEnumeration(client, [
      createEntry("Low", 20),
      createEntry("High", entry),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key, units },
      { client, factory: TelemTest.createFloat32Factory(sample, unit) },
    );
    const textOf = (part: string) => s.find(`.pluto-table__${part}`).textContent;
    await expect.poll(() => textOf("control-state")).toBe("High");
    await expect.poll(() => textOf("field")).toBe("High");
    expect(s.commandUnits()).toBe(units);
  });

  it.each([
    ["the unit of its channel when it names none", "", "psi"],
    ["a unit that does not convert, which fails the command", "°C", "°C"],
  ])("should send its option in %s", async (_, units, expected) => {
    const [commandChannel] = await createChannels(1, "psi");
    const s = await setup({ variant: "select", commandChannel, units }, { client });
    await expect.poll(s.commandUnits).toBe(expected);
  });

  it("should send the last commanded option again", async () => {
    const [commandChannel] = await createChannels(1);
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", commandChannel, enumeration: key },
      { client, values: { [commandChannel]: 1 } },
    );
    const field = () => s.find(".pluto-table__field");
    await expect.poll(() => field().textContent).toBe("Slow");
    await click(field().querySelector(".lyra-dialog__trigger"));
    await click(await s.findByRole("option", { name: "Slow" }));
    await click(s.getByText("Set"));
    await expect.poll(s.sent).toEqual([1]);
    expect(s.queryByText("Set")).toBeNull();
  });

  it("should drop a pick that waits on Esc, and show the last command", async () => {
    const [commandChannel] = await createChannels(1);
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", commandChannel, enumeration: key },
      { client, values: { [commandChannel]: 1 } },
    );
    const field = () => s.find(".pluto-table__field");
    await expect.poll(() => field().textContent).toBe("Slow");
    await click(field().querySelector(".lyra-dialog__trigger"));
    await click(await s.findByRole("option", { name: "Fast" }));
    await expect.poll(() => field().textContent).toContain("Fast");
    await userEvent.keyboard("{Escape}");
    await expect.poll(() => field().textContent).toBe("Slow");
    expect(s.queryByText("Set")).toBeNull();
    expect(s.sent()).toEqual([]);
  });

  it("should show a state with no name as its number, and no state as dashes", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [createEntry("Slow", 1)]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client },
    );
    const state = () => ({
      name: s.find(".pluto-table__control-state").textContent,
      number: s.number(),
    });
    await expect.poll(state).toEqual({ name: "--", number: undefined });
    await s.receive(stateChannel, 1);
    await expect.poll(state).toEqual({ name: "Slow", number: undefined });
    await s.receive(stateChannel, 7);
    await expect.poll(state).toEqual({ name: "", number: "7.00" });
    await s.receive(stateChannel, NaN);
    await expect.poll(state).toEqual({ name: "--", number: undefined });
  });

  it("should show the dashes in the quiet color of its fill", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [createEntry("Slow", 1)]);
    const fill = color.construct("#1a1a1a");
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client, fill },
    );
    const dashes = getComputedStyle(await s.findByText("--"));
    expect(color.construct(dashes.color)).toEqual(
      theme.mutedTextOn(theme.themeZ.parse(theme.SYNNAX_LIGHT), fill),
    );
  });

  it("should keep the color of a stale state, with a badge in the corner", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [createEntry("Slow", 1)]);
    const s = await setup(
      {
        variant: "select",
        stateChannel,
        commandChannel,
        enumeration: key,
        stalenessTimeout: TimeSpan.SECOND.nanoseconds,
      },
      { client },
    );
    await s.receive(stateChannel, 1);
    const { color, opacity } = getComputedStyle(await s.findByText("Slow"));
    const live = { color, opacity };
    const badge = await s.findByRole("img", { name: "Stale" }, { timeout: 5000 });
    expect(getComputedStyle(s.getByText("Slow"))).toMatchObject(live);
    expect(box.topLeft(badge)).toEqual(box.topLeft(s.find(".pluto-table__cell")));
  });
});

describe("the wait of a control cell for its device", () => {
  preloadMath();
  const LIGHT = ".pluto-command-light";
  const SWITCH = { variant: "switch", stateChannel: STATE } as const;
  const BUTTON = { variant: "button", label: "Purge", stateChannel: STATE } as const;
  const SETPOINT = { variant: "setpoint", stateChannel: STATE, units: "psi" } as const;
  const OFF = { [STATE]: 0, [COMMAND]: 0 };

  // Renders a cell, and then stops the clock.
  const setupWait = async (...args: Parameters<typeof setup>) => {
    const s = await setup(...args);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    return {
      ...s,
      light: () => s.container.querySelector(LIGHT),
      badge: () => s.queryByRole("img", { name: "Not applied" }),
      advance: async (ms: number) =>
        await act(async () => {
          await vi.advanceTimersByTimeAsync(ms);
        }),
      send: async (value: string) => {
        const input = s.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.input(input, { target: { value } });
        fireEvent.blur(input);
        await click(s.getByText("Set"));
      },
    };
  };

  type Setup = Awaited<ReturnType<typeof setupWait>>;

  const SENDS: [
    string,
    Partial<Control> & Pick<Control, "variant">,
    (s: Setup) => Promise<void>,
  ][] = [
    ["switch", SWITCH, async (s) => await click(s.getByRole("checkbox"))],
    ["button", BUTTON, async (s) => await click(s.getByText("Purge"))],
    ["setpoint", SETPOINT, async (s) => await s.send("1")],
  ];

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should count from Send for a button that asks, and not from the press", async () => {
    const s = await setupWait({ ...BUTTON, confirmRequired: true }, { values: OFF });
    await click(s.getByRole("button", { name: "Purge" }));
    await expect
      .poll(() => s.queryByRole("dialog")?.classList.contains("lyra--visible"))
      .toBe(true);
    await s.advance(10_000);
    expect(s.light()).toBeNull();
    expect(s.badge()).toBeNull();
    await click(s.getByRole("button", { name: "Send" }));
    expect(s.sent()).toEqual([1]);
    await s.advance(199);
    expect(s.light()).toBeNull();
    await s.advance(1);
    expect(s.light()).not.toBeNull();
  });

  describe.each(SENDS)("%s", (_, config, send) => {
    it("should show from 0.2 seconds after a press until the device responds", async () => {
      const s = await setupWait(config, { values: OFF });
      await send(s);
      expect(s.sent()).toEqual([1]);
      await s.advance(199);
      expect(s.light()).toBeNull();
      await s.advance(1);
      expect(s.light()).not.toBeNull();
      await s.advance(1800);
      await s.receive(STATE, 1);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should never show for a response before 0.2 seconds", async () => {
      const s = await setupWait(config, { values: OFF });
      await send(s);
      await s.advance(150);
      await s.receive(STATE, 1);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should give way to a badge after 5 seconds, until the value arrives", async () => {
      const s = await setupWait(config, { values: OFF });
      await send(s);
      await s.advance(5000);
      expect(s.light()).toBeNull();
      expect(box.topLeft(s.badge()!)).toEqual(
        box.topLeft(s.find(".pluto-table__cell")),
      );
      await s.receive(STATE, 1);
      expect(s.badge()).toBeNull();
    });

    it("should not show for a command of another writer", async () => {
      const s = await setupWait(config, { values: OFF });
      await s.receive(COMMAND, 1);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should end when another command follows", async () => {
      const s = await setupWait(config, { values: OFF });
      await send(s);
      await s.receive(COMMAND, 1);
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.receive(COMMAND, 0);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it("should end when another takes control", async () => {
      const held = [{ channel: COMMAND, key: SELF }];
      const s = await setupWait(config, { values: OFF, held });
      await send(s);
      await s.advance(1000);
      expect(s.light()).not.toBeNull();
      await s.control.hold(SEQUENCE);
      expect(s.light()).toBeNull();
      await s.advance(10_000);
      expect(s.badge()).toBeNull();
    });

    it.each(["commandChannel", "stateChannel"])(
      "should end when a person picks another %s",
      async (channel) => {
        const s = await setupWait(config, { values: OFF });
        await send(s);
        await s.advance(5000);
        expect(s.badge()).not.toBeNull();
        await s.configure({ ...config, [channel]: OTHER });
        expect(s.badge()).toBeNull();
        await s.advance(10_000);
        expect(s.light()).toBeNull();
        expect(s.badge()).toBeNull();
      },
    );

    it("should not show without a state channel", async () => {
      const values = { [COMMAND]: 0 };
      const s = await setupWait({ ...config, stateChannel: 0 }, { values });
      await send(s);
      if (config.variant === "switch")
        await click(s.getByRole("menuitem", { name: "On" }));
      expect(s.sent()).toEqual([1]);
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });

    it("should know nothing of a press from before it was on the screen", async () => {
      const first = await setupWait(config, { values: OFF });
      await send(first);
      await first.advance(1000);
      await first.unmount();
      vi.useRealTimers();
      const s = await setupWait(config, { values: { [STATE]: 0, [COMMAND]: 1 } });
      await s.advance(10_000);
      expect(s.light()).toBeNull();
      expect(s.badge()).toBeNull();
    });
  });

  it("should go on without a gap for a second press, for 5 seconds more", async () => {
    const s = await setupWait(BUTTON, { values: OFF });
    await click(s.getByText("Purge"));
    await s.advance(3000);
    const light = s.light();
    await click(s.getByText("Purge"));
    await s.advance(4999);
    expect(s.light()).toBe(light);
    await s.advance(1);
    expect(s.badge()).not.toBeNull();
  });

  it("should end for a number within 5% of the change, and ignore its noise", async () => {
    const values = { [STATE]: 0, [COMMAND]: 0 };
    const s = await setupWait(SETPOINT, { values });
    await s.send("100");
    await s.advance(1000);
    await s.receive(STATE, 60);
    expect(s.light()).not.toBeNull();
    await s.receive(STATE, 96);
    expect(s.light()).toBeNull();
    await s.receive(STATE, 93);
    await s.advance(10_000);
    expect(s.light()).toBeNull();
    expect(s.badge()).toBeNull();
  });

  it("should show no badge for a number that is on its way", async () => {
    const s = await setupWait(SETPOINT, { values: OFF });
    await s.send("100");
    await s.advance(1000);
    await s.receive(STATE, 60);
    await s.advance(4000);
    expect(s.light()).toBeNull();
    expect(s.badge()).toBeNull();
  });

  it("should tell of a number that the cell has no room for", async () => {
    const s = await setupWait(SETPOINT, { values: OFF, width: WIDTHS.units });
    expect(s.container.querySelector(".pluto-table__control-state")).toBeNull();
    expect(s.number()).toBeUndefined();
    await s.send("100");
    await s.advance(1000);
    expect(s.light()).not.toBeNull();
    await s.advance(4000);
    expect(s.badge()).not.toBeNull();
    await s.receive(STATE, 100);
    expect(s.badge()).toBeNull();
  });

  it("should wait for the option that a person set", async () => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration: key },
      { client, values: { [stateChannel]: 1, [commandChannel]: 1 } },
    );
    const field = () => s.find(".pluto-table__field");
    await expect.poll(() => field().textContent).toBe("Slow");
    await click(field().querySelector(".lyra-dialog__trigger"));
    await click(await s.findByRole("option", { name: "Fast" }));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    await click(s.getByText("Set"));
    const advance = async (ms: number) =>
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    await advance(5000);
    expect(s.queryByRole("img", { name: "Not applied" })).not.toBeNull();
    await s.receive(stateChannel, 2);
    expect(s.queryByRole("img", { name: "Not applied" })).toBeNull();
  });

  it("should end for an option when control or a channel of the select goes", async () => {
    const [stateChannel, commandChannel, other] = await createChannels(3);
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const config = {
      variant: "select",
      stateChannel,
      commandChannel,
      enumeration,
    } as const;
    const s = await setup(config, {
      client,
      values: { [stateChannel]: 1, [commandChannel]: 1 },
      held: [{ channel: commandChannel, key: SELF }],
    });
    const field = s.find(".pluto-table__field");
    await expect.poll(() => field.textContent).toBe("Slow");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const badge = () => s.queryByRole("img", { name: "Not applied" });
    const choose = async (): Promise<void> => {
      await click(field.querySelector(".lyra-dialog__trigger"));
      await click(s.getByRole("option", { name: "Fast" }));
      await click(s.getByText("Set"));
      await act(async () => {
        await vi.advanceTimersByTimeAsync(5000);
      });
      expect(badge()).not.toBeNull();
    };
    await choose();
    await s.control.hold({ ...SEQUENCE, channel: commandChannel });
    expect(badge()).toBeNull();
    await s.control.hold({ channel: commandChannel, key: SELF });
    await choose();
    await s.configure({ ...config, commandChannel: other });
    expect(badge()).toBeNull();
  });

  it("should go round the whole field of a setpoint, and keep its corners", async () => {
    const s = await setupWait(SETPOINT, { values: OFF });
    const control = s.find(".pluto-command-field__control");
    const corner = () => getComputedStyle(control).borderBottomLeftRadius;
    const before = corner();
    await s.send("100");
    await s.advance(200);
    expect(box.construct(s.light()!)).toEqual(
      box.construct(s.find(".pluto-command-field")),
    );
    expect(corner()).toBe(before);
  });

  // A cell this narrow has no room to keep the switch in its middle.
  it("should go round the track of a switch in a narrow cell", async () => {
    const s = await setupWait(SWITCH, { values: OFF, width: 72 });
    await click(s.getByRole("checkbox"));
    await s.advance(200);
    const track = s.find(".lyra-input__switch-indicator");
    expect(box.construct(s.light()!)).toEqual(box.construct(track));
  });

  it("should go round a button, and change no size", async () => {
    const s = await setupWait(BUTTON, { values: OFF });
    const button = s.getByRole("button", { name: "Purge" });
    const before = box.construct(button);
    await click(button);
    await s.advance(200);
    expect(box.construct(button)).toEqual(before);
    expect(box.construct(s.light()!)).toEqual(before);
  });

  it("should turn the border of a colored setpoint gray, in its own color", async () => {
    const s = await setupWait(
      { ...SETPOINT, fillColor: { type: "fixed", value: color.construct("#ffaa00") } },
      { values: OFF },
    );
    const border = () =>
      getComputedStyle(s.find(".pluto-command-field__control")).borderTopColor;
    const colored = border();
    const size = box.construct(s.find(".pluto-table__field"));
    await s.send("100");
    expect(border()).toBe(colored);
    await s.advance(200);
    expect(border()).toBe(resolve("var(--pluto-gray-l6)"));
    expect(box.construct(s.find(".pluto-table__field"))).toEqual(size);
    await s.receive(STATE, 100);
    expect(border()).toBe(colored);
  });

  it("should show its badge beside a stale one", async () => {
    const s = await setup(
      { ...SETPOINT, stalenessTimeout: TimeSpan.SECOND.nanoseconds },
      { values: OFF },
    );
    await s.findByRole("img", { name: "Stale" }, { timeout: 5000 });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const input = s.getByRole("textbox");
    fireEvent.focus(input);
    fireEvent.input(input, { target: { value: "100" } });
    fireEvent.blur(input);
    await click(s.getByText("Set"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    const [stale, unapplied] = ["Stale", "Not applied"].map((name) =>
      box.construct(s.getByRole("img", { name })),
    );
    expect(box.left(unapplied)).toBeGreaterThanOrEqual(box.right(stale));
    expect(box.top(unapplied)).toBe(box.top(stale));
  });
});

describe("control cells", () => {
  it.each(["switch", "setpoint"] as const)(
    "should round the stale badge of a %s with the corner of its cell",
    async (variant) => {
      const s = await setup(
        {
          variant,
          stateChannel: STATE,
          stalenessTimeout: TimeSpan.SECOND.nanoseconds,
        },
        { borderRadius: 4 },
      );
      await s.receive(STATE, 1);
      await s.findByRole("img", { name: "Stale" }, { timeout: 5000 });
      const { borderTopLeftRadius } = getComputedStyle(s.find(".pluto-table__stale"));
      expect(borderTopLeftRadius).toBe("4px");
    },
  );

  const press = async (s: Awaited<ReturnType<typeof setup>>, variant: string) => {
    if (variant !== "setpoint") {
      const role = variant === "switch" ? "checkbox" : "button";
      const name = variant === "switch" ? "Switch" : "Button";
      await click(s.getByRole(role, { name }));
      return;
    }
    const input = s.getByRole("textbox");
    fireEvent.input(input, { target: { value: "90" } });
    fireEvent.blur(input);
    await click(s.getByText("Set"));
  };
  const values = { [STATE]: 0, [COMMAND]: 0 };

  it.each(["button", "switch", "setpoint"] as const)(
    "should send nothing from a %s that another controls, and say who has it",
    async (variant) => {
      const config =
        variant === "button" ? { variant } : { variant, stateChannel: STATE };
      const s = await setup(config, { values, held: [SEQUENCE] });
      await press(s, variant);
      expect(s.sent()).toEqual([]);
      expect(s.getByText(/Heater sequence has control/)).toBeDefined();
      await s.control.hold({ channel: COMMAND, key: SELF });
      if (variant === "setpoint") await click(s.getByText("Set"));
      else await press(s, variant);
      expect(s.sent()).toEqual([variant === "setpoint" ? 90 : 1]);
    },
  );

  // The worker gives the number that shows before a setpoint.
  it.each([
    ["switch", Cell.MIN_WIDTHS.switch, "On"],
    ["setpoint", WIDTHS.state, undefined],
    ["setpoint", WIDTHS.state - 1, "70"],
    ["button", Cell.MIN_WIDTHS.button, undefined],
  ] as const)(
    "should give a copy of a %s %d px wide the text %s",
    async (variant, width, text) => {
      const config = { variant, stateChannel: STATE };
      const s = await setup(config, { width, values: { [COMMAND]: 70, [STATE]: 1 } });
      await expect.poll(s.copied).toBe(text);
    },
  );

  it("should leave a number with no room out of a copy, also with no command", async () => {
    const s = await setup(
      { variant: "setpoint", stateChannel: STATE },
      { width: WIDTHS.state - 1, values: { [STATE]: 1 } },
    );
    expect(s.copied()).toBe("");
  });

  it.each([
    [0, "Slow"],
    [1, "Fast"],
  ])("should give a copy of a select the option it shows", async (below, text) => {
    const [stateChannel, commandChannel] = await createChannels(2);
    const { key: enumeration } = await createEnumeration(client, [
      createEntry("Slow", 1),
      createEntry("Fast", 2),
    ]);
    const s = await setup(
      { variant: "select", stateChannel, commandChannel, enumeration },
      {
        client,
        width: Cell.MIN_WIDTHS.select - below,
        values: { [stateChannel]: 1, [commandChannel]: 2 },
      },
    );
    await expect.poll(s.copied).toBe(text);
  });

  it.each([
    ["button", "button"],
    ["switch", "checkbox"],
    ["setpoint", "textbox"],
  ] as const)("should disable a %s with no command channel", async (variant, role) => {
    const s = await setup({ variant, commandChannel: 0 });
    const el = s.getByRole<HTMLInputElement>(role);
    expect(el.disabled || el.getAttribute("aria-disabled") === "true").toBe(true);
  });

  it.each([
    ["button", "command"],
    ["switch", "command"],
    ["switch", "state"],
    ["setpoint", "state"],
    ["select", "command"],
  ] as const)(
    "should say so in place of a %s whose %s channel is deleted",
    async (variant, deleted) => {
      const [command, state] = await createChannels(2);
      await client.channels.delete(deleted === "command" ? command : state);
      const config = { variant, commandChannel: command, stateChannel: state };
      const values = { [command]: 1, [state]: 1 };
      const s = await setup(config, { client, values });
      await expect.poll(() => s.find("td").textContent).toBe("Deleted channel");
      expect(s.copied()).toBeUndefined();
      expect(s.queryByRole("textbox")).toBeNull();
      expect(s.queryByRole("checkbox")).toBeNull();
    },
  );

  it.each(["button", "switch", "setpoint", "select"] as const)(
    "should pass a click on a %s to the table in edit mode, and send nothing",
    async (variant) => {
      const s = await setup({ variant }, { values, editable: true });
      const control = box.construct(s.find(".pluto-table__control"));
      const cell = box.construct(s.find("td"));
      await userEvent.click(s.find("td"), {
        position: {
          x: box.center(control).x - box.left(cell),
          y: box.center(control).y - box.top(cell),
        },
      });
      expect(s.onClick).toHaveBeenCalledOnce();
      expect(s.sent()).toEqual([]);
      expect(s.queryByRole("menuitem")).toBeNull();
    },
  );

  it.each(["button", "switch", "setpoint", "select"] as const)(
    "should center a %s, and hold it still when its icon appears",
    async (variant) => {
      const s = await setup({ variant });
      const control = () => box.construct(s.find(".pluto-table__control"));
      const before = control();
      const cell = box.construct(s.find("td"));
      expect(Math.abs(box.center(before).x - box.center(cell).x)).toBeLessThan(2);
      await s.control.hold(SEQUENCE);
      const icon = box.construct(s.getByRole("button", { name: /Heater sequence/ }));
      expect(control()).toEqual(before);
      expect(box.left(icon)).toBeGreaterThanOrEqual(box.right(before));
      expect(box.right(icon)).toBeLessThanOrEqual(box.right(cell));
    },
  );

  it.each([
    ["setpoint", WIDTHS.state],
    ["setpoint", 400],
    ["select", Cell.MIN_WIDTHS.select],
    ["select", 400],
  ] as const)(
    "should keep the state, field, and icon of a %s apart at %d px",
    async (variant, width) => {
      const s = await setup(
        { variant, stateChannel: STATE },
        { width, held: [SEQUENCE] },
      );
      const parts = [
        s.find(".pluto-table__control-state"),
        s.find(".pluto-table__control"),
        s.getByRole("button", { name: /Heater sequence/ }),
      ].map((el) => box.construct(el));
      expect(box.left(parts[0])).toBeGreaterThanOrEqual(0);
      expect(box.right(parts[0])).toBeLessThanOrEqual(box.left(parts[1]));
      expect(box.right(parts[1])).toBeLessThanOrEqual(box.left(parts[2]));
      expect(box.width(parts[1])).toBeGreaterThan(40);
    },
  );

  it("should show the focus ring of a button that the keyboard reaches", async () => {
    const s = await setup({ variant: "button" });
    const button = s.getByRole("button", { name: "Button" });
    await userEvent.keyboard("{Shift}");
    act(() => button.focus());
    const { outlineStyle, outlineColor } = getComputedStyle(button);
    expect(outlineStyle).toBe("solid");
    expect(outlineColor).toBe(resolve("var(--pluto-primary-z)"));
  });

  it("should take and return only the channel of its cell from the icon", async () => {
    const s = await setup({ variant: "button" }, { held: [SEQUENCE] });
    await click(s.getByRole("button", { name: /Heater sequence/ }));
    expect(s.control.takes).toEqual([{ channels: [COMMAND], absolute: false }]);
    await s.control.hold({ channel: COMMAND, key: SELF });
    await click(s.getByRole("button", { name: /You have control/ }));
    expect(s.control.returns).toEqual([[COMMAND]]);
  });
});

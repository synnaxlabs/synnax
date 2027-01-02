// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  connection,
  DataType,
  lineplot as lineplotClient,
  project as projectClient,
  query,
  type ranger,
  text,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import {
  bounds,
  box,
  color,
  id,
  location,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  uuid,
  type Window,
  xy,
} from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  renderHook,
  type RenderResult,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  createRef,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  Suspense,
  useEffect,
  useState,
} from "react";
import {
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

import { Aether } from "@/aether";
import type { aether } from "@/aether/aether";
import { Channel } from "@/channel";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { range } from "@/lineplot/range/aether";
import { rule } from "@/lineplot/rule/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { Ranger } from "@/ranger";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { aetherTest, createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";
import type { Viewport } from "@/viewport";
import { grid } from "@/vis/grid";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { Problem } from "@/vis/problem";
import type { render as visRender } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const LINE_COLORS = [color.construct("#00aaff"), color.construct("#ffaa00")];

const LINE: lineplotClient.Line = {
  key: "line",
  yAxis: "y1",
  yChannel: 1,
  color: { type: "fixed", value: LINE_COLORS[0] },
  strokeWidth: 2,
  aggregation: "min_max",
  detail: "medium",
};

// GLHost supplies the line GL program, as the canvas does in production.
const GLHost = ({ children }: PropsWithChildren): ReactElement => {
  const [{ path }] = Aether.use({
    type: lineTest.Host.TYPE,
    schema: lineTest.Host.stateZ,
    initialState: {},
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

const GL_REGISTRY: aether.ComponentRegistry = {
  ...lineplot.REGISTRY,
  ...range.REGISTRY,
  ...line.REGISTRY,
  [lineTest.Host.TYPE]: lineTest.Host,
};

// createGLRecorder returns a recorder whose GL context records the draws of lines.
const createGLRecorder = (): canvasTest.Recorder => {
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = canvasTest.createGL().gl;
  return recorder;
};

interface SourceProps {
  items: Haul.Item[];
  onSuccessfulDrop: (props: Haul.OnSuccessfulDropProps) => void;
}

const Source = ({ items, onSuccessfulDrop }: SourceProps): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <div
      draggable
      data-testid="source"
      onDragStart={(event) =>
        startDrag({ event, items, preview: null, onSuccessfulDrop })
      }
      onDragEnd={onDragEnd}
    />
  );
};

// What the plot reports to the view around it, and how the view focuses parts of it.
interface Problems {
  causes: Problem.Cause[];
  focus: (parts: ReadonlySet<string> | null) => void;
}

const ProblemsProbe = ({ problems }: { problems: Problems }): null => {
  const causes = Problem.useCauses();
  const [focused, setFocused] = useState<ReadonlySet<string> | null>(null);
  Problem.useFocus(focused);
  useEffect(() => {
    problems.causes = causes;
    problems.focus = setFocused;
  });
  return null;
};

const Probe = ({ plotKey }: { plotKey: string }): ReactElement => {
  const { channels } = LinePlot.useYAxis({ key: plotKey, axisKey: "y1" });
  const ranges = LinePlot.useRanges({ key: plotKey });
  const x1 = LinePlot.useXAxisChannel({ key: plotKey, axisKey: "x1" });
  const { kind } = LinePlot.useXAxis({ key: plotKey, axisKey: "x1" });
  const { undo } = LinePlot.useUndo({ key: plotKey });
  return (
    <>
      <button onClick={undo}>Undo</button>
      <div data-testid="x1">{x1}</div>
      <div data-testid="x1-kind">{kind.type}</div>
      <div data-testid="y1">{channels.join(",")}</div>
      <div data-testid="ranges">
        {ranges.map((r) => (r.variant === "key" ? r.key : "")).join(",")}
      </div>
    </>
  );
};

describe("LinePlot", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
      renderContext: canvasTest.record(),
    });
  });

  // An axis other than y1 shows only while it holds a channel, and setting its channels
  // drops the lines of the others, so that comes first.
  const storeLines = (lines: lineplotClient.Line[]): lineplotClient.Action[] => [
    ...lines
      .filter(({ yAxis }) => yAxis !== "y1")
      .map(({ yAxis, yChannel }) =>
        lineplotClient.setChannels({ axisKey: yAxis, channels: [yChannel] }),
      ),
    ...lines.map((line) => lineplotClient.setLine({ line })),
  ];

  const createPlot = async (lines: lineplotClient.Line[] = []): Promise<string> => {
    const project = await client.projects.create({ name: `lineplot_${uuid.create()}` });
    const { key } = await client.linePlots.create({
      project: project.key,
      name: "plot",
    });
    await renderHookSuspended(() => LinePlot.use({ key }), { wrapper });
    if (lines.length === 0) return key;
    const { result } = renderHook(() => LinePlot.useDispatch(), { wrapper });
    await act(async () => {
      await result.current.dispatchAsync({
        key,
        actions: storeLines(lines),
      });
    });
    return key;
  };

  // findRule returns the rule that a plot draws in the worker.
  const findRule = async (roots: aether.Root[]): Promise<rule.Rule> =>
    await waitFor(() => {
      const found = roots
        .flatMap(aetherTest.flatten)
        .find((c) => c instanceof rule.Rule);
      assert(found instanceof rule.Rule);
      return found;
    });

  const plot = (
    key: string,
    hold: boolean,
    onViewportChange: LinePlot.LinePlotProps["onViewportChange"],
  ): ReactElement => (
    <LinePlot.Scope.Provider value={key}>
      <LinePlot.LinePlot hold={hold} onViewportChange={onViewportChange} />
    </LinePlot.Scope.Provider>
  );

  const resets = (onViewportChange: ReturnType<typeof vi.fn>): number =>
    onViewportChange.mock.calls.filter(([e]) => e.mode === "zoomReset").length;

  describe("viewport", () => {
    it("should reset the viewport once when the first line is added", async () => {
      const key = await createPlot();
      const onViewportChange = vi.fn();
      render(plot(key, false, onViewportChange), { wrapper });
      const { result } = renderHook(() => LinePlot.useDispatch(), { wrapper });
      await act(async () => {
        await result.current.dispatchAsync({
          key,
          actions: [lineplotClient.setLine({ line: LINE })],
        });
      });
      await waitFor(() => expect(resets(onViewportChange)).toEqual(1));
    });

    it("should reset the viewport when the x axis changes to relative time", async () => {
      const key = await createPlot([LINE]);
      const onViewportChange = vi.fn();
      render(plot(key, false, onViewportChange), { wrapper });
      const { result } = renderHook(() => LinePlot.useDispatch(), { wrapper });
      await act(async () => {
        await result.current.dispatchAsync({
          key,
          actions: [
            lineplotClient.setXChannel({ kind: { type: "time", mode: "relative" } }),
          ],
        });
      });
      await waitFor(() => expect(resets(onViewportChange)).toEqual(1));
    });

    it("should reset the viewport once when hold is released", async () => {
      const key = await createPlot([LINE]);
      const onViewportChange = vi.fn();
      const { rerender } = render(plot(key, false, onViewportChange), { wrapper });
      rerender(plot(key, true, onViewportChange));
      rerender(plot(key, false, onViewportChange));
      await waitFor(() => expect(resets(onViewportChange)).toEqual(1));
    });

    it("should return to a zoomed view the plot was not paused in", async () => {
      const key = await createPlot([LINE]);
      const onViewportChange = vi.fn();
      const onViewport = vi.fn();
      const Wrapper = wrapper;
      const controlled = ({ children }: PropsWithChildren): ReactElement => {
        const [hold, setHold] = useState(false);
        return (
          <Wrapper>
            <LinePlot.Scope.Provider value={key}>
              <LinePlot.LinePlot
                hold={hold}
                onHold={setHold}
                onViewportChange={onViewportChange}
              >
                {children}
              </LinePlot.LinePlot>
            </LinePlot.Scope.Provider>
          </Wrapper>
        );
      };
      const { result } = renderHook(
        () => {
          LinePlot.useViewport(onViewport, "test");
          return LinePlot.useContext("test");
        },
        { wrapper: controlled },
      );
      const zoomed = box.construct({ x: 0.1, y: 0.2 }, { x: 0.9, y: 0.8 });
      act(() =>
        result.current.setViewport({
          box: zoomed,
          mode: "zoom",
          stage: "end",
          cursor: xy.ZERO,
        }),
      );
      act(() => result.current.toggleZoom("range", { lower: 0.2, upper: 0.6 }));
      act(() => result.current.toggleZoom("range", { lower: 0.2, upper: 0.6 }));
      expect(onViewport.mock.calls.at(-1)?.[0].box).toEqual(zoomed);
      expect(resets(onViewportChange)).toEqual(0);
    });
  });

  describe("text styles", () => {
    // createTextPlot creates a plot that shows its title and the label of its y axis.
    const createTextPlot = async (textStyle?: text.Ref): Promise<string> => {
      const project = await client.projects.create({ name: uniqueName("lineplot") });
      const { key } = await client.linePlots.create({
        project: project.key,
        name: "plot",
        title: { visible: true, textStyle },
        axes: { y1: { key: "y1", label: "Temperature", labelStyle: textStyle } },
      });
      return key;
    };

    const renderText = async (key: string, as: FC<PropsWithChildren> = wrapper) => {
      await renderHookSuspended(() => LinePlot.use({ key }), { wrapper: as });
      render(plot(key, false, undefined), { wrapper: as });
    };

    const expectLook = async (value: string, fontSize: string, fontWeight: string) =>
      await waitFor(() =>
        expect(screen.getByText(value).style).toMatchObject({ fontSize, fontWeight }),
      );

    it("should draw the text of a new plot in the built-in styles", async () => {
      await renderText(await createTextPlot());
      await expectLook("plot", "16px", "600");
      await expectLook("Temperature", "12px", "400");
    });

    it("should follow an edit of the style that its text points at", async () => {
      const style = await client.textStyles.create({
        name: uniqueName("style"),
        size: 20,
        weight: 700,
      });
      await renderText(await createTextPlot({ type: "named", key: style.key }));
      await expectLook("plot", "20px", "700");
      await act(
        async () =>
          await client.textStyles.dispatch(
            style.key,
            text.set({ path: ["size"], value: 31 }),
          ),
      );
      await expectLook("plot", "31px", "700");
      await expectLook("Temperature", "31px", "700");
    });

    it("should draw the built-in styles for a role with no right on them", async () => {
      const key = await createTextPlot();
      const restricted = await createTestClientWithPolicy(client, {
        name: "plots",
        objects: [lineplotClient.TYPE_RESOURCE_ID, projectClient.TYPE_RESOURCE_ID],
        actions: ["retrieve"],
      });
      await renderText(
        key,
        await createAsyncSynnaxWrapper({
          client: restricted,
          additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
          renderContext: canvasTest.record(),
        }),
      );
      await expectLook("plot", "16px", "600");
      await expectLook("Temperature", "12px", "400");
    });
  });

  describe("not editable", () => {
    let roots: aether.Root[] = [];
    beforeEach(async () => {
      roots = [];
      wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
    });

    const renderLocked = async (
      actions: lineplotClient.Action[],
    ): Promise<{ key: string; result: RenderResult }> => {
      const key = await createPlot([LINE]);
      const { result: dispatch } = renderHook(() => LinePlot.useDispatch(), {
        wrapper,
      });
      await act(async () => {
        await dispatch.current.dispatchAsync({ key, actions });
      });
      const result = render(
        <LinePlot.Scope.Provider value={key}>
          <LinePlot.LinePlot editable={false} />
        </LinePlot.Scope.Provider>,
        { wrapper },
      );
      return { key, result };
    };

    const stored = (key: string): lineplotClient.LinePlot | undefined => {
      const plot = client.linePlots.watch(key).getCached();
      return query.isLive(plot) ? plot : undefined;
    };

    const commit = (el: HTMLElement, value: string): void => {
      fireEvent.dblClick(el);
      el.innerText = value;
      fireEvent.keyDown(el, { key: "Enter" });
    };

    it.each(["x1", "y1"] as const)(
      "should show the label of the %s axis as plain text",
      async (axisKey) => {
        const { result } = await renderLocked([
          lineplotClient.setAxisLabel({ key: axisKey, label: "Old" }),
        ]);
        const label = await result.findByText("Old");
        expect(label.getAttribute("contenteditable")).toBeNull();
      },
    );

    it("should not save an edit to the label of the x axis", async () => {
      const { key, result } = await renderLocked([
        lineplotClient.setAxisLabel({ key: "x1", label: "Old" }),
      ]);
      commit(await result.findByText("Old"), "New");
      await expect(
        waitFor(() => expect(stored(key)?.axes.x1.label).toBe("New"), {
          timeout: 300,
        }),
      ).rejects.toThrow();
    });

    it("should not save an edit to the label of a rule", async () => {
      const { key, result } = await renderLocked([
        lineplotClient.setRule({
          rule: {
            key: "rule",
            label: "Old",
            axis: "y1",
            lineWidth: 1,
            lineDash: 0,
            units: "",
            position: 0.5,
          },
        }),
      ]);
      const leaf = await findRule(roots);
      act(() => leaf.setState((p) => ({ ...p, pixelPosition: 10 })));
      commit(await result.findByText("Old"), "New");
      await expect(
        waitFor(() => expect(stored(key)?.rules[0].label).toBe("New"), {
          timeout: 300,
        }),
      ).rejects.toThrow();
    });
  });

  describe("units of an axis", () => {
    const createChannel = async (unit: string): Promise<channel.Key> => {
      const ch = await client.channels.create({
        name: `units_${uuid.create().replaceAll("-", "_")}`,
        dataType: "float64",
        virtual: true,
        unit,
      });
      return ch.key;
    };

    const renderPlot = async (
      units: string[],
      {
        editable,
        rules = [],
      }: { editable?: boolean; rules?: lineplotClient.Rule[] } = {},
    ) => {
      const key = await createPlot();
      const channels = await Promise.all(units.map(createChannel));
      await client.linePlots.dispatch(key, [
        lineplotClient.setChannels({ axisKey: "y1", channels }),
        ...rules.map((rule) => lineplotClient.setRule({ rule })),
      ]);
      const result = render(
        <LinePlot.Scope.Provider value={key}>
          <LinePlot.LinePlot editable={editable} />
        </LinePlot.Scope.Provider>,
        { wrapper },
      );
      return { ...result, key };
    };

    it("should show the unit of the first channel that has one", async () => {
      const result = await renderPlot(["", "bar"]);
      expect(await result.findByRole("button", { name: "Unit bar" })).toBeTruthy();
    });

    it("should name the lines that cannot draw in the unit of the axis", async () => {
      const result = await renderPlot(["psi", "°C", ""]);
      expect(await result.findByText(/, °C, no unit/)).toBeTruthy();
    });

    it("should show the unit as text when the plot is not editable", async () => {
      const result = await renderPlot(["psi"], { editable: false });
      expect(await result.findByText("psi")).toBeTruthy();
      expect(result.queryByRole("button", { name: "Unit psi" })).toBeNull();
    });

    // renderRule renders a rule, whose own text is "of max", on an axis in units.
    const renderRule = async (units: string) => {
      const roots: aether.Root[] = [];
      wrapper = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: { ...lineplot.REGISTRY, ...range.REGISTRY },
        renderContext: canvasTest.record(),
        onRoot: (r) => roots.push(r),
      });
      const result = await renderPlot([units], {
        rules: [
          lineplotClient.ruleZ.parse({
            key: "rule",
            label: "Limit",
            axis: "y1",
            position: 0.5,
            units: "of max",
          }),
        ],
      });
      const leaf = await findRule(roots);
      act(() => leaf.setState((p) => ({ ...p, pixelPosition: 10 })));
      const tag = (await result.findByText("Limit")).closest(".pluto-rule");
      return { key: result.key, leaf, tag };
    };

    it.each([
      ["the unit of its axis", "psi", "0.500psi"],
      ["its own text on an axis with no unit", "", "0.500of max"],
    ])("should show %s after the position of a rule", async (_, units, expected) => {
      const { tag } = await renderRule(units);
      await waitFor(() => expect(tag?.textContent).toContain(expected));
    });

    it("should store the unit of the axis with a moved rule", async () => {
      const { key, leaf, tag } = await renderRule("psi");
      await waitFor(() => expect(tag?.textContent).toContain("psi"));
      act(() => leaf.setState((p) => ({ ...p, proposal: { key: 1, position: 4 } })));
      await waitFor(async () => {
        const { axes, rules } = await client.linePlots.retrieve(key);
        expect([axes.y1.units, rules[0].position]).toEqual(["psi", 4]);
      });
    });
  });

  describe("traces", () => {
    const ZERO = TimeStamp.seconds(1000);
    const RED = color.construct("#ff0000");
    const GREEN = color.construct("#00ff00");
    const window = staticWindow(new TimeRange(ZERO, ZERO.add(TimeSpan.seconds(10))));
    const RANGES: LinePlot.RangeSpec[] = [
      { key: "r1", window, label: "Range 1", color: RED, zero: ZERO },
      { key: "r2", window, color: "#00ff00", zero: ZERO },
      { key: "r3", window, label: "Rolling" },
    ];

    // Each mount of the wrapper has its own worker tree.
    let roots: aether.Root[] = [];
    beforeEach(async () => {
      roots = [];
      wrapper = await createAsyncSynnaxWrapper({
        client,
        connectionStatus: CONNECTED,
        additionalRegistry: GL_REGISTRY,
        renderContext: createGLRecorder(),
        telemFactories: [],
        onRoot: (r) => roots.push(r),
      });
    });

    const components = (): aether.Component[] => roots.flatMap(aetherTest.flatten);

    // setX sets the x1 channel and kind and then sets lines, as a change of x1 drops
    // each line whose channel is on no y axis.
    const setX = async (
      key: string,
      payload: lineplotClient.SetXChannelPayload,
      lines: lineplotClient.Line[] = [],
    ): Promise<void> => {
      const { result } = renderHook(() => LinePlot.useDispatch(), { wrapper });
      await act(async () => {
        await result.current.dispatchAsync({
          key,
          actions: [lineplotClient.setXChannel(payload), ...storeLines(lines)],
        });
      });
    };

    const setRelative = async (
      key: string,
      lines: lineplotClient.Line[] = [],
    ): Promise<void> =>
      await setX(key, { kind: { type: "time", mode: "relative" } }, lines);

    // renderTraces renders a plot of RANGES with one stored line for each label, and
    // returns its key and a function that renders the plot again with more props.
    interface TraceOptions {
      relative?: boolean;
      /** The stored label of each line. An undefined one shows its channel name. */
      labels?: (string | undefined)[];
      /** The y axis of each line. Defaults to y1. */
      axes?: lineplotClient.YAxisKey[];
      xChannel?: boolean;
    }

    const renderTraces = async (
      props: Partial<LinePlot.LinePlotProps> = {},
      {
        relative = true,
        labels = ["pressure"],
        axes = [],
        xChannel = false,
      }: TraceOptions = {},
    ): Promise<{
      key: string;
      x?: channel.Key;
      y: channel.Key[];
      problems: Problems;
      update: (next: Partial<LinePlot.LinePlotProps>) => void;
    }> => {
      const problems: Problems = { causes: [], focus: () => {} };
      const lines = await Promise.all(
        labels.map(async (label, i) => {
          const data = await newStoredChannel(client, DataType.FLOAT32);
          return {
            ...LINE,
            key: `${LINE.key}${i || ""}`,
            yAxis: axes[i] ?? LINE.yAxis,
            yChannel: data.key,
            label,
            color: { type: "fixed" as const, value: LINE_COLORS[i] },
          };
        }),
      );
      const key = await createPlot(relative || xChannel ? [] : lines);
      let x: channel.Key | undefined;
      if (relative) await setRelative(key, lines);
      else if (xChannel) {
        const ch = await newStoredChannel(client, DataType.FLOAT32);
        x = ch.key;
        await setX(key, { channel: x, kind: { type: "value" } }, lines);
      }
      const plot = (p: Partial<LinePlot.LinePlotProps>): ReactElement => (
        <Haul.Provider>
          <Source
            items={[{ type: "color", key: color.hex(GREEN) }]}
            onSuccessfulDrop={vi.fn()}
          />
          <GLHost>
            <LinePlot.Scope.Provider value={key}>
              <Problem.Provider visible editable={false}>
                <LinePlot.LinePlot ranges={RANGES} {...p} />
                <ProblemsProbe problems={problems} />
              </Problem.Provider>
            </LinePlot.Scope.Provider>
          </GLHost>
        </Haul.Provider>
      );
      const { rerender } = render(plot(props), { wrapper });
      return {
        key,
        x,
        y: lines.map(({ yChannel }) => yChannel),
        problems,
        update: (next) => rerender(plot({ ...props, ...next })),
      };
    };

    const traces = (): Map<string, line.Line> =>
      new Map(
        components()
          .filter((c): c is line.Line => c instanceof line.Line)
          .map((l) => [l.key, l]),
      );

    const trace = (key: string): line.Line => {
      const found = traces().get(key);
      if (found == null) throw new Error(`no trace ${key}`);
      return found;
    };

    it("should draw each range that has a zero from its zero, in its color", async () => {
      await renderTraces();
      await waitFor(() => expect([...traces().keys()]).toEqual(["line/r1", "line/r2"]));
      expect(trace("line/r1").state.zero).toEqual(ZERO);
      expect(trace("line/r1").state.color).toEqual(RED);
    });

    describe("colors", () => {
      const BLUE = LINE_COLORS[0];
      const ORANGE = LINE_COLORS[1];
      const [RANGE_1, RANGE_2, ROLLING] = RANGES;
      const LABELS = { labels: ["pressure", "flow"] };

      const expectColors = async (
        expected: Record<string, color.Color>,
      ): Promise<void> =>
        await waitFor(() =>
          expect(
            Object.fromEntries([...traces()].map(([k, t]) => [k, t.state.color])),
          ).toEqual(expected),
        );

      const BY_CHANNEL = { "line/r1": BLUE, "line1/r1": ORANGE };
      const BY_RANGE = {
        "line/r1": RED,
        "line/r2": GREEN,
        "line1/r1": RED,
        "line1/r2": GREEN,
      };

      it.each([
        { name: "one range", ranges: [RANGE_1] },
        { name: "one range next to a live span", ranges: [RANGE_1, ROLLING] },
      ])("should color each line by its channel with $name", async ({ ranges }) => {
        await renderTraces({ ranges }, LABELS);
        await expectColors(BY_CHANNEL);
      });

      it.each([
        { name: "two ranges", hiddenRanges: undefined },
        { name: "a hidden second range", hiddenRanges: new Set(["r2"]) },
      ])("should color each line by its range with $name", async ({ hiddenRanges }) => {
        await renderTraces({ ranges: [RANGE_1, RANGE_2], hiddenRanges }, LABELS);
        await expectColors(BY_RANGE);
      });

      it("should change the colors when a second range joins and leaves", async () => {
        const { update } = await renderTraces({ ranges: [RANGE_1] }, LABELS);
        await expectColors(BY_CHANNEL);
        update({ ranges: [RANGE_1, RANGE_2] });
        await expectColors(BY_RANGE);
        update({ ranges: [RANGE_1] });
        await expectColors(BY_CHANNEL);
      });

      // swatchOf returns the swatch of a line in the legend.
      const swatchOf = async (label: string): Promise<Element> => {
        const entry = (await screen.findByText(label)).closest(".pluto-legend-entry");
        const swatch = entry?.querySelector(".lyra-color-swatch");
        if (swatch == null) throw new Error(`${label} has no swatch`);
        return swatch;
      };

      // dropColor drops GREEN on the swatch of a line in the legend.
      const dropColor = async (label: string): Promise<void> => {
        const swatch = await swatchOf(label);
        await act(async () => {
          fireEvent.dragStart(screen.getByTestId("source"));
          fireEvent.dragOver(swatch);
          fireEvent.drop(swatch);
        });
      };

      it("should set the color of the stored line from its swatch with one range", async () => {
        const { update } = await renderTraces({ ranges: [RANGE_1] }, LABELS);
        await dropColor("flow");
        await expectColors({ "line/r1": BLUE, "line1/r1": GREEN });
        update({ ranges: [RANGE_1, RANGE_2] });
        await expectColors(BY_RANGE);
      });

      it("should set the color of a line from its swatch on an absolute axis", async () => {
        await renderTraces({ ranges: [RANGE_1] }, { ...LABELS, relative: false });
        await dropColor("flow");
        await expectColors({ line: BLUE, line1: GREEN });
      });

      it("should keep the color of a line when the plot is not editable", async () => {
        const { update } = await renderTraces(
          { ranges: [RANGE_1], editable: false },
          LABELS,
        );
        await dropColor("flow");
        await expectColors(BY_CHANNEL);
        // The same drop takes effect once the plot is editable.
        update({ editable: true });
        await dropColor("flow");
        await expectColors({ "line/r1": BLUE, "line1/r1": GREEN });
      });

      it("should offer no edit of a line when the plot is not editable", async () => {
        const { update } = await renderTraces(
          { ranges: [RANGE_1], editable: false },
          LABELS,
        );
        const picker = async () =>
          (await swatchOf("flow")).getAttribute("aria-haspopup");
        const label = () => screen.getByText("flow").getAttribute("contenteditable");
        expect(await picker()).toBeNull();
        expect(label()).toBeNull();
        update({ editable: true });
        expect(await picker()).toBe("dialog");
        expect(label()).toBe("false");
      });
    });

    it("should draw a line with no x channel against the time of its y", async () => {
      await renderTraces();
      const { x, y } = await waitFor(() => trace("line/r1").state);
      expect(x).toEqual(telem.timeOf(y.props));
    });

    it("should draw a line with an x channel against the data of that channel", async () => {
      const { x } = await renderTraces({}, { relative: false, xChannel: true });
      const { x: xTelem, y } = await waitFor(() => trace("line").state);
      expect(xTelem).not.toEqual(telem.timeOf(y.props));
      expect(xTelem.props).toMatchObject({ channel: x, xChannel: x });
    });

    it("should group the traces of a stored line on an absolute axis", async () => {
      await renderTraces({}, { relative: false });
      await waitFor(() => expect(traces().size).toBe(3));
      [...traces().values()].forEach((t) => expect(t.state.group).toEqual("line"));
    });

    it("should name a range that has no label by its key", async () => {
      await renderTraces();
      expect(await screen.findByText("r2")).toBeDefined();
      expect(trace("line/r2").state.tooltipLabel).toEqual("r2");
    });

    it.each([
      ["a hidden range", { hiddenRanges: new Set(["r1"]) }],
      ["a hidden line of a range", { hiddenTraces: new Set(["line/r1"]) }],
    ])("should hide the trace of %s", async (_, props) => {
      await renderTraces(props);
      await waitFor(() => expect(trace("line/r1").state.visible).toBe(false));
      expect(trace("line/r2").state.visible).toBe(true);
    });

    it("should raise a hovered range and dim the others", async () => {
      await renderTraces();
      fireEvent.pointerEnter(await screen.findByText("Range 1"));
      await waitFor(() => expect(trace("line/r1").state.raised).toBe(true));
      expect(trace("line/r1").state.opacity).toEqual(1);
      expect(trace("line/r2").state.opacity).toEqual(0.25);
      expect(trace("line/r2").state.raised).toBe(false);
    });

    describe("hover of a channel", () => {
      const LABELS = { labels: ["pressure", "flow"] };
      const [RANGE_1, RANGE_2, ROLLING] = RANGES;

      const expectHover = async (raised: string[], dimmed: string[]): Promise<void> =>
        await waitFor(() => {
          const states = [...traces()].map(([key, { state }]) => ({ key, ...state }));
          expect(states.filter((s) => s.raised).map((s) => s.key)).toEqual(raised);
          expect(states.filter((s) => s.opacity === 0.25).map((s) => s.key)).toEqual(
            dimmed,
          );
          expect(states.filter((s) => s.opacity === 1)).toHaveLength(
            states.length - dimmed.length,
          );
        });

      it.each([
        { name: "one range", ranges: [RANGE_1] },
        { name: "one range next to a live span", ranges: [RANGE_1, ROLLING] },
      ])("should dim the other channels with $name, until it ends", async (props) => {
        await renderTraces({ ranges: props.ranges }, LABELS);
        const label = await screen.findByText("pressure");
        fireEvent.pointerEnter(label);
        await expectHover(["line/r1"], ["line1/r1"]);
        fireEvent.pointerLeave(label);
        await expectHover([], []);
      });

      it("should dim no channel on the hover of the name of one range", async () => {
        await renderTraces({ ranges: [RANGE_1] }, LABELS);
        fireEvent.pointerEnter(await screen.findByText("Range 1"));
        await expectHover(["line/r1", "line1/r1"], []);
      });

      it.each([
        { name: "two ranges", hiddenRanges: undefined },
        { name: "a hidden second range", hiddenRanges: new Set(["r2"]) },
      ])("should dim only the other range with $name", async ({ hiddenRanges }) => {
        await renderTraces({ ranges: [RANGE_1, RANGE_2], hiddenRanges }, LABELS);
        const [label] = await screen.findAllByText("pressure");
        fireEvent.pointerEnter(label);
        await expectHover(["line/r1"], ["line/r2", "line1/r2"]);
        fireEvent.pointerLeave(label);
        await expectHover([], []);
      });
    });

    it("should raise a hovered line and dim the others on an absolute axis", async () => {
      await renderTraces({}, { relative: false, labels: ["pressure", "flow"] });
      fireEvent.pointerEnter(await screen.findByText("pressure"));
      await waitFor(() => expect(trace("line").state.raised).toBe(true));
      expect(trace("line").state.opacity).toEqual(1);
      expect(trace("line1").state.opacity).toEqual(0.25);
      expect(trace("line1").state.raised).toBe(false);
    });

    it.each([
      {
        name: "a hidden range",
        props: { hiddenRanges: new Set(["r1"]) },
        options: {},
        from: "r2",
        to: "Range 1",
      },
      {
        name: "a range with no zero",
        props: { ranges: [RANGES[0], { ...RANGES[2], color: "#0000ff" }] },
        options: {},
        from: "Range 1",
        to: "Rolling",
      },
      {
        name: "a hidden line on an absolute axis",
        props: { hiddenLines: new Set(["line1"]) },
        options: { relative: false, labels: ["pressure", "flow"] },
        from: "pressure",
        to: "flow",
      },
    ])(
      "should dim no line on the hover of $name",
      async ({ props, options, from, to }) => {
        await renderTraces(props, options);
        fireEvent.pointerEnter(await screen.findByText(from));
        await waitFor(() =>
          expect([...traces().values()].some((t) => t.state.raised)).toBe(true),
        );
        fireEvent.pointerEnter(screen.getByText(to));
        await waitFor(() => {
          for (const t of traces().values()) {
            expect(t.state.opacity).toEqual(1);
            expect(t.state.raised).toBe(false);
          }
        });
      },
    );

    it("should rename the stored line from the entry of one range", async () => {
      await renderTraces();
      const [label] = await screen.findAllByText("pressure");
      fireEvent.dblClick(label);
      label.innerText = "flow";
      fireEvent.keyDown(label, { key: "Enter" });
      await waitFor(() => expect(trace("line/r2").state.label).toEqual("flow"));
    });

    describe("lines that lost data", () => {
      const LABELS = ["pressure", "flow"];
      const ABSOLUTE = { relative: false, labels: LABELS };
      const RUNNING: LinePlot.RangeSpec[] = ["r1", "r2"].map((key) => ({
        key,
        label: `Range ${key}`,
        window: staticWindow(new TimeRange(ZERO, TimeStamp.MAX)),
        zero: ZERO,
      }));

      // Has the source of a trace tell the next sweep what the trace lost.
      const lose = (key: string, lost: Partial<line.Lost>): void => {
        vi.spyOn(trace(key), "findLost").mockReturnValue({ ...line.NOT_LOST, ...lost });
      };

      const entryOf = (key: string): HTMLElement => {
        const el = document.querySelector<HTMLElement>(
          `.pluto-legend-entry[data-menu-key="${key}"]`,
        );
        assert(el != null, `no legend entry ${key}`);
        return el;
      };

      const clocks = (): string[] =>
        [...document.querySelectorAll<HTMLElement>(".pluto-legend-entry")]
          .filter((el) => el.querySelector('[role="img"]') != null)
          .map((el) => el.dataset.menuKey ?? "");

      const badge = (key: string): string | null | undefined =>
        entryOf(key).querySelector('[role="img"]')?.getAttribute("aria-label");

      const partsOf = ({ causes }: Problems): string[] =>
        causes.flatMap(({ parts }) => parts.map(({ key }) => key));

      const opacities = (): Record<string, number> =>
        Object.fromEntries(
          [...traces()].map(([key, { state }]) => [key, state.opacity]),
        );

      const faded = (): string[] =>
        [...document.querySelectorAll<HTMLElement>(".pluto-legend-entry--faded")].map(
          (el) => el.dataset.menuKey ?? "",
        );

      it("should show a clock in the entry of a line that stopped, until it sends", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        lose("line", { y: "stale" });
        await waitFor(() => expect(badge("line")).toBe("Stale"));
        expect(clocks()).toEqual(["line"]);
        await waitFor(() => expect(problems.causes).toHaveLength(1));
        expect(problems.causes[0].kind).toBe("stale");
        expect(problems.causes[0].parts.map(({ name }) => name)).toEqual(["pressure"]);
        lose("line", {});
        await waitFor(() => expect(clocks()).toEqual([]));
        await waitFor(() => expect(problems.causes).toEqual([]));
      });

      it("should show the loss of a later range in the one entry of the line", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        vi.spyOn(trace("line"), "findLost").mockReturnValue(null);
        lose("line/2", { y: "stale" });
        await waitFor(() => expect(clocks()).toEqual(["line"]));
        await waitFor(() => expect(partsOf(problems)).toEqual(["line"]));
      });

      it("should count a line in two ranges that run once", async () => {
        const { problems } = await renderTraces({ ranges: RUNNING });
        await screen.findAllByText("pressure");
        lose("line/r1", { y: "stale" });
        lose("line/r2", { y: "stale" });
        await waitFor(() => expect(clocks()).toEqual(["line/r1", "line/r2"]));
        await waitFor(() => expect(partsOf(problems)).toEqual(["line/r1", "line/r2"]));
        expect(problems.causes.map(Problem.countParts)).toEqual([1]);
      });

      it("should show the clock only on the range that runs", async () => {
        await renderTraces({ ranges: RUNNING });
        await screen.findAllByText("pressure");
        lose("line/r2", { y: "stale" });
        await waitFor(() => expect(clocks()).toEqual(["line/r2"]));
      });

      it("should wait a second before it says that a channel never sent", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        lose("line", { y: "missing" });
        await waitFor(() => expect(trace("line").state.lost.y).toBe("missing"));
        expect(clocks()).toEqual([]);
        await waitFor(() => expect(badge("line")).toBe("Unknown"), { timeout: 3000 });
        await waitFor(() => expect(problems.causes[0]?.message).toBe("No data yet"));
      });

      it("should show the badge of a line whose samples cannot load", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        lose("line", { y: "unreadable" });
        await waitFor(() => expect(badge("line")).toBe("Unknown"));
        await waitFor(() =>
          expect(problems.causes[0]?.message).toBe("Failed to load channel"),
        );
      });

      it("should count a deleted channel, and show no badge for it", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        lose("line", { y: "deleted" });
        await waitFor(() => expect(problems.causes).toHaveLength(1));
        expect(problems.causes[0]).toMatchObject({
          message: "Deleted channel",
          description: "Pick another channel.",
        });
        expect(clocks()).toEqual([]);
      });

      it.each([
        ["absolute time", "two y axes", false, ["line", "line1"], "Y1"],
        ["relative time", "two y axes", true, ["line/r1", "line1/r1"], "Y1"],
        ["absolute time", "one y axis", false, ["line", "line1"], ""],
        ["relative time", "one y axis", true, ["line/r1", "line1/r1"], ""],
      ])(
        "should name the lines of deleted channels as the legend does in %s with %s",
        async (_, __, relative, keys, unnamed) => {
          const labels = [undefined, "flow"];
          const axes: lineplotClient.YAxisKey[] = ["y1", unnamed === "" ? "y1" : "y2"];
          const { y, problems } = await renderTraces({}, { relative, labels, axes });
          await client.channels.delete(y);
          await screen.findAllByText("Deleted channel");
          keys.forEach((key) => lose(key, { y: "deleted" }));
          await waitFor(() =>
            expect(problems.causes[0]?.parts.map(({ name }) => name)).toEqual([
              unnamed,
              "flow",
            ]),
          );
        },
      );

      it("should name the x channel when that one stopped", async () => {
        const { x, y, problems } = await renderTraces(
          {},
          { relative: false, xChannel: true },
        );
        assert(x != null);
        // Only a task that writes the x channel can explain its loss. The task has no
        // rack, so no Driver starts it.
        const writer = await client.tasks.create({
          name: `Sensors ${id.create()}`,
          type: "labjack_read",
          config: {
            channels: [{ type: "analog", key: "0", channel: x, port: "AIN0" }],
          },
        });
        await screen.findByText("pressure");
        expect(trace("line").state.spacing.x?.props).toEqual({ channel: x });
        expect(trace("line").state.spacing.y?.props).toEqual({ channel: y[0] });
        lose("line", { x: "stale" });
        await waitFor(() => expect(clocks()).toEqual(["line"]));
        await waitFor(() => expect(problems.causes[0]?.source).toBe(writer.name));
      });

      it("should not watch the time of a line with no x channel", async () => {
        await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        expect(trace("line").state.spacing.x).toBeUndefined();
      });

      it("should keep the clock while the page restyles the line", async () => {
        const { update } = await renderTraces({}, ABSOLUTE);
        const other = await screen.findByText("flow");
        lose("line", { y: "stale" });
        await waitFor(() => expect(clocks()).toEqual(["line"]));
        const reported: line.Lost[] = [];
        const report = trace("line").reportLost.bind(trace("line"));
        vi.spyOn(trace("line"), "reportLost").mockImplementation((lost) => {
          reported.push(trace("line").state.lost);
          report(lost);
        });
        fireEvent.pointerEnter(other);
        await waitFor(() => expect(trace("line").state.opacity).toBe(0.25));
        update({ hiddenLines: new Set(["line1"]) });
        await waitFor(() => expect(trace("line1").state.visible).toBe(false));
        await waitFor(() => expect(reported.length).toBeGreaterThan(1));
        // Each sweep finds the loss that the one before it reported.
        expect(reported.every(({ y }) => y === "stale")).toBe(true);
        expect(clocks()).toEqual(["line"]);
      });

      it("should fade the other lines and their entries, and bring them back", async () => {
        const { problems } = await renderTraces({}, ABSOLUTE);
        await screen.findByText("pressure");
        act(() => problems.focus(new Set(["line"])));
        await waitFor(() => expect(opacities().line1).toBe(0.25));
        expect(opacities()).toEqual({
          line: 1,
          "line/1": 1,
          "line/2": 1,
          line1: 0.25,
          "line1/1": 0.25,
          "line1/2": 0.25,
        });
        expect(faded()).toEqual(["line1"]);
        expect(trace("line").state.raised).toBe(false);
        act(() => problems.focus(null));
        await waitFor(() => expect(opacities().line1).toBe(1));
        expect(faded()).toEqual([]);
      });

      it("should keep each range of a focused line bright", async () => {
        const { problems } = await renderTraces({}, { labels: LABELS });
        await screen.findAllByText("pressure");
        act(() => problems.focus(new Set(["line/r2"])));
        await waitFor(() => expect(opacities()["line1/r1"]).toBe(0.25));
        expect(opacities()).toEqual({
          "line/r1": 1,
          "line/r2": 1,
          "line1/r1": 0.25,
          "line1/r2": 0.25,
        });
        expect(faded()).toEqual(expect.arrayContaining(["line1/r1", "line1/r2"]));
        expect(faded()).not.toContain("line/r1");
      });
    });

    const hover = async (key: string): Promise<void> => {
      const leaf = await waitFor(() => {
        const found = components().find((c) => c instanceof tooltip.Tooltip);
        if (!(found instanceof tooltip.Tooltip)) throw new Error("no tooltip");
        return found;
      });
      leaf.setState((p) => ({ ...p, hovered: { key, x: 1.5e9 } }));
    };

    it("should report the hovered line with the time of its value", async () => {
      const onHoveredChange = vi.fn();
      await renderTraces({ onHoveredChange });
      await hover("line/r1");
      await waitFor(() =>
        expect(onHoveredChange).toHaveBeenLastCalledWith({
          line: "line",
          range: "r1",
          time: ZERO.add(TimeSpan.milliseconds(1500)),
        }),
      );
    });

    it("should report no hovered line once the tooltip turns off", async () => {
      const onHoveredChange = vi.fn();
      const { update } = await renderTraces({ onHoveredChange });
      await hover("line/r1");
      await waitFor(() =>
        expect(onHoveredChange).toHaveBeenLastCalledWith(
          expect.objectContaining({ range: "r1" }),
        ),
      );
      update({ enableTooltip: false });
      await waitFor(() => expect(onHoveredChange).toHaveBeenLastCalledWith(null));
    });

    it("should report no ranges once the x axis turns relative", async () => {
      const onHasAnnotationsChange = vi.fn();
      const { key } = await renderTraces(
        { rangeProviderProps: { onHasAnnotationsChange } },
        { relative: false },
      );
      // The test plot draws no strip, so the spec sets the count that a draw sets.
      const [provider] = components().filter(
        (c): c is range.Provider => c instanceof range.Provider,
      );
      act(() => provider.setState((s) => ({ ...s, count: 1 })));
      await waitFor(() =>
        expect(onHasAnnotationsChange).toHaveBeenLastCalledWith(true),
      );
      await setRelative(key);
      await waitFor(() =>
        expect(onHasAnnotationsChange).toHaveBeenLastCalledWith(false),
      );
    });

    it("should send the pointer over the strip to its provider", async () => {
      // A relative x axis shows no strip. The strip sends its pointer with no tool on
      // the viewport.
      await renderTraces({ enableTooltip: false }, { relative: false });
      // Each render with the wrapper mounts a root of its own.
      const plotRoot = roots.find((r) =>
        aetherTest.flatten(r).some((c) => c instanceof range.Provider),
      );
      assert(plotRoot != null);
      const [provider] = aetherTest
        .flatten(plotRoot)
        .filter((c): c is range.Provider => c instanceof range.Provider);
      const [{ pointer }] = aetherTest
        .flatten(plotRoot)
        .filter(
          (c): c is canvasTest.RenderProvider => c instanceof canvasTest.RenderProvider,
        );
      const strip = document.querySelector(".pluto-lineplot-range-provider");
      assert(strip != null);
      fireEvent.pointerMove(strip, { clientX: 40, clientY: 10 });
      await waitFor(() => expect(pointer.value.target?.at(-1)).toBe(provider.key));
      expect(pointer.value.position).toEqual({ x: 40, y: 10 });
      fireEvent.pointerLeave(strip);
      await waitFor(() => expect(pointer.value.target).toBeNull());
    });

    const plotPointer = (): {
      pointer: visRender.PointerContext;
      viewport: Element;
    } => {
      const plotRoot = roots.find((r) =>
        aetherTest.flatten(r).some((c) => c instanceof lineplot.LinePlot),
      );
      assert(plotRoot != null);
      const [{ pointer }] = aetherTest
        .flatten(plotRoot)
        .filter(
          (c): c is canvasTest.RenderProvider => c instanceof canvasTest.RenderProvider,
        );
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      return { pointer, viewport };
    };

    it("should not send the pointer over the plot while no tool reads it", async () => {
      const { update } = await renderTraces({ enableTooltip: false });
      const { pointer, viewport } = plotPointer();
      const sent: Array<{ x: number; y: number }> = [];
      pointer.onChange(({ position, target }) => {
        if (target != null && position != null) sent.push(position);
      });
      fireEvent.pointerMove(viewport, { clientX: 40, clientY: 10 });
      await act(async () => await new Promise(requestAnimationFrame));
      update({ enableTooltip: true });
      fireEvent.pointerMove(viewport, { clientX: 60, clientY: 20 });
      await waitFor(() => expect(pointer.value.target).not.toBeNull());
      // Moves reach the worker in order, so a sent first move would land first.
      expect(sent).toEqual([{ x: 60, y: 20 }]);
    });

    it("should clear the pointer when the last tool that reads it turns off", async () => {
      const { update } = await renderTraces();
      const { pointer, viewport } = plotPointer();
      fireEvent.pointerMove(viewport, { clientX: 40, clientY: 10 });
      await waitFor(() => expect(pointer.value.target).not.toBeNull());
      update({ enableTooltip: false });
      await waitFor(() => expect(pointer.value.target).toBeNull());
    });
  });

  describe("loading message", () => {
    const renderMessage = async (windows: Window[]): Promise<string | undefined> => {
      const key = await createPlot();
      const Wrapper = wrapper;
      const plotted = ({ children }: PropsWithChildren): ReactElement => (
        <Wrapper>
          <LinePlot.Scope.Provider value={key}>
            <LinePlot.LinePlot
              ranges={windows.map((window, i) => ({ key: String(i), window }))}
            >
              {children}
            </LinePlot.LinePlot>
          </LinePlot.Scope.Provider>
        </Wrapper>
      );
      const { result } = renderHook(() => LinePlot.useFetchContext("test"), {
        wrapper: plotted,
      });
      return result.current.loadingMessage;
    };

    it("should count the time a running range has run", async () => {
      const start = TimeStamp.now().sub(TimeSpan.hours(2));
      const window = staticWindow(new TimeRange(start, TimeStamp.MAX));
      expect(await renderMessage([window])).toEqual("Fetching 2h of data");
    });

    it("should have no message for a range that has not started", async () => {
      const window = staticWindow(new TimeRange(TimeStamp.MAX, TimeStamp.MAX));
      expect(await renderMessage([window])).toBeUndefined();
    });
  });

  describe("toggleZoom", () => {
    const OUTER = { lower: 0.2, upper: 0.6 };
    const INNER = { lower: 0.3, upper: 0.4 };
    // Rooted at the bottom left, like the box.DECIMAL that a zoom reset installs.
    const OUTER_VIEW = {
      one: { x: 0.2, y: 0 },
      two: { x: 0.6, y: 1 },
      root: location.BOTTOM_LEFT,
    };

    const renderFrame = () => {
      const onViewport = vi.fn();
      const onHold = vi.fn();
      const sync = vi.fn();
      const onZoomedChange = vi.fn();
      const viewportRef = { current: { reset: vi.fn(), sync } };
      const ref = createRef<LinePlot.FrameRef>();
      const Wrapper = wrapper;
      const frame = ({ children }: PropsWithChildren): ReactElement => (
        <Wrapper>
          <LinePlot.Frame
            ref={ref}
            onHold={onHold}
            viewportRef={viewportRef}
            onZoomedChange={onZoomedChange}
          >
            {children}
          </LinePlot.Frame>
        </Wrapper>
      );
      const { result } = renderHook(
        () => {
          LinePlot.useViewport(onViewport, "test");
          return LinePlot.useContext("test");
        },
        { wrapper: frame },
      );
      const view = (): box.Box => onViewport.mock.calls.at(-1)?.[0].box;
      const held = (): boolean => onHold.mock.calls.at(-1)?.[0];
      return { result, view, held, sync, ref, onZoomedChange };
    };

    it("should zoom to the target and pause the plot", () => {
      const { result, view, held } = renderFrame();
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(view()).toEqual(OUTER_VIEW);
      expect(held()).toBe(true);
    });

    it("should return to the previous view on a second call with the same key", () => {
      const { result, view, held } = renderFrame();
      act(() => result.current.toggleZoom("outer", OUTER));
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(view()).toEqual(box.DECIMAL);
      expect(held()).toBe(false);
    });

    it("should move the viewport to each view it sets", () => {
      const { result, sync } = renderFrame();
      act(() => result.current.toggleZoom("outer", OUTER));
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(sync.mock.calls).toEqual([
        [OUTER_VIEW, box.ZERO],
        [box.DECIMAL, box.ZERO],
      ]);
    });

    it("should keep the mask over the selection in each view it sets", () => {
      const { result, sync } = renderFrame();
      const selection = box.construct({ x: 0.3, y: 0 }, { x: 0.4, y: 1 });
      act(() =>
        result.current.setViewport({
          box: selection,
          mode: "select",
          stage: "end",
          cursor: xy.ZERO,
        }),
      );
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(sync).toHaveBeenCalledWith(OUTER_VIEW, selection);
    });

    it("should return one level per call for nested zooms", () => {
      const { result, view, held } = renderFrame();
      act(() => result.current.toggleZoom("outer", OUTER));
      act(() => result.current.toggleZoom("inner", INNER));
      act(() => result.current.toggleZoom("inner", INNER));
      expect(view()).toEqual(OUTER_VIEW);
      expect(held()).toBe(true);
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(view()).toEqual(box.DECIMAL);
      expect(held()).toBe(false);
    });

    it("should report the key of the zoom that the view shows", () => {
      const { result } = renderFrame();
      expect(result.current.zoomedKey).toBeNull();
      act(() => result.current.toggleZoom("outer", OUTER));
      act(() => result.current.toggleZoom("inner", INNER));
      expect(result.current.zoomedKey).toBe("inner");
      act(() => result.current.toggleZoom("inner", INNER));
      expect(result.current.zoomedKey).toBe("outer");
      act(() =>
        result.current.setViewport({
          box: box.DECIMAL,
          mode: "pan",
          stage: "end",
          cursor: xy.ZERO,
        }),
      );
      expect(result.current.zoomedKey).toBeNull();
    });

    it("should zoom from its ref and report each zoomed key", () => {
      const { ref, view, onZoomedChange } = renderFrame();
      act(() => ref.current?.toggleZoom("outer", OUTER));
      expect(view()).toEqual(OUTER_VIEW);
      expect(onZoomedChange).toHaveBeenLastCalledWith("outer");
      act(() => ref.current?.toggleZoom("outer", OUTER));
      expect(onZoomedChange).toHaveBeenLastCalledWith(null);
    });

    it("should zoom in again when the view changes between calls", () => {
      const { result, view } = renderFrame();
      const panned = box.construct({ x: 0.25, y: 0 }, { x: 0.65, y: 1 });
      act(() => result.current.toggleZoom("outer", OUTER));
      act(() =>
        result.current.setViewport({
          box: panned,
          mode: "pan",
          stage: "end",
          cursor: xy.ZERO,
        }),
      );
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(view()).toEqual(OUTER_VIEW);
      act(() => result.current.toggleZoom("outer", OUTER));
      expect(view()).toEqual(panned);
    });
  });

  describe("breaks", () => {
    const MINUTE = Number(TimeSpan.MINUTE.valueOf());
    const DAY = Number(TimeSpan.DAY.valueOf());
    // The gap starts a margin of 5% of the first line after its end.
    const GAP = MINUTE * 1.05;
    const CONTAINER = box.construct(0, 0, 1000, 500);
    // Rooted at the bottom left, like the box.DECIMAL that a zoom reset installs.
    const decimal = (lower: number, upper: number): box.Box => ({
      one: { x: lower, y: 0 },
      two: { x: upper, y: 1 },
      root: location.BOTTOM_LEFT,
    });
    const positions = (lower: number, upper: number): lineplot.PersistedView => ({
      variant: "position",
      x: { lower, upper },
      y: { lower: 0, upper: 1 },
    });
    const PANNED = decimal(0.1, 0.9);
    const SELECTION = box.construct({ x: 0.1, y: 0.2 }, { x: 0.2, y: 0.4 });

    const pan = (b: box.Box): Viewport.UseEvent => ({
      box: b,
      mode: "pan",
      stage: "end",
      cursor: xy.ZERO,
    });
    const select = (b: box.Box): Viewport.UseEvent => ({
      box: b,
      mode: "select",
      stage: "end",
      cursor: xy.ZERO,
    });
    const ZOOM_RESET: Viewport.UseEvent = {
      box: box.DECIMAL,
      mode: "zoomReset",
      stage: "start",
      cursor: xy.ZERO,
    };

    // Positions across the home view hold times to well under a microsecond.
    const expectSameTimes = (actual: bounds.Bounds, expected: bounds.Bounds): void => {
      expect(actual.lower).toBeCloseTo(expected.lower, -3);
      expect(actual.upper).toBeCloseTo(expected.upper, -3);
    };

    let roots: aether.Root[] = [];
    let recorder: canvasTest.Recorder;
    beforeEach(async () => {
      roots = [];
      recorder = createGLRecorder();
      wrapper = await createAsyncSynnaxWrapper({
        client: null,
        additionalRegistry: GL_REGISTRY,
        renderContext: recorder,
        telemFactories: [new telemTest.TestFactory()],
        onRoot: (r) => roots.push(r),
      });
    });
    afterEach(() => {
      vi.restoreAllMocks();
    });

    interface FrameOptions {
      initialOpenBreaks?: number[];
      breaksHidden?: boolean;
      tracksPointer?: boolean;
      x1?: { label?: string; children?: ReactNode };
      /** Returns more children of the frame, such as a viewport or a second x axis. */
      extra?: () => ReactNode;
    }

    const CLICK: Viewport.UseEvent = {
      box: box.DECIMAL,
      mode: "click",
      stage: "end",
      cursor: xy.ZERO,
    };

    // renderFrame renders a frame whose x1 holds two minutes of data a day apart, with
    // a break between them at the middle of the plot.
    const renderFrame = async ({
      initialOpenBreaks = [],
      breaksHidden = false,
      tracksPointer = true,
      x1 = {},
      extra = () => null,
    }: FrameOptions = {}) => {
      const getBreakChange = vi.spyOn(lineplot.LinePlot.prototype, "getBreakChange");
      const onViewport = vi.fn();
      const onViewportChange = vi.fn();
      const onBreakCountsChange = vi.fn();
      const onOpenBreaksChange = vi.fn<(change: LinePlot.OpenBreaksChange) => void>();
      const sync = vi.fn<(view: box.Box, selection?: box.Box) => void>();
      const viewportRef = { current: { reset: vi.fn(), sync } };
      const ref = createRef<LinePlot.FrameRef>();
      const lines = [0, DAY].map((start) => ({
        x: telemTest.seriesSpec([start, start + MINUTE]),
        y: telemTest.seriesSpec([0, 1]),
      }));
      const Wrapper = wrapper;
      const frame = ({ children }: PropsWithChildren): ReactElement => (
        <Wrapper>
          <GLHost>
            <LinePlot.Frame
              ref={ref}
              viewportRef={viewportRef}
              onViewportChange={onViewportChange}
              onBreakCountsChange={onBreakCountsChange}
              breaksHidden={breaksHidden}
              tracksPointer={tracksPointer}
              initialOpenBreaks={initialOpenBreaks}
              onOpenBreaksChange={onOpenBreaksChange}
            >
              <LinePlot.XAxis
                axisKey="x1"
                location="bottom"
                type="time"
                label={x1.label}
              >
                <LinePlot.YAxis axisKey="y1" location="left">
                  {lines.map(({ x, y }, i) => (
                    <LinePlot.Line
                      key={i}
                      aetherKey={`line-${i}`}
                      legendGroup="lines"
                      color="#ff0000"
                      x={x}
                      y={y}
                    />
                  ))}
                </LinePlot.YAxis>
                {x1.children}
              </LinePlot.XAxis>
              {extra()}
              {children}
            </LinePlot.Frame>
          </GLHost>
        </Wrapper>
      );
      const { result, rerender } = renderHook(
        () => {
          LinePlot.useViewport(onViewport, "test");
          return LinePlot.useContext("test");
        },
        { wrapper: frame },
      );
      const plot = await waitFor(() => {
        const found = roots
          .flatMap(aetherTest.flatten)
          .find((c): c is lineplot.LinePlot => c instanceof lineplot.LinePlot);
        if (found == null) throw new Error("no plot");
        return found;
      });
      // jsdom lays out no element, so the plot takes its size from the spec.
      act(() => plot.setState((p) => ({ ...p, container: CONTAINER })));
      act(() => recorder.renderLast(lineplot.LinePlot.TYPE));
      await waitFor(() => expect(onBreakCountsChange).toHaveBeenCalled());
      const view = (): box.Box => onViewport.mock.lastCall?.[0].box;
      // seamX returns the x on the canvas of the seam of x1 in the home view.
      const seamX = (): number => {
        const region = grid.visualizationBox(plot.state.tracks, plot.state.container);
        const [seam] = plot.getSeams();
        if (seam == null) throw new Error("x1 has no seam");
        return box.left(region) + seam * box.width(region);
      };
      const [{ pointer }] = roots
        .flatMap(aetherTest.flatten)
        .filter(
          (c): c is canvasTest.RenderProvider => c instanceof canvasTest.RenderProvider,
        );
      // hover moves the pointer over el to position on the canvas, and draws the frame
      // that the move asks for.
      const hover = async (el: Element, position: xy.XY): Promise<void> => {
        fireEvent.pointerMove(el, { clientX: position.x, clientY: position.y });
        await waitFor(() => expect(pointer.value.position).toEqual(position));
        act(() => recorder.renderLast(lineplot.LinePlot.TYPE));
      };
      // press presses el at position on the canvas, by default with the left button of
      // the primary pointer. jsdom lays out no element, so the press can land there
      // whatever el is.
      const press = (el: Element, position: xy.XY, init: PointerEventInit = {}) => {
        fireEvent.pointerDown(el, {
          pointerId: 1,
          isPrimary: true,
          button: 0,
          clientX: position.x,
          clientY: position.y,
          ...init,
        });
      };
      // pressSeam presses el at the closed break of x1 in the middle of the plot.
      const pressSeam = (el: Element): void => {
        const region = grid.visualizationBox(plot.state.tracks, plot.state.container);
        press(el, { x: seamX(), y: box.center(region).y });
      };
      // ticksY returns the y on the canvas of the middle of the ticks of x1, and of its
      // label.
      const ticksY = (): { ticks: number; label: number } => {
        const x1Axis = roots
          .flatMap(aetherTest.flatten)
          .find(
            (c): c is lineplot.XAxis =>
              c instanceof lineplot.XAxis && c.state.axisKey === "x1",
          );
        if (x1Axis == null) throw new Error("no x1");
        const key = `${lineplot.XAxis.TYPE}-${x1Axis.key}`;
        const { tracks, container } = plot.state;
        const { ticks, size } = tracks[key];
        const { y } = grid.position(key, tracks, container);
        return { ticks: y + ticks / 2, label: y + (ticks + size) / 2 };
      };
      // times returns the times of x1 that b, a box across the home view, holds.
      const times = async (b: box.Box): Promise<bounds.Bounds> => {
        const xBounds = await ref.current?.getXBounds(box.xBounds(b));
        if (xBounds == null) throw new Error("no frame");
        return xBounds.x1;
      };
      const root = document.querySelector(".pluto-line-plot");
      assert(root != null);
      // clickSeam presses the plot at the closed break of x1 and clicks it, and waits
      // for the break to open. The plot answers presses in order, and a break change
      // runs after each change before it, so each click before it has acted.
      const clickSeam = async (): Promise<void> => {
        pressSeam(root);
        act(() => result.current.setViewport(CLICK));
        await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      };
      const actions = (): lineplot.BreakAction[] =>
        getBreakChange.mock.calls.map(([req]) => req.action);
      const reported = (): LinePlot.OpenBreaksChange | undefined =>
        onOpenBreaksChange.mock.lastCall?.[0];
      return {
        result,
        rerender,
        ref,
        plot,
        getBreakChange,
        onViewport,
        onViewportChange,
        onBreakCountsChange,
        onOpenBreaksChange,
        sync,
        view,
        seamX,
        pointer,
        hover,
        root,
        press,
        pressSeam,
        ticksY,
        times,
        clickSeam,
        actions,
        reported,
      };
    };

    it("should mount with the open breaks it is given", async () => {
      const { plot, onBreakCountsChange } = await renderFrame({
        initialOpenBreaks: [GAP],
      });
      expect(plot.state.openBreaks).toEqual([GAP]);
      expect(onBreakCountsChange).toHaveBeenLastCalledWith({ open: 1, closed: 0 });
    });

    it("should keep its first open breaks through its first view", async () => {
      const { result, actions, reported } = await renderFrame({
        initialOpenBreaks: [GAP],
        extra: () => <LinePlot.Viewport initial={positions(0, 1)} />,
      });
      // A toggle of a bound that holds no break changes nothing, and it runs after any
      // change that the first view made.
      act(() => result.current.toggleBreak(0));
      await waitFor(() => expect(actions()).toHaveLength(1));
      expect(actions()[0].variant).toEqual("toggle");
      expect(reported()).toBeUndefined();
    });

    it("should open the break whose lower bound it is given", async () => {
      const { result, plot } = await renderFrame();
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
    });

    it("should open the break under the press on a click on the plot, and pass the click to no tool", async () => {
      const { result, plot, pressSeam, onViewport, onViewportChange } =
        await renderFrame({ extra: () => <LinePlot.Viewport /> });
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      pressSeam(viewport);
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      // The measure places a point on each click that reaches the viewport handlers.
      expect(onViewport).not.toHaveBeenCalledWith(CLICK);
      expect(onViewportChange).not.toHaveBeenCalledWith(CLICK);
    });

    it("should open the break under a tap that leaves the plot before the plot draws", async () => {
      const { result, plot, pressSeam, onViewport } = await renderFrame({
        tracksPointer: false,
        extra: () => <LinePlot.Viewport />,
      });
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      // A tap sends no move, and its release and leave come before the next frame.
      pressSeam(viewport);
      fireEvent.pointerUp(viewport);
      fireEvent.pointerLeave(viewport);
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      expect(onViewport).not.toHaveBeenCalledWith(CLICK);
    });

    it("should pass on a click with no press of its own", async () => {
      const { result, onViewport, clickSeam, actions } = await renderFrame();
      await clickSeam();
      // The click before took the answer to the press.
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(onViewport).toHaveBeenCalledWith(CLICK));
      expect(actions()).toEqual([{ variant: "open", lower: GAP }]);
    });

    it("should act on the press of a middle click, not on an earlier press", async () => {
      const { result, plot, press, pressSeam, seamX, onViewport, actions } =
        await renderFrame({ extra: () => <LinePlot.Viewport /> });
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      // A drag from the break takes no answer.
      pressSeam(viewport);
      const region = grid.visualizationBox(plot.state.tracks, plot.state.container);
      press(viewport, { x: seamX() + 40, y: box.center(region).y }, { button: 1 });
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(onViewport).toHaveBeenCalledWith(CLICK));
      expect(actions()).toEqual([]);
    });

    it("should act on the press of the primary pointer, not on a second touch", async () => {
      const { result, plot, press, pressSeam, seamX, onViewport } = await renderFrame({
        extra: () => <LinePlot.Viewport />,
      });
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      pressSeam(viewport);
      const region = grid.visualizationBox(plot.state.tracks, plot.state.container);
      const away = { x: seamX() + 40, y: box.center(region).y };
      press(viewport, away, { pointerId: 2, isPrimary: false });
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      expect(onViewport).not.toHaveBeenCalledWith(CLICK);
    });

    it("should send no pointer over the plot with no pointer tool while a break is closed", async () => {
      const { pointer, hover } = await renderFrame({
        tracksPointer: false,
        x1: { children: <LinePlot.Range.Provider /> },
        extra: () => <LinePlot.Viewport />,
      });
      const targets: (readonly string[] | null)[] = [];
      const stop = pointer.onChange(({ target }) => targets.push(target));
      const strip = document.querySelector(".pluto-lineplot-range-provider");
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(strip != null && viewport != null);
      fireEvent.pointerMove(viewport, { clientX: 300, clientY: 200 });
      fireEvent.pointerDown(viewport, { clientX: 300, clientY: 200 });
      // The range strip sends its own pointer either way.
      await hover(strip, { x: 300, y: 10 });
      stop();
      expect(targets).toHaveLength(1);
    });

    it("should not close a break on a click on the plot before the next frame", async () => {
      const { result, plot, press, seamX, actions, onViewport } = await renderFrame({
        extra: () => <LinePlot.Viewport />,
      });
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(viewport != null);
      const region = grid.visualizationBox(plot.state.tracks, plot.state.container);
      const at = { x: seamX(), y: box.center(region).y };
      press(viewport, at);
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      // No frame has drawn since the break opened, so a press there still picks it.
      press(viewport, at);
      act(() => result.current.setViewport(CLICK));
      await waitFor(() => expect(onViewport).toHaveBeenCalledWith(CLICK));
      expect(plot.state.openBreaks).toEqual([GAP]);
      expect(actions()).toEqual([
        { variant: "open", lower: GAP },
        { variant: "open", lower: GAP },
      ]);
    });

    it("should move the view to the times it showed", async () => {
      const { result, plot, sync, view, times } = await renderFrame();
      act(() => result.current.setViewport(pan(PANNED)));
      const before = await times(PANNED);
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      expect(sync).toHaveBeenLastCalledWith(view(), box.ZERO);
      expectSameTimes(await times(view()), before);
    });

    it("should return a held zoom to the times it held", async () => {
      const { result, plot, view, times } = await renderFrame();
      const zoom = { lower: 0.2, upper: 0.8 };
      act(() => result.current.setViewport(pan(PANNED)));
      const before = await times(PANNED);
      act(() => result.current.toggleZoom("outer", zoom));
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      act(() => result.current.toggleZoom("outer", zoom));
      expectSameTimes(await times(view()), before);
    });

    it("should report the open breaks with the view and the selection", async () => {
      const { result, view, times, reported } = await renderFrame();
      act(() => result.current.setViewport(select(SELECTION)));
      const before = await times(SELECTION);
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([GAP]));
      const change = reported();
      if (change == null) throw new Error("no change");
      expect(change.viewport).toEqual(view());
      expectSameTimes(await times(change.selection), before);
    });

    it("should report the reset view when a zoom reset closes the breaks", async () => {
      const { result, reported } = await renderFrame({ initialOpenBreaks: [GAP] });
      act(() => result.current.setViewport(pan(decimal(0.1, 0.6))));
      act(() => result.current.setViewport(ZOOM_RESET));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([]));
      expect(reported()).toEqual({
        openBreaks: [],
        viewport: box.DECIMAL,
        selection: box.ZERO,
      });
    });

    it("should mask the selection at the times it held", async () => {
      const { result, plot, sync, view, times } = await renderFrame();
      act(() => result.current.setViewport(select(SELECTION)));
      const before = await times(SELECTION);
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      const [synced, mask] = sync.mock.lastCall ?? [];
      if (synced == null || mask == null) throw new Error("no sync");
      expect(synced).toEqual(view());
      expectSameTimes(await times(mask), before);
    });

    it("should map no selection after the view moves", async () => {
      const { result, reported } = await renderFrame();
      act(() => result.current.setViewport(select(SELECTION)));
      act(() => result.current.setViewport(pan(PANNED)));
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([GAP]));
      expect(reported()?.selection).toEqual(box.ZERO);
    });

    it("should ask for no break change while the breaks are hidden", async () => {
      const getSeams = vi.spyOn(lineplot.LinePlot.prototype, "getSeams");
      const { result, ref, actions } = await renderFrame({ breaksHidden: true });
      act(() =>
        result.current.setViewport({
          box: box.DECIMAL,
          mode: "click",
          stage: "end",
          cursor: { x: 500, y: 40 },
        }),
      );
      expect(await result.current.selectBound(0.45)).toEqual(bounds.INFINITE);
      expect(getSeams).not.toHaveBeenCalled();
      // The ref opens breaks while they are hidden, after any change before it.
      act(() => ref.current?.setAllBreaks(true));
      await waitFor(() => expect(actions()).toHaveLength(1));
      expect(actions()).toEqual([{ variant: "all", open: true }]);
    });

    it("should map no selection after a click dismisses it", async () => {
      const { result, reported } = await renderFrame();
      act(() => result.current.setViewport(select(SELECTION)));
      act(() =>
        result.current.setViewport({
          box: box.DECIMAL,
          mode: "click",
          stage: "end",
          cursor: { x: 120, y: 40 },
        }),
      );
      act(() => result.current.toggleBreak(GAP));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([GAP]));
      expect(reported()?.selection).toEqual(box.ZERO);
    });

    it("should keep a selection made while a break change loads", async () => {
      const { result, plot, getBreakChange, reported } = await renderFrame();
      act(() => result.current.setViewport(select(SELECTION)));
      const later = decimal(0.7, 0.8);
      getBreakChange.mockImplementationOnce((req) => {
        result.current.setViewport(select(later));
        return plot.getBreakChange(req);
      });
      await act(async () => {
        result.current.toggleBreak(GAP);
        await expect.poll(() => reported()?.openBreaks).toEqual([GAP]);
      });
      expect(reported()?.selection).toEqual(later);
    });

    it("should map again a view set while a break change loads", async () => {
      const { result, plot, getBreakChange, view, times } = await renderFrame();
      const before = await times(PANNED);
      getBreakChange.mockImplementationOnce((req) => {
        result.current.setViewport(pan(PANNED));
        return plot.getBreakChange(req);
      });
      await act(async () => {
        result.current.toggleBreak(GAP);
        await expect.poll(() => plot.state.openBreaks).toEqual([GAP]);
      });
      expectSameTimes(await times(view()), before);
    });

    it("should start each break change from the open breaks of the last", async () => {
      const { ref, onOpenBreaksChange } = await renderFrame();
      act(() => {
        ref.current?.setAllBreaks(true);
        ref.current?.setAllBreaks(false);
      });
      // A close from the open breaks before the first change would change nothing and
      // report nothing.
      await waitFor(() =>
        expect(onOpenBreaksChange.mock.calls.map(([c]) => c.openBreaks)).toEqual([
          [GAP],
          [],
        ]),
      );
    });

    it("should toggle the break of the mark under the press on a click on the x axis", async () => {
      const { plot, press, seamX, ticksY } = await renderFrame();
      const axis = document.querySelector(".pluto-x-axis");
      assert(axis != null);
      press(axis, { x: seamX(), y: ticksY().ticks });
      fireEvent.click(axis);
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
    });

    it("should send no pointer over the x axis while x1 shows a break", async () => {
      const { pointer, hover } = await renderFrame({
        extra: () => <LinePlot.Viewport />,
      });
      const targets: (readonly string[] | null)[] = [];
      const stop = pointer.onChange(({ target }) => targets.push(target));
      const axis = document.querySelector(".pluto-x-axis");
      const viewport = document.querySelector(".pluto-line-plot__viewport");
      assert(axis != null && viewport != null);
      // A press sends a waiting move at once, so a move that the axis sent comes first.
      fireEvent.pointerMove(axis, { clientX: 300, clientY: 480 });
      fireEvent.pointerDown(axis);
      await hover(viewport, { x: 300, y: 200 });
      stop();
      expect(targets).toHaveLength(1);
    });

    it("should not toggle a break on a click on the label of the x axis", async () => {
      const { press, seamX, ticksY, clickSeam, actions } = await renderFrame({
        x1: { label: "Time" },
      });
      const axis = document.querySelector(".pluto-x-axis");
      assert(axis != null);
      press(axis, { x: seamX(), y: ticksY().label });
      fireEvent.click(axis);
      await clickSeam();
      expect(actions()).toEqual([{ variant: "open", lower: GAP }]);
    });

    it("should open the break under the press once on a click on the range strip", async () => {
      const { pressSeam, plot, actions } = await renderFrame({
        x1: { children: <LinePlot.Range.Provider /> },
      });
      const strip = document.querySelector(".pluto-lineplot-range-provider");
      assert(strip != null);
      pressSeam(strip);
      fireEvent.click(strip);
      await waitFor(() => expect(plot.state.openBreaks).toEqual([GAP]));
      expect(actions()).toEqual([{ variant: "open", lower: GAP }]);
    });

    it("should zoom to the range under the press on a click on the range strip", async () => {
      // The frame has no Core, so the plot answers the press with a range by stub.
      const picked: lineplot.Picked = {
        variant: "range",
        range: {
          key: uuid.create(),
          name: "Burn",
          hasChildren: false,
          timeRange: new TimeRange(0, MINUTE),
          labels: [],
          viewport: { lower: 0.2, upper: 0.4 },
        },
      };
      const pick = vi.spyOn(lineplot.LinePlot.prototype, "pick");
      pick.mockReturnValue(picked);
      const { result, press } = await renderFrame({
        x1: { children: <LinePlot.Range.Provider /> },
      });
      const strip = document.querySelector(".pluto-lineplot-range-provider");
      assert(strip != null);
      press(strip, { x: 300, y: 10 });
      fireEvent.click(strip);
      await waitFor(() => expect(result.current.zoomedKey).toBe(picked.range.key));
      expect(pick).toHaveBeenCalledWith({ x: 300, y: 10 });
    });

    it("should not toggle a break on a strip with breaks disabled", async () => {
      const { pressSeam, clickSeam, actions } = await renderFrame({
        extra: () => (
          <LinePlot.XAxis axisKey="x2" location="top" type="time">
            <LinePlot.Range.Provider breaksDisabled />
          </LinePlot.XAxis>
        ),
      });
      const strip = document.querySelector(".pluto-lineplot-range-provider");
      assert(strip != null);
      pressSeam(strip);
      fireEvent.click(strip);
      await clickSeam();
      expect(actions()).toEqual([{ variant: "open", lower: GAP }]);
    });

    it("should not toggle a break on a click on the x2 axis", async () => {
      const { pressSeam, clickSeam, actions } = await renderFrame({
        extra: () => (
          <>
            <LinePlot.Viewport />
            <LinePlot.XAxis axisKey="x2" location="top" type="time" />
          </>
        ),
      });
      const axis = document.querySelector(".pluto-x-axis.lyra--location-top");
      assert(axis != null);
      pressSeam(axis);
      fireEvent.click(axis);
      await clickSeam();
      expect(actions()).toEqual([{ variant: "open", lower: GAP }]);
    });

    it("should open every break from its ref", async () => {
      const { ref, reported } = await renderFrame();
      act(() => ref.current?.setAllBreaks(true));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([GAP]));
    });

    it("should close every break when the home view changes", async () => {
      const home = { initial: positions(0, 1) };
      const { rerender, reported } = await renderFrame({
        initialOpenBreaks: [GAP],
        extra: () => <LinePlot.Viewport initial={home.initial} />,
      });
      home.initial = positions(0.2, 0.8);
      rerender();
      await waitFor(() => expect(reported()?.openBreaks).toEqual([]));
    });

    it("should pass on a click that opens no break", async () => {
      const { result, onViewportChange } = await renderFrame();
      const click: Viewport.UseEvent = {
        box: box.DECIMAL,
        mode: "click",
        stage: "end",
        cursor: { x: 120, y: 40 },
      };
      act(() => result.current.setViewport(click));
      await waitFor(() => expect(onViewportChange).toHaveBeenCalledWith(click));
    });

    it("should close every break when the zoom resets", async () => {
      const { result, reported } = await renderFrame({ initialOpenBreaks: [GAP] });
      act(() => result.current.setViewport(ZOOM_RESET));
      await waitFor(() => expect(reported()?.openBreaks).toEqual([]));
    });

    it("should count each reset of the view and each new home view, and no gesture", async () => {
      const home = { initial: positions(0, 1) };
      const { result, rerender, plot } = await renderFrame({
        extra: () => <LinePlot.Viewport initial={home.initial} />,
      });
      const first = plot.state.resets;
      act(() => result.current.setViewport(pan(PANNED)));
      await waitFor(() => expect(plot.state.viewport).toEqual(PANNED));
      expect(plot.state.resets).toBe(first);
      act(() => result.current.setViewport(ZOOM_RESET));
      await waitFor(() => expect(plot.state.resets).toBe(first + 1));
      home.initial = positions(0.2, 0.8);
      rerender();
      await waitFor(() => expect(plot.state.resets).toBe(first + 2));
      expect(plot.state.viewport).toEqual(decimal(0.2, 0.8));
    });

    it("should open on a held initial view until the zoom resets", async () => {
      const held: lineplot.HeldView = {
        variant: "time",
        timeRange: { start: 100, end: 200 },
        y: { y1: { lower: -5, upper: 5, lines: ["l1"], units: "psi" } },
      };
      const { result, plot } = await renderFrame({
        extra: () => <LinePlot.Viewport initial={held} />,
      });
      expect(plot.state.open).toEqual(held);
      expect(plot.state.viewport).toEqual(decimal(0, 1));
      act(() => result.current.setViewport(ZOOM_RESET));
      await waitFor(() => expect(plot.state.open).toBeNull());
    });

    it("should give each zoom to a range its own y frame, and return to the old one", async () => {
      const { result, plot } = await renderFrame();
      const toggle = async (key: string, yFrame: number) => {
        act(() => result.current.toggleZoom(key, { lower: 0.2, upper: 0.6 }));
        await waitFor(() => expect(plot.state.yFrame).toBe(yFrame));
      };
      expect(plot.state.yFrame).toBe(0);
      await toggle("outer", 1);
      await toggle("inner", 2);
      await toggle("inner", 1);
      await toggle("outer", 0);
      await toggle("outer", 3);
    });

    it("should close the breaks that a change in flight opens", async () => {
      const { result, plot, getBreakChange, onOpenBreaksChange, reported } =
        await renderFrame();
      getBreakChange.mockImplementationOnce((req) => {
        result.current.setViewport(ZOOM_RESET);
        return plot.getBreakChange(req);
      });
      await act(async () => {
        result.current.toggleBreak(GAP);
        await expect.poll(() => onOpenBreaksChange.mock.calls.length).toEqual(2);
      });
      expect(reported()?.openBreaks).toEqual([]);
    });

    describe("select bound", () => {
      it("should bound a select drag by the seams around its start", async () => {
        const { result, plot } = await renderFrame();
        const [seam] = plot.getSeams();
        const bound = result.current.selectBound;
        expect(await bound(seam - 0.1)).toEqual({ lower: -Infinity, upper: seam });
        expect(await bound(seam)).toEqual({ lower: seam, upper: Infinity });
        expect(await bound(seam + 0.1)).toEqual({ lower: seam, upper: Infinity });
      });

      it("should not bound a select drag when no break is closed", async () => {
        const getSeams = vi.spyOn(lineplot.LinePlot.prototype, "getSeams");
        const { result } = await renderFrame({ initialOpenBreaks: [GAP] });
        expect(await result.current.selectBound(0.45)).toEqual(bounds.INFINITE);
        expect(getSeams).not.toHaveBeenCalled();
      });

      it("should not bound a select drag when the seams fail to load", async () => {
        vi.spyOn(lineplot.LinePlot.prototype, "getSeams").mockImplementation(() => {
          throw new Error("no seams");
        });
        const { result } = await renderFrame();
        expect(await result.current.selectBound(0.45)).toEqual(bounds.INFINITE);
      });
    });
  });

  describe("drop", () => {
    let projectKey: string;
    let channels: channel.Channel[];
    let rng: ranger.Range;
    beforeAll(async () => {
      const start = TimeStamp.now();
      rng = await client.ranges.create({
        name: id.create(),
        timeRange: { start, end: start.add(TimeSpan.seconds(1)) },
      });
      projectKey = (await client.projects.create({ name: id.create() })).key;
      channels = await client.channels.create([
        { name: id.create(), dataType: DataType.FLOAT32 },
        { name: id.create(), dataType: DataType.FLOAT32 },
      ]);
    });

    const renderPlot = async (items: Haul.Item[], editable = true) => {
      const onSuccessfulDrop = vi.fn();
      const plot = await client.linePlots.create({
        project: projectKey,
        name: id.create(),
      });
      let result!: RenderResult;
      await act(async () => {
        result = render(
          <Haul.Provider>
            <Source items={items} onSuccessfulDrop={onSuccessfulDrop} />
            <Suspense fallback={null}>
              <LinePlot.Suspended linePlotKey={plot.key}>
                <LinePlot.LinePlot aetherKey="plot" editable={editable} />
                <Probe plotKey={plot.key} />
              </LinePlot.Suspended>
            </Suspense>
          </Haul.Provider>,
          { wrapper },
        );
      });
      const viewport = await waitFor(() => {
        const el = result.container.querySelector(".pluto-line-plot__viewport");
        if (el == null) throw new Error("the plot area did not render");
        return el;
      });
      const find = (selector: string): Element => {
        const el = result.container.querySelector(selector);
        if (el == null) throw new Error(`${selector} did not render`);
        return el;
      };
      const xAxis = await waitFor(() => find(".pluto-x-axis"));
      const yAxis = await waitFor(() => find(".pluto-y-axis"));
      const drop = async (target: Element = viewport): Promise<void> => {
        await act(async () => {
          fireEvent.dragStart(result.getByTestId("source"));
          fireEvent.dragOver(target);
          fireEvent.drop(target);
        });
      };
      const lastDropped = (): Haul.Item["key"][] =>
        onSuccessfulDrop.mock.lastCall?.[0].dropped.map(({ key }: Haul.Item) => key);
      return { ...result, drop, xAxis, yAxis, viewport, lastDropped };
    };

    describe("drag over", () => {
      const startDrag = async (): Promise<void> => {
        await act(async () => {
          fireEvent.dragStart(screen.getByTestId("source"));
        });
      };
      const droppable = (el: Element): boolean => el.hasAttribute("data-droppable");
      const dragOver = (el: Element): boolean => el.hasAttribute("data-drag-over");

      it("should mark every target that can take a channel drag", async () => {
        const [first] = channels;
        const { viewport, xAxis, yAxis } = await renderPlot([
          Channel.createHaulItem(first.key),
        ]);
        expect(droppable(viewport)).toBe(false);
        await startDrag();
        expect(droppable(viewport)).toBe(true);
        expect(droppable(xAxis)).toBe(true);
        expect(droppable(yAxis)).toBe(true);
      });

      it("should not mark a Y axis for a range drag", async () => {
        const { viewport, xAxis, yAxis } = await renderPlot([
          Ranger.createHaulItem(rng.payload),
        ]);
        await startDrag();
        expect(droppable(viewport)).toBe(true);
        expect(droppable(xAxis)).toBe(true);
        expect(droppable(yAxis)).toBe(false);
        fireEvent.dragEnter(yAxis);
        expect(dragOver(yAxis)).toBe(false);
      });

      it("should mark only the target under the cursor as dragged over", async () => {
        const [first] = channels;
        const { viewport, xAxis, yAxis } = await renderPlot([
          Channel.createHaulItem(first.key),
        ]);
        await startDrag();
        expect([viewport, xAxis, yAxis].some(dragOver)).toBe(false);
        fireEvent.dragEnter(viewport);
        expect(dragOver(viewport)).toBe(true);
        expect(dragOver(xAxis)).toBe(false);
        fireEvent.dragLeave(viewport, { relatedTarget: xAxis });
        fireEvent.dragEnter(xAxis);
        expect(dragOver(viewport)).toBe(false);
        expect(dragOver(xAxis)).toBe(true);
        expect(droppable(viewport)).toBe(true);
        fireEvent.dragLeave(xAxis);
        expect(dragOver(xAxis)).toBe(false);
      });

      it("should clear both marks when the drag ends", async () => {
        const [first] = channels;
        const { viewport, xAxis } = await renderPlot([
          Channel.createHaulItem(first.key),
        ]);
        await startDrag();
        fireEvent.dragEnter(viewport);
        await act(async () => {
          fireEvent.drop(viewport);
        });
        expect(dragOver(viewport)).toBe(false);
        expect(droppable(viewport)).toBe(false);
        expect(droppable(xAxis)).toBe(false);
      });
    });

    describe("range", () => {
      it("should add a range dropped on the plot area to the plot", async () => {
        const { drop, getByTestId } = await renderPlot([
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop();
        await waitFor(() => expect(getByTestId("ranges").textContent).toBe(rng.key));
      });

      it("should add a range dropped on an X axis to the plot", async () => {
        const { drop, xAxis, getByTestId } = await renderPlot([
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop(xAxis);
        await waitFor(() => expect(getByTestId("ranges").textContent).toBe(rng.key));
      });

      it("should set the X channel and add the ranges of one drop on an X axis", async () => {
        const [first, second] = channels;
        const { drop, xAxis, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(first.key),
          Channel.createHaulItem(second.key),
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop(xAxis);
        await waitFor(() => {
          expect(getByTestId("x1").textContent).toBe(String(first.key));
          expect(getByTestId("ranges").textContent).toBe(rng.key);
        });
        expect(getByTestId("y1").textContent).toBe("");
        expect(lastDropped()).toEqual([first.key, rng.key]);
      });

      it("should add the channels and the ranges of one drop", async () => {
        const [first] = channels;
        const { drop, getByTestId } = await renderPlot([
          Channel.createHaulItem(first.key),
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop();
        await waitFor(() => {
          expect(getByTestId("y1").textContent).toBe(String(first.key));
          expect(getByTestId("ranges").textContent).toBe(rng.key);
        });
      });

      it("should undo the channels and the ranges of one drop in one step", async () => {
        const [first] = channels;
        const { drop, getByTestId, getByText } = await renderPlot([
          Channel.createHaulItem(first.key),
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop();
        await waitFor(() => expect(getByTestId("ranges").textContent).toBe(rng.key));
        fireEvent.click(getByText("Undo"));
        await waitFor(() => {
          expect(getByTestId("y1").textContent).toBe("");
          expect(getByTestId("ranges").textContent).toBe("");
        });
      });

      it("should report no dropped range that the plot already has", async () => {
        const { drop, getByTestId, lastDropped } = await renderPlot([
          Ranger.createHaulItem(rng.payload),
        ]);
        await drop();
        await waitFor(() => expect(getByTestId("ranges").textContent).toBe(rng.key));
        expect(lastDropped()).toEqual([rng.key]);
        await drop();
        expect(lastDropped()).toEqual([]);
      });

      it("should not add a range when the plot is not editable", async () => {
        const { drop, getByTestId, lastDropped } = await renderPlot(
          [Ranger.createHaulItem(rng.payload)],
          false,
        );
        await drop();
        expect(lastDropped()).toEqual([]);
        await expect(
          waitFor(() => expect(getByTestId("ranges").textContent).not.toBe(""), {
            timeout: 300,
          }),
        ).rejects.toThrow();
      });
    });

    describe("channel", () => {
      it("should add a channel dropped on a Y axis to that axis", async () => {
        const [first] = channels;
        const { drop, yAxis, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(first.key),
        ]);
        await drop(yAxis);
        await waitFor(() =>
          expect(getByTestId("y1").textContent).toBe(String(first.key)),
        );
        expect(lastDropped()).toEqual([first.key]);
        await drop(yAxis);
        expect(lastDropped()).toEqual([]);
      });

      it("should set the first channel dropped on an X axis as its channel", async () => {
        const [first, second] = channels;
        const { drop, xAxis, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(first.key),
          Channel.createHaulItem(second.key),
        ]);
        await drop(xAxis);
        await waitFor(() =>
          expect(getByTestId("x1").textContent).toBe(String(first.key)),
        );
        expect(getByTestId("y1").textContent).toBe("");
        expect(lastDropped()).toEqual([first.key]);
      });

      it("should fetch an uncached channel dropped on an X axis", async () => {
        // A second client creates the channel, so the cache of the plot's client does
        // not hold it.
        const other = createTestClient();
        const uncached = await other.channels.create({
          name: id.create(),
          dataType: DataType.FLOAT64,
          virtual: true,
        });
        const { drop, xAxis, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(uncached.key),
        ]);
        await drop(xAxis);
        expect(lastDropped()).toEqual([uncached.key]);
        await waitFor(() =>
          expect(getByTestId("x1").textContent).toBe(String(uncached.key)),
        );
        expect(getByTestId("x1-kind").textContent).toBe("value");
      });

      it("should not set the channel of an X axis when the plot is not editable", async () => {
        const [first] = channels;
        const { drop, xAxis, getByTestId, lastDropped } = await renderPlot(
          [Channel.createHaulItem(first.key)],
          false,
        );
        await drop(xAxis);
        expect(lastDropped()).toEqual([]);
        expect(getByTestId("x1").textContent).toBe("");
      });

      it("should add a dropped channel to the first Y axis", async () => {
        const keys = channels.map(({ key }) => key);
        const { drop, getByTestId, lastDropped } = await renderPlot(
          keys.map(Channel.createHaulItem),
        );
        await drop();
        await waitFor(() => expect(getByTestId("y1").textContent).toBe(keys.join(",")));
        expect(lastDropped()).toEqual(keys);
      });

      it("should not add a channel the first Y axis already has", async () => {
        const [first] = channels;
        const { drop, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(first.key),
        ]);
        await drop();
        await waitFor(() =>
          expect(getByTestId("y1").textContent).toBe(String(first.key)),
        );
        await drop();
        expect(lastDropped()).toEqual([]);
        await expect(
          waitFor(
            () => expect(getByTestId("y1").textContent).not.toBe(String(first.key)),
            { timeout: 300 },
          ),
        ).rejects.toThrow();
      });

      it("should not add a channel when the plot is not editable", async () => {
        const [first] = channels;
        const { drop, getByTestId, lastDropped } = await renderPlot(
          [Channel.createHaulItem(first.key)],
          false,
        );
        await drop();
        expect(lastDropped()).toEqual([]);
        await expect(
          waitFor(() => expect(getByTestId("y1").textContent).not.toBe(""), {
            timeout: 300,
          }),
        ).rejects.toThrow();
      });
    });

    describe("channel of a type that a plot cannot draw", () => {
      const TYPES = ["string", "json", "bytes", "uuid"];
      const unplottable = new Map<string, channel.Channel>();
      let virtual: channel.Channel;
      beforeAll(async () => {
        const created = await client.channels.create(
          TYPES.map((dataType) => ({ name: id.create(), dataType, virtual: true })),
        );
        created.forEach((ch, i) => unplottable.set(TYPES[i], ch));
        virtual = await client.channels.create({
          name: id.create(),
          dataType: DataType.FLOAT32,
          virtual: true,
        });
      });

      const json = (): channel.Channel => {
        const ch = unplottable.get("json");
        if (ch == null) throw new Error("no json channel");
        return ch;
      };

      it.each(TYPES)(
        "should take no %s channel dropped on the plot area",
        async (t) => {
          const ch = unplottable.get(t);
          if (ch == null) throw new Error(`no ${t} channel`);
          const { drop, getByTestId, lastDropped } = await renderPlot([
            Channel.createHaulItem(ch.key),
          ]);
          await drop();
          expect(lastDropped()).toBeUndefined();
          expect(getByTestId("y1").textContent).toBe("");
        },
      );

      it.each([
        ["X axis", "xAxis"],
        ["Y axis", "yAxis"],
      ] as const)(
        "should take no JSON channel dropped on the %s",
        async (_, target) => {
          const rendered = await renderPlot([Channel.createHaulItem(json().key)]);
          await rendered.drop(rendered[target]);
          expect(rendered.lastDropped()).toBeUndefined();
          expect(rendered.getByTestId("x1").textContent).toBe("");
          expect(rendered.getByTestId("y1").textContent).toBe("");
        },
      );

      it("should add only the channels of one drop that a plot can draw", async () => {
        const [first] = channels;
        const { drop, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(json().key),
          Channel.createHaulItem(first.key),
        ]);
        await drop();
        await waitFor(() =>
          expect(getByTestId("y1").textContent).toBe(String(first.key)),
        );
        expect(lastDropped()).toEqual([first.key]);
      });

      it("should mark no target for a drag of a JSON channel", async () => {
        const { viewport, xAxis, yAxis } = await renderPlot([
          Channel.createHaulItem(json().key),
        ]);
        await act(async () => {
          fireEvent.dragStart(screen.getByTestId("source"));
        });
        expect(
          [viewport, xAxis, yAxis].some((el) => el.hasAttribute("data-droppable")),
        ).toBe(false);
      });

      it("should add a virtual channel of a type that a plot can draw", async () => {
        const { drop, getByTestId, lastDropped } = await renderPlot([
          Channel.createHaulItem(virtual.key),
        ]);
        await drop();
        await waitFor(() =>
          expect(getByTestId("y1").textContent).toBe(String(virtual.key)),
        );
        expect(lastDropped()).toEqual([virtual.key]);
      });
    });
  });
});

describe("traceKey", () => {
  const RANGES: LinePlot.RangeSpec[] = [
    { key: "r1", window: staticWindow(new TimeRange(0, 1)) },
  ];

  it("should read back the line and range of a trace key", () => {
    const key = LinePlot.traceKey({ line: "a/b", range: "r1" });
    expect(LinePlot.parseTraceKey(key, RANGES)).toEqual({ line: "a/b", range: "r1" });
  });

  it("should return null for a key that names no range of the plot", () => {
    expect(LinePlot.parseTraceKey("a/r2", RANGES)).toBeNull();
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, type dimensions, location, TimeSpan, type xy } from "@synnaxlabs/x";
import { ReactFlow } from "@xyflow/react";
import type { FC, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { Primitive } from "@/schematic/node/common/primitive";
import { Toggle } from "@/schematic/node/common/toggle";
import { srgb } from "@/schematic/testutil";
import { createSynnaxWrapper } from "@/testutil";

const STROKE = color.construct("#cfd1d4");
const FILL = color.construct("#ffffff");

const createSpec = (svg: string): schematic.symbol.Spec => ({
  drawing: { type: "svg", markup: svg },
  parts: [],
  handles: [],
  states: [],
  commands: [],
  looks: [],
  interactions: [],
  scale: 1,
  strokeScaled: false,
  previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
});

const SPEC: schematic.symbol.Spec = {
  ...createSpec(
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect class="main" width="10" height="10" stroke="red" fill="blue"/></svg>',
  ),
  parts: [{ key: "main", name: "Main", selectors: [".main"] }],
  looks: [
    {
      key: "main",
      part: "main",
      stroke: { type: "color", value: { type: "fixed", value: STROKE } },
      fill: { type: "color", value: { type: "fixed", value: FILL } },
    },
  ],
};

const Painted = (): ReactElement => (
  <Custom.Drawing spec={SPEC} paints={Custom.usePaints(SPEC, Custom.NO_READINGS)} />
);

const Wrapper = createSynnaxWrapper({ client: null });

interface Paint {
  stroke: string;
  fill: string;
}

const renderCustom = async (theme: Theming.ThemeSpec): Promise<Paint> => {
  const { container } = await render(
    <Wrapper>
      <Theming.Provider theme={theme}>
        <Primitive.Div>
          <Painted />
        </Primitive.Div>
      </Theming.Provider>
    </Wrapper>,
  );
  const rect = container.querySelector("rect");
  if (rect == null) throw new Error("custom symbol not mounted");
  return { stroke: computed(rect, "stroke"), fill: computed(rect, "fill") };
};

const renderBuiltin = async (theme: Theming.ThemeSpec): Promise<Element> => {
  const { container } = await render(
    <Theming.Provider theme={theme}>
      <Primitive.SVG dimensions={{ width: 10, height: 10 }} strokeColor={STROKE}>
        <rect width="10" height="10" />
      </Primitive.SVG>
    </Theming.Provider>,
  );
  const rect = container.querySelector("rect");
  if (rect == null) throw new Error("built-in symbol not mounted");
  return rect;
};

describe("Custom theme band", () => {
  describe.each([
    ["light", Theming.SYNNAX_LIGHT],
    ["dark", Theming.SYNNAX_DARK],
  ])("%s theme", (_, theme) => {
    it("should draw a color stroke the same as a built-in symbol stroke", async () => {
      const builtin = computed(await renderBuiltin(theme), "stroke");
      const { stroke: custom } = await renderCustom(theme);
      expect(custom).not.toBe(resolve(color.hex(STROKE), "stroke"));
      const want = srgb(builtin);
      // Pluto rounds the band to 8 bits. Chromium drops the hue of a near gray in the
      // CSS band, which moves it up to 4 steps.
      srgb(custom).forEach((c, i) =>
        expect(Math.abs(c - want[i])).toBeLessThanOrEqual(4),
      );
    });

    it("should draw a color fill as stored", async () => {
      const { fill } = await renderCustom(theme);
      expect(fill).toBe(resolve(color.hex(FILL), "fill"));
    });
  });
});

const ACTIVE_SPEC: schematic.symbol.Spec = {
  ...createSpec(
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path class="body" d="M0 0H10V10H0Z"/></svg>',
  ),
  states: [
    {
      type: "enumeration",
      key: "active",
      name: "Active",
      match: { type: "exact" },
      default: 0,
    },
  ],
  looks: [
    {
      key: "fill",
      when: { type: "equals", state: "active", values: [1] },
      fill: { type: "color", value: { type: "fixed", value: FILL } },
    },
  ],
};

interface ActiveProps {
  value: number;
}

const ActiveDrawing = ({ value }: ActiveProps): ReactElement => (
  <Custom.Drawing
    spec={ACTIVE_SPEC}
    paints={Custom.usePaints(ACTIVE_SPEC, createReadings(ACTIVE_SPEC, value))}
  />
);

const Active = (props: ActiveProps): ReactElement => (
  <Wrapper>
    <Primitive.Div>
      <ActiveDrawing {...props} />
    </Primitive.Div>
  </Wrapper>
);

describe("Custom.Drawing state change", () => {
  it("should clear the fill of an active look from a shape with no fill", async () => {
    const { container, rerender } = await render(<Active value={1} />);
    const body = container.querySelector(".body");
    await expect.poll(() => body?.getAttribute("fill")).toBe(color.hex(FILL));
    await rerender(<Active value={0} />);
    await expect.poll(() => body?.hasAttribute("fill")).toBe(false);
  });
});

const STALE = color.construct("#e5a50a");

// Shapes whose strokes show: by a region, by their own paint in a region with no
// stroke, and by their own paint outside every region.
const SHOWN = [".stroked", ".unset", ".loose"];
// Shapes whose strokes do not show: by a region, with no stroke of their own, and
// outside the drawn tree.
const HIDDEN = [".unstroked", ".bare", ".template"];

const COLORED_SPEC = createSpec(
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
    '<rect class="stroked" width="10" height="10" stroke="red"/>' +
    '<rect class="unstroked" width="5" height="5" stroke="none" fill="blue"/>' +
    '<rect class="unset" width="4" height="4" stroke="red"/>' +
    '<rect class="loose" width="3" height="3" stroke="red"/>' +
    '<rect class="bare" width="2" height="2" fill="blue"/>' +
    '<defs><rect class="template" width="1" height="1" stroke="red"/></defs>' +
    "</svg>",
);

const COLORED_PAINTS: Custom.Paint[] = [
  { selectors: [".stroked"], stroke: STROKE },
  { selectors: [".unstroked"], stroke: color.TRANSPARENT, fill: FILL },
  { selectors: [".unset"] },
];

const DISPLAY = "--pluto-symbol-display";

const ColoredDrawing = ({
  strokeColor,
}: {
  strokeColor?: color.Crude;
}): ReactElement => (
  <Theming.Provider theme={Theming.SYNNAX_DARK}>
    <Primitive.Div>
      <Custom.Drawing
        spec={COLORED_SPEC}
        paints={COLORED_PAINTS}
        strokeColor={strokeColor}
      />
    </Primitive.Div>
  </Theming.Provider>
);

const renderColored = async (strokeColor?: color.Crude) => {
  const { container, rerender } = await render(
    <ColoredDrawing strokeColor={strokeColor} />,
  );
  const query = (selector: string): Element => {
    const el = container.querySelector(selector);
    if (el == null) throw new Error(`${selector} not mounted`);
    return el;
  };
  return {
    stroke: (selector: string): string => computed(query(selector), "stroke"),
    display: (): string => computed(query("svg"), DISPLAY),
    rerender: async (next?: color.Crude) => {
      await rerender(<ColoredDrawing strokeColor={next} />);
    },
  };
};

const renderColoredBuiltin = async (strokeColor: color.Crude) => {
  const { container } = await render(
    <Theming.Provider theme={Theming.SYNNAX_DARK}>
      <Primitive.SVG dimensions={{ width: 10, height: 10 }} strokeColor={strokeColor}>
        <rect width="10" height="10" />
      </Primitive.SVG>
    </Theming.Provider>,
  );
  const svg = container.querySelector("svg");
  const rect = container.querySelector("rect");
  if (svg == null || rect == null) throw new Error("built-in symbol not mounted");
  return { display: computed(svg, DISPLAY), stroke: computed(rect, "stroke") };
};

describe("Custom.Drawing symbol color", () => {
  it("should give the root svg the display color of a built-in symbol", async () => {
    const builtin = await renderColoredBuiltin(STALE);
    const { display } = await renderColored(STALE);
    expect(display()).toBe(builtin.display);
  });

  it.each(SHOWN)("should paint the %s stroke as a built-in symbol", async (shape) => {
    const builtin = await renderColoredBuiltin(STALE);
    const { stroke } = await renderColored(STALE);
    expect(stroke(shape)).toBe(builtin.stroke);
  });

  it.each(HIDDEN)("should keep the %s stroke hidden", async (shape) => {
    const plain = await renderColored();
    const { stroke } = await renderColored(STALE);
    expect(stroke(shape)).toBe(plain.stroke(shape));
  });

  it.each([...SHOWN, ...HIDDEN, "svg"])(
    "should restore the %s stroke when the symbol color clears",
    async (shape) => {
      const plain = await renderColored();
      const { stroke, rerender } = await renderColored(STALE);
      await rerender(undefined);
      expect(stroke(shape)).toBe(plain.stroke(shape));
    },
  );

  it("should not stroke a shape with no stroke of its own", async () => {
    const { stroke } = await renderColored();
    expect(stroke(".bare")).toBe("none");
  });
});

const ROOT_PAINT_SPEC = createSpec(
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" fill="red" stroke="blue">' +
    '<rect class="bare" width="10" height="10"/></svg>',
);

const ROOT_PAINT_SYMBOLS: [string, ReactElement][] = [
  [
    "symbol with no click",
    <Primitive.Div key="unclickable">
      <Custom.Drawing spec={ROOT_PAINT_SPEC} />
    </Primitive.Div>,
  ],
  [
    "symbol with a click",
    <Toggle.Button key="clickable">
      <Custom.Drawing spec={ROOT_PAINT_SPEC} />
    </Toggle.Button>,
  ],
];

describe("Custom.Drawing root paint", () => {
  it.each(ROOT_PAINT_SYMBOLS)(
    "should paint the shapes of a %s as the symbol paints its root",
    async (_, symbol) => {
      const { container } = await render(
        <Theming.Provider theme={Theming.SYNNAX_DARK}>{symbol}</Theming.Provider>,
      );
      const svg = container.querySelector("svg");
      const shape = container.querySelector(".bare");
      if (svg == null || shape == null) throw new Error("custom symbol not mounted");
      const paint = (el: Element) => {
        const { fill, stroke } = getComputedStyle(el);
        return { fill, stroke };
      };
      expect(paint(shape)).toEqual(paint(svg));
    },
  );
});

const GROUP_SPEC = createSpec(
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
    '<g id="g">' +
    '<rect class="inner" width="5" height="5" stroke="red" fill="blue"/></g>' +
    '<rect class="leaf" x="5" width="5" height="5" stroke="red" fill="blue"/></svg>',
);

const GROUP_PAINTS: Custom.Paint[] = [
  { selectors: ["#g"], stroke: STROKE, fill: FILL },
  { selectors: [".leaf"], stroke: STROKE, fill: FILL },
];

describe("Custom.Drawing group paint", () => {
  it("should paint each shape inside a group as it paints a shape", async () => {
    const { container } = await render(
      <Theming.Provider theme={Theming.SYNNAX_DARK}>
        <Primitive.Div>
          <Custom.Drawing spec={GROUP_SPEC} paints={GROUP_PAINTS} />
        </Primitive.Div>
      </Theming.Provider>,
    );
    const inner = container.querySelector(".inner");
    const leaf = container.querySelector(".leaf");
    if (inner == null || leaf == null) throw new Error("custom symbol not mounted");
    const paint = (el: Element) => ({
      fill: computed(el, "fill"),
      stroke: computed(el, "stroke"),
    });
    expect(paint(inner).fill).toBe(resolve(color.hex(FILL), "fill"));
    expect(paint(inner)).toEqual(paint(leaf));
  });
});

const HOLD_DELAY = 10_000;
const HOLD_SVG =
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
  '<rect width="10" height="10" stroke="red" fill="none"/></svg>';

const BUILTIN_HOLD = (
  <Toggle.Button onClickDelay={HOLD_DELAY}>
    <Primitive.SVG dimensions={{ width: 10, height: 10 }} strokeColor={STALE}>
      <rect width="10" height="10" />
    </Primitive.SVG>
  </Toggle.Button>
);

const renderHeld = async (symbol: ReactElement): Promise<Element> => {
  const { container } = await render(
    <Theming.Provider theme={Theming.SYNNAX_DARK}>{symbol}</Theming.Provider>,
  );
  const button = container.querySelector("button");
  if (button == null) throw new Error("toggle not rendered");
  button.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, button: 0 }));
  await expect.poll(() => button.classList.contains("pluto--pressed")).toBe(true);
  return button;
};

// The selector matches any first rect, so it would reach a fill beside the shapes.
const HOLD_SPEC = createSpec(HOLD_SVG);

const HOLD_PAINTS: Custom.Paint[] = [
  { selectors: ["rect:nth-of-type(1)"], stroke: STROKE },
];

const renderCustomHeld = async (): Promise<Element> =>
  await renderHeld(
    <Toggle.Button className={CSS.BM("symbol", "custom")} onClickDelay={HOLD_DELAY}>
      <Custom.Drawing spec={HOLD_SPEC} paints={HOLD_PAINTS} strokeColor={STALE} />
    </Toggle.Button>,
  );

const findHoldFill = (button: Element): SVGGraphicsElement => {
  const fill = button.querySelector(".pluto-symbol-hold__fill");
  if (!(fill instanceof SVGGraphicsElement)) throw new Error("hold fill not drawn");
  return fill;
};

interface HoldFillPaint {
  display: string;
  animation: string;
  fill: string;
  box: xy.XY & dimensions.Dimensions;
}

const readHoldFill = (button: Element): HoldFillPaint => {
  const fill = findHoldFill(button);
  const { x, y, width, height } = fill.getBBox();
  return {
    display: computed(fill, "display"),
    animation: computed(fill, "animation-name"),
    fill: computed(fill, "fill"),
    box: { x, y, width, height },
  };
};

// The element the fill's mask draws, so the fill paints only inside its shapes.
const findMaskSource = (fill: Element): Element | null => {
  const doc = fill.ownerDocument;
  const maskID = /url\(#(.+)\)/.exec(fill.getAttribute("mask") ?? "")?.[1] ?? "";
  const href = doc.getElementById(maskID)?.querySelector("use")?.getAttribute("href");
  return doc.getElementById(href?.slice(1) ?? "");
};

describe("Custom.Drawing part clicks", () => {
  it("should take a click on a part with no fill after its markup changes", async () => {
    // The part has no fill, so only its click mark lets a press inside it land.
    const markup = (x: number) =>
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
      `<rect class="main" x="${x}" width="5" height="5" /></svg>`;
    const spec = {
      ...createSpec(markup(0)),
      parts: [{ key: "main", name: "Main", selectors: [".main"] }],
    };
    const clicks = { main: vi.fn() };
    const Clickable = ({ s }: { s: schematic.symbol.Spec }): ReactElement => (
      <Wrapper>
        <Primitive.Div>
          <Custom.Drawing spec={s} partClicks={clicks} />
        </Primitive.Div>
      </Wrapper>
    );
    const { container, rerender } = await render(<Clickable s={spec} />);
    await rerender(
      <Clickable s={{ ...spec, drawing: { type: "svg", markup: markup(5) } }} />,
    );
    const rect = container.querySelector("rect[x='5']");
    if (rect == null) throw new Error("new markup not mounted");
    await userEvent.click(rect);
    expect(clicks.main).toHaveBeenCalledOnce();
  });

  it.each([
    [
      "inside a closed shape",
      '<path class="main" d="M0 0 H10 V10 Z" fill="none" />',
      true,
    ],
    [
      "no inside of an open shape",
      '<path class="main" d="M0 0 H10 V10" fill="none" />',
      false,
    ],
    [
      "no inside of a polyline",
      '<polyline class="main" points="0,0 10,0 10,10" fill="none" />',
      false,
    ],
  ])(
    "should tint %s of a part while the pointer is on it",
    async (_, shape, filled) => {
      const spec = {
        ...createSpec(
          `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">${shape}</svg>`,
        ),
        parts: [{ key: "main", name: "Main", selectors: [".main"] }],
      };
      const { container } = await render(
        <Theming.Provider theme={Theming.SYNNAX_DARK}>
          <div className={CSS.BE("symbol", "container")}>
            <Primitive.Div>
              <Custom.Drawing spec={spec} partClicks={{ main: vi.fn() }} />
            </Primitive.Div>
          </div>
        </Theming.Provider>,
      );
      const rect = container.querySelector(".main");
      if (rect == null) throw new Error("drawing not mounted");
      const rest = computed(rect, "stroke");
      expect(computed(rect, "fill")).toBe("none");
      await userEvent.hover(rect);
      await expect.poll(() => computed(rect, "stroke")).not.toBe(rest);
      expect(computed(rect, "fill") !== "none").toBe(filled);
    },
  );

  it("should darken an open part more when its press is delayed", async () => {
    const spec = {
      ...createSpec(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
          '<polyline class="main" points="0,0 10,0 10,10" fill="none" /></svg>',
      ),
      parts: [{ key: "main", name: "Main", selectors: [".main"] }],
    };
    // Specs run with transitions off, so a held part shows the end of its hold at once.
    const pressedStroke = async (delay?: TimeSpan): Promise<string> => {
      const { container, unmount } = await render(
        <Theming.Provider theme={Theming.SYNNAX_DARK}>
          <div className={CSS.BE("symbol", "container")}>
            <Primitive.Div>
              <Custom.Drawing
                spec={spec}
                partClicks={{ main: vi.fn() }}
                onClickDelay={delay}
              />
            </Primitive.Div>
          </div>
        </Theming.Provider>,
      );
      const line = container.querySelector(".main");
      if (line == null) throw new Error("drawing not mounted");
      line.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, button: 0 }));
      await expect
        .poll(() => line.classList.contains(CSS.BEM("symbol", "part", "pressed")))
        .toBe(true);
      const stroke = computed(line, "stroke");
      line.dispatchEvent(new MouseEvent("mouseup", { bubbles: true, button: 0 }));
      await unmount();
      return stroke;
    };
    expect(await pressedStroke(TimeSpan.seconds(10))).not.toBe(await pressedStroke());
  });
});

describe("Custom.Drawing hold fill", () => {
  it("should fill the drawing while held, as a built-in symbol does", async () => {
    const builtin = readHoldFill(await renderHeld(BUILTIN_HOLD));
    const button = await renderCustomHeld();
    expect(readHoldFill(button)).toEqual(builtin);
    const source = findMaskSource(findHoldFill(button));
    expect(source?.querySelector("rect[stroke=red]")).not.toBeNull();
  });

  it("should not draw a box over a held custom symbol", async () => {
    const builtin = await renderHeld(BUILTIN_HOLD);
    const custom = await renderCustomHeld();
    expect(getComputedStyle(custom, "::after").content).toBe(
      getComputedStyle(builtin, "::after").content,
    );
  });
});

const BUILTIN_TOGGLE_SPEC = Custom.createBuiltin({
  family: "valve",
  svg:
    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
    '<rect class="shape" width="10" height="10"/></svg>',
  handles: [],
});

const PLAIN_DRAWING = (
  <Primitive.SVG dimensions={{ width: 10, height: 10 }}>
    <rect className="shape" width="10" height="10" />
  </Primitive.SVG>
);

const press = async (button: Element): Promise<void> => {
  button.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, button: 0 }));
  await expect.poll(() => button.classList.contains("pluto--pressed")).toBe(true);
};

const TOGGLE_STATES: [string, (button: Element) => Promise<void>][] = [
  ["hovered", userEvent.hover],
  ["pressed", press],
];

const renderToggleShape = async (
  drawing: ReactElement,
  interact: (button: Element) => Promise<void>,
): Promise<{ rest: Paint; changed: Paint }> => {
  const { container } = await render(
    <Theming.Provider theme={Theming.SYNNAX_DARK}>
      <div className={CSS.BE("symbol", "container")}>
        <Toggle.Button onClickDelay={HOLD_DELAY}>{drawing}</Toggle.Button>
      </div>
    </Theming.Provider>,
  );
  const button = container.querySelector("button");
  const shape = container.querySelector(".shape");
  if (button == null || shape == null) throw new Error("toggle not rendered");
  const paint = (): Paint => ({
    stroke: computed(shape, "stroke"),
    fill: computed(shape, "fill"),
  });
  const rest = paint();
  await interact(button);
  const changed = paint();
  await userEvent.unhover(button);
  return { rest, changed };
};

describe("Custom.Drawing built-in toggle", () => {
  it.each(TOGGLE_STATES)(
    "should tint the shapes of a %s toggle as it tints a plain drawing",
    async (_, interact) => {
      const plain = await renderToggleShape(PLAIN_DRAWING, interact);
      const builtin = await renderToggleShape(
        <Custom.Drawing spec={BUILTIN_TOGGLE_SPEC} builtin />,
        interact,
      );
      expect(plain.changed.stroke).not.toBe(plain.rest.stroke);
      expect(builtin.rest.fill).toBe("none");
      expect(builtin.changed).toEqual(plain.changed);
    },
  );
});

const BODY = '<rect width="40" height="20"/>';
const MARKER = '<rect class="marker" width="10" height="10"/>';

// Markup of a 40 by 20 drawing with a 10 by 10 marker in its top left corner.
const DRAWINGS: [string, string][] = [
  ["shapes", `${BODY}${MARKER}`],
  ["shapes beside a group", `<g>${BODY}</g>${MARKER}`],
  ["shapes with a group only in defs", `<defs><g>${BODY}</g></defs>${MARKER}`],
  [
    "a moved group",
    `${BODY}<g transform="translate(10 10)"><rect class="marker" x="-10" y="-10" width="10" height="10"/></g>`,
  ],
];

const createOrientedSpec = (drawing: string): schematic.symbol.Spec =>
  createSpec(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20">${drawing}</svg>`,
  );

// Where the marker's center lands as a fraction of the symbol's box, turned as a
// built-in symbol turns.
const MARKER_CENTERS: Record<location.Outer, xy.XY> = {
  left: { x: 0.125, y: 0.25 },
  right: { x: 0.875, y: 0.75 },
  top: { x: 0.25, y: 0.875 },
  bottom: { x: 0.75, y: 0.125 },
};

interface ContainerProps {
  orientation: location.Outer;
  children: ReactElement;
}

const CONTAINERS: [string, FC<ContainerProps>][] = [
  ["unclickable", Primitive.Div],
  ["clickable", Toggle.Button],
];

const renderMarkerCenter = async (
  spec: schematic.symbol.Spec,
  Container: FC<ContainerProps>,
  orientation: location.Outer,
  mirrored = false,
): Promise<xy.XY> => {
  const { container } = await render(
    <Container orientation={orientation}>
      <Custom.Drawing spec={spec} orientation={orientation} mirrored={mirrored} />
    </Container>,
  );
  const svg = container.querySelector("svg");
  const marker = container.querySelector(".marker");
  if (svg == null || !(marker instanceof SVGGraphicsElement))
    throw new Error("custom symbol not mounted");
  const matrix = marker.getScreenCTM();
  if (matrix == null) throw new Error("marker has no screen matrix");
  const { x, y, width, height } = marker.getBBox();
  const center = new DOMPoint(x + width / 2, y + height / 2).matrixTransform(matrix);
  const box = svg.getBoundingClientRect();
  return {
    x: (center.x - box.left) / box.width,
    y: (center.y - box.top) / box.height,
  };
};

describe("Custom.Drawing inline styles", () => {
  it("should move an inline opacity and dash offset onto attributes", async () => {
    const spec = createSpec(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
        '<g style="opacity:0.5"><path d="M0 5H10" ' +
        'style="stroke-dashoffset:2;stroke-width:3"/></g></svg>',
    );
    const { container } = await render(
      <Primitive.Div>
        <Custom.Drawing spec={spec} />
      </Primitive.Div>,
    );
    const group = container.querySelector("path")?.parentElement;
    const path = container.querySelector("path");
    expect(group?.getAttribute("opacity")).toBe("0.5");
    expect(group?.style.getPropertyValue("opacity")).toBe("");
    expect(path?.getAttribute("stroke-dashoffset")).toBe("2");
    expect(path?.style.getPropertyValue("stroke-width")).toBe("3");
  });
});

describe("Custom.Drawing layer", () => {
  const spin: schematic.symbol.Look = {
    key: "spin",
    part: "main",
    motion: { type: "spin", rate: 1 },
  };
  // Only WebKit on Apple systems has this font, and only WebKit gains from the layer.
  const LAYER = window.CSS.supports("font: -apple-system-body") ? "transform" : "auto";

  it.each([
    ["a drawing that moves", { ...SPEC, looks: [spin] }, false, LAYER],
    ["a drawing that never moves", SPEC, false, "auto"],
    ["a thumbnail of a drawing that moves", { ...SPEC, looks: [spin] }, true, "auto"],
  ])("should give %s its layer", async (_, spec, still, expected) => {
    const { container } = await render(
      <Custom.MotionProvider>
        <Primitive.Div>
          <Custom.Drawing spec={spec} still={still} />
        </Primitive.Div>
      </Custom.MotionProvider>,
    );
    expect(computed(container.querySelector("svg")!, "will-change")).toBe(expected);
  });
});

describe("Custom.Drawing orientation", () => {
  describe.each(DRAWINGS)("%s", (_, drawing) => {
    const spec = createOrientedSpec(drawing);
    describe.each(CONTAINERS)("%s symbol", (_, Container) => {
      it.each(location.OUTER_LOCATIONS)(
        "should turn the drawing to %s",
        async (orientation) => {
          const center = await renderMarkerCenter(spec, Container, orientation);
          expect(center.x).toBeCloseTo(MARKER_CENTERS[orientation].x, 3);
          expect(center.y).toBeCloseTo(MARKER_CENTERS[orientation].y, 3);
        },
      );
    });
  });
});

// Where the marker's center lands when the drawing flips across its vertical axis, then
// turns.
const MIRRORED_MARKER_CENTERS: Record<location.Outer, xy.XY> = {
  left: { x: 0.875, y: 0.25 },
  right: { x: 0.125, y: 0.75 },
  top: { x: 0.25, y: 0.125 },
  bottom: { x: 0.75, y: 0.875 },
};

describe("Custom.Drawing mirrored", () => {
  const spec = createOrientedSpec(`${BODY}${MARKER}`);

  it.each(location.OUTER_LOCATIONS)(
    "should flip the drawing before it turns to %s",
    async (orientation) => {
      const center = await renderMarkerCenter(spec, Primitive.Div, orientation, true);
      expect(center.x).toBeCloseTo(MIRRORED_MARKER_CENTERS[orientation].x, 3);
      expect(center.y).toBeCloseTo(MIRRORED_MARKER_CENTERS[orientation].y, 3);
    },
  );

  it("should keep the text of a flipped drawing readable", async () => {
    const withText = createOrientedSpec(`${BODY}<text x="5" y="10">PT</text>`);
    const { container } = await render(
      <Primitive.Div>
        <Custom.Drawing spec={withText} mirrored />
      </Primitive.Div>,
    );
    const text = container.querySelector("text");
    if (!(text instanceof SVGGraphicsElement)) throw new Error("text not mounted");
    const matrix = text.getScreenCTM();
    if (matrix == null) throw new Error("text has no screen matrix");
    expect(matrix.a).toBeGreaterThan(0);
  });

  it("should keep the transform of a text in a flipped drawing", async () => {
    const withText = createOrientedSpec(
      `${BODY}<text transform="translate(5 10)">PT</text>`,
    );
    const renderText = async (mirrored: boolean) => {
      const { container } = await render(
        <Primitive.Div>
          <Custom.Drawing spec={withText} mirrored={mirrored} />
        </Primitive.Div>,
      );
      const svg = container.querySelector("svg");
      const text = container.querySelector("text");
      if (svg == null || !(text instanceof SVGGraphicsElement))
        throw new Error("text not mounted");
      // The center of the text as fractions of the symbol's box.
      const center = (): xy.XY => {
        const box = svg.getBoundingClientRect();
        const { left, top, width, height } = text.getBoundingClientRect();
        return {
          x: (left + width / 2 - box.left) / box.width,
          y: (top + height / 2 - box.top) / box.height,
        };
      };
      return { text, center };
    };
    const plain = (await renderText(false)).center();
    const { text, center } = await renderText(true);
    expect(text.getAttribute("transform")).toBe("translate(5 10)");
    expect(text.getScreenCTM()?.a).toBeGreaterThan(0);
    // WebKit lays out the glyphs of a text a few pixels apart from one render to the
    // next, so the centers match to a twentieth of the box.
    expect(center().x).toBeCloseTo(1 - plain.x, 1);
    expect(center().y).toBeCloseTo(plain.y, 1);
    // Motion writes the transform of a text, and the text still moves.
    text.setAttribute("transform", "translate(15 10)");
    expect(center().x).toBeCloseTo(1 - plain.x - 0.25, 1);
  });

  it("should draw the text as before once the drawing turns back", async () => {
    const withText = createOrientedSpec(`${BODY}<text x="5" y="10">PT</text>`);
    const { container, rerender } = await render(
      <Primitive.Div>
        <Custom.Drawing spec={withText} mirrored />
      </Primitive.Div>,
    );
    await rerender(
      <Primitive.Div>
        <Custom.Drawing spec={withText} />
      </Primitive.Div>,
    );
    const text = container.querySelector("text");
    if (!(text instanceof SVGGraphicsElement)) throw new Error("text not mounted");
    expect(container.querySelector(`.${CSS.BE("symbol", "text")}`)).toBeNull();
    expect(text.getScreenCTM()?.a).toBeGreaterThan(0);
  });

  it("should move a handle to the mirrored spot and turn it to face out", async () => {
    const withHandle: schematic.symbol.Spec = {
      ...spec,
      handles: [{ key: "in", position: { x: 0.25, y: 0.5 }, orientation: "left" }],
    };
    // Handles draw only inside a React Flow node.
    const MirroredNode = (): ReactElement => (
      <Primitive.Div>
        <Custom.Drawing spec={withHandle} mirrored />
      </Primitive.Div>
    );
    const { container } = await render(
      <div style={{ width: 400, height: 400 }}>
        <ReactFlow
          nodes={[{ id: "n", type: "mirrored", position: { x: 0, y: 0 }, data: {} }]}
          nodeTypes={{ mirrored: MirroredNode }}
        />
      </div>,
    );
    const handle = await vi.waitUntil(() =>
      container.querySelector<HTMLElement>(".react-flow__handle"),
    );
    expect(handle.style.left).toBe("75%");
    expect(handle.getAttribute("data-handlepos")).toBe("right");
  });
});

describe("Custom.Drawing size", () => {
  const spec = { ...createOrientedSpec(BODY), scale: 2 };

  it.each([
    ["left", { width: 120, height: 60 }],
    ["top", { width: 60, height: 120 }],
  ] as const)(
    "should size the drawing by both scales when it faces %s",
    async (orientation, size) => {
      const { container } = await render(
        <Primitive.Div orientation={orientation}>
          <Custom.Drawing spec={spec} orientation={orientation} scale={1.5} />
        </Primitive.Div>,
      );
      const svg = container.querySelector("svg");
      if (svg == null) throw new Error("custom symbol not mounted");
      const { width, height } = svg.getBoundingClientRect();
      expect({ width, height }).toEqual(size);
    },
  );
});

describe("Custom.Drawing view box", () => {
  it("should draw the area of a view box that does not start at zero", async () => {
    const spec = createSpec(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="50 50 100 100"><rect x="50" y="50" width="100" height="100" fill="blue"/></svg>',
    );
    const { container } = await render(<Custom.Drawing spec={spec} />);
    const svg = container.querySelector("svg");
    const rect = container.querySelector("rect");
    if (svg == null || rect == null) throw new Error("custom symbol not mounted");
    const outer = svg.getBoundingClientRect();
    const inner = rect.getBoundingClientRect();
    expect(inner.x).toBeCloseTo(outer.x, 3);
    expect(inner.y).toBeCloseTo(outer.y, 3);
    expect(inner.width).toBeCloseTo(outer.width, 3);
  });

  it("should move the view box before the transform of the root", async () => {
    const spec = createSpec(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="50 50 100 100" transform="scale(2)"><rect x="50" y="50" width="50" height="50" fill="blue"/></svg>',
    );
    const { container } = await render(<Custom.Drawing spec={spec} />);
    const svg = container.querySelector("svg");
    const rect = container.querySelector("rect");
    if (svg == null || rect == null) throw new Error("custom symbol not mounted");
    const outer = svg.getBoundingClientRect();
    const inner = rect.getBoundingClientRect();
    expect(inner.x).toBeCloseTo(outer.x, 3);
    expect(inner.y).toBeCloseTo(outer.y, 3);
    expect(inner.width).toBeCloseTo(outer.width, 3);
  });
});

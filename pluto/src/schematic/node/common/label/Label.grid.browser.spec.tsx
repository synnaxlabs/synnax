// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import type { location } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement, ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Grid } from "@/schematic/node/common/grid";
import { Label } from "@/schematic/node/common/label";

/** cfg fills a partial label config with the schema defaults the spec does not pin. */
const cfg = (overrides: Partial<schematic.LabelConfig> = {}): schematic.LabelConfig =>
  schematic.labelConfigZ.parse(overrides);

/** props fills the props of a label that a spec does not pin. */
const props = (overrides: Partial<Label.LabelProps> = {}): Label.LabelProps => ({
  config: cfg(),
  name: "",
  onChange: () => {},
  onNameChange: () => {},
  ...overrides,
});

const NODE_KEY = "n1";

const Wrap = ({ children }: { children: ReactNode }): ReactElement => (
  <ReactFlowProvider>
    <Haul.Provider>
      <div data-id={NODE_KEY}>
        <Grid.Grid editable nodeKey={NODE_KEY}>
          {children}
        </Grid.Grid>
      </div>
    </Haul.Provider>
  </ReactFlowProvider>
);

const slot = (container: HTMLElement, loc: location.Location): HTMLElement | null =>
  container.querySelector(`.pluto-grid__item.lyra--location-${loc}`);

const labelEl = (container: HTMLElement): HTMLElement | null =>
  container.querySelector(".pluto-symbol__label");

describe("Label.Label as GridItem", () => {
  it("should keep its own class and take the drag classes of the grid", () => {
    const { container } = render(
      <ReactFlowProvider>
        <Haul.Provider>
          <div data-id={NODE_KEY}>
            <Grid.Grid editable nodeKey={NODE_KEY} onPlacesChange={() => {}}>
              <Label.Label {...props({ name: "OX-PT-01" })} />
            </Grid.Grid>
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    const el = labelEl(container)?.parentElement;
    expect(el?.classList).toContain("pluto-symbol__label-item");
    expect(el?.classList).toContain("pluto-grid__movable");
    expect(el?.classList).toContain("nodrag");
  });

  it("should round the outline that shows under the pointer", async () => {
    const { container } = await renderThemed(
      <ReactFlowProvider>
        <Haul.Provider>
          <div className="pluto-diagram lyra--editable">
            <div
              data-id={NODE_KEY}
              style={{ position: "absolute", left: 100, top: 100 }}
            >
              <Grid.Grid editable nodeKey={NODE_KEY} onPlacesChange={() => {}}>
                <Label.Label {...props({ name: "OX-PT-01" })} />
                <Grid.Item itemKey="readout" location="bottom">
                  <div data-testid="other" style={{ borderRadius: 7 }}>
                    42
                  </div>
                </Grid.Item>
              </Grid.Grid>
            </div>
          </div>
        </Haul.Provider>
      </ReactFlowProvider>,
    );
    const outlined = async (el: Element): Promise<CSSStyleDeclaration> => {
      await userEvent.hover(el, { timeout: 2000 });
      const style = getComputedStyle(el);
      expect(style.outlineStyle).toBe("solid");
      return style;
    };
    const label = container.querySelector(".pluto-symbol__label-item");
    const other = container.querySelector('[data-testid="other"]');
    if (label == null || other == null) throw new Error("no items");
    const radius = resolve("var(--pluto-border-radius)", "border-top-left-radius");
    expect(radius).not.toBe("0px");
    expect((await outlined(label)).borderTopLeftRadius).toBe(radius);
    expect((await outlined(other)).borderTopLeftRadius).toBe("7px");
  });

  describe("conditional rendering", () => {
    it("should draw the name of the node when the label has no text", () => {
      const { container } = render(
        <Wrap>
          <Label.Label {...props({ name: "OX-PT-01" })} />
        </Wrap>,
      );
      expect(labelEl(container)?.textContent).toBe("OX-PT-01");
    });

    it("should draw nothing when neither the node nor the label has text", () => {
      const { container } = render(
        <Wrap>
          <Label.Label {...props()} />
        </Wrap>,
      );
      expect(labelEl(container)).toBeNull();
    });

    it("should draw nothing when the label is hidden", () => {
      const { container } = render(
        <Wrap>
          <Label.Label
            {...props({ name: "OX-PT-01", config: cfg({ text: "PT", hidden: true }) })}
          />
        </Wrap>,
      );
      expect(labelEl(container)).toBeNull();
    });

    it("should draw its own text in place of the name", () => {
      const { container } = render(
        <Wrap>
          <Label.Label
            {...props({ name: "OX-PT-01", config: cfg({ text: "Hello" }) })}
          />
        </Wrap>,
      );
      const el = labelEl(container);
      expect(el).not.toBeNull();
      expect(el?.textContent).toBe("Hello");
    });
  });

  describe("placement", () => {
    it("should start in the top slot", () => {
      const { container } = render(
        <Wrap>
          <Label.Label {...props({ config: cfg({ text: "X" }) })} />
        </Wrap>,
      );
      expect(slot(container, "top")?.contains(labelEl(container))).toBe(true);
    });

    it.each<location.Outer>(["top", "right", "bottom", "left"])(
      "should start in the %s slot when it is given",
      (location) => {
        const { container } = render(
          <Wrap>
            <Label.Label {...props({ config: cfg({ text: "X" }), location })} />
          </Wrap>,
        );
        expect(slot(container, location)?.contains(labelEl(container))).toBe(true);
      },
    );
  });

  describe("style derivation", () => {
    it("should apply align as textAlign and forward maxInlineSize", () => {
      const { container } = render(
        <Wrap>
          <Label.Label
            {...props({
              config: cfg({ text: "X", align: "start", maxInlineSize: 200 }),
            })}
          />
        </Wrap>,
      );
      const el = labelEl(container) as HTMLElement;
      expect(el.style.textAlign).toBe("start");
      expect(el.style.maxInlineSize).toBe("200px");
    });

    it("should wrap at the default width of a parsed config", () => {
      const { container } = render(
        <Wrap>
          <Label.Label {...props({ config: cfg({ text: "X" }) })} />
        </Wrap>,
      );
      expect((labelEl(container) as HTMLElement).style.maxInlineSize).toBe("150px");
    });

    it("should apply the direction modifier class when direction is set", () => {
      const { container } = render(
        <Wrap>
          <Label.Label {...props({ config: cfg({ text: "X", direction: "y" }) })} />
        </Wrap>,
      );
      expect(labelEl(container)?.className).toContain("lyra--direction-y");
    });
  });
});

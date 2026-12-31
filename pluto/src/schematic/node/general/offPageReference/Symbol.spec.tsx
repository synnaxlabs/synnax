// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { OffPageReference } from "@/schematic/node/general/offPageReference";
import { Primitive } from "@/schematic/node/general/offPageReference/primitive";
import { Theming } from "@/theming";

const LOOK = { size: 14, weight: 400 };

const ThemeWrapper = ({ children }: PropsWithChildren): ReactElement => (
  <Theming.Provider>{children}</Theming.Provider>
);

describe("Primitive.OffPageReference", () => {
  describe("color CSS variables", () => {
    it("should set the source color var and carry the symbol-colored class", () => {
      // The --off-page-color/--off-page-text-color vars are mapped to the display/
      // contrast vars in offPageReference.css; jsdom cannot compute them, so we assert
      // the source var (the only dynamic value) and the marker class.
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} fillColor="#3774d0" />
        </ThemeWrapper>,
      );
      const arrow = container.querySelector<HTMLElement>(".pluto-arrow");
      expect(arrow?.getAttribute("class")).toContain("lyra-symbol-colored");
      // The source var carries the alpha channel so transparency survives the
      // transform.
      expect(arrow?.style.getPropertyValue("--pluto-symbol-color")).toBe(
        `${color.rgbString("#3774d0")}, ${color.opacity("#3774d0")}`,
      );
    });

    it("should leave the source color unset for a default reference", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} />
        </ThemeWrapper>,
      );
      const arrow = container.querySelector<HTMLElement>(".pluto-arrow");
      expect(arrow?.style.getPropertyValue("--pluto-symbol-color")).toBe("");
    });

    it("should pass a fully transparent color through as a choice", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} fillColor={color.TRANSPARENT} />
        </ThemeWrapper>,
      );
      const arrow = container.querySelector<HTMLElement>(".pluto-arrow");
      expect(arrow?.style.getPropertyValue("--pluto-symbol-color")).toBe("0, 0, 0, 0");
    });
  });

  describe("page type icon", () => {
    it("should render the page type's icon when linked", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} linked pageType="lineplot" />
        </ThemeWrapper>,
      );
      expect(container.querySelector(".lyra-icon--line-plot")).not.toBeNull();
    });

    it("should render the schematic icon by default when linked", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} linked />
        </ThemeWrapper>,
      );
      expect(container.querySelector(".lyra-icon--schematic")).not.toBeNull();
    });

    it("should not render an icon when not linked", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} pageType="lineplot" />
        </ThemeWrapper>,
      );
      expect(container.querySelector(".lyra-icon")).toBeNull();
    });
  });

  describe("linked fill state", () => {
    it("should add the linked class when linked", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} linked />
        </ThemeWrapper>,
      );
      expect(container.querySelector(".pluto-arrow")?.getAttribute("class")).toContain(
        "pluto--linked",
      );
    });

    it("should not add the linked class when not linked", () => {
      const { container } = render(
        <ThemeWrapper>
          <Primitive.OffPageReference look={LOOK} />
        </ThemeWrapper>,
      );
      const cls = container.querySelector(".pluto-arrow")?.getAttribute("class") ?? "";
      expect(cls.includes("pluto--linked")).toBe(false);
    });
  });
});

describe("Symbol", () => {
  const renderSymbol = (
    page?: schematic.Page,
    label: Partial<schematic.LabelConfig> = { text: "Ref" },
  ) =>
    render(
      <ThemeWrapper>
        <OffPageReference.spec.Node
          nodeKey="n1"
          selected={false}
          name="Page 2"
          onNameChange={vi.fn()}
          onConfigChange={vi.fn()}
          config={schematic.offPageReferenceNodeConfigZ.parse({
            variant: "off_page_reference",
            label,
            page,
          })}
        />
      </ThemeWrapper>,
    );

  it("should draw its name, also when the label is hidden", () => {
    const { getByText } = renderSymbol(undefined, { hidden: true });
    expect(getByText("Page 2")).toBeDefined();
  });

  it("should render linked with the page type's icon for a typed page", () => {
    const { container } = renderSymbol({ type: "lineplot", key: "abc" });
    expect(container.querySelector(".lyra-icon--line-plot")).not.toBeNull();
    expect(container.querySelector(".pluto-arrow")?.getAttribute("class")).toContain(
      "pluto--linked",
    );
  });

  it("should show the navigation tooltip when linked", () => {
    const { container } = renderSymbol({ type: "schematic", key: "abc" });
    expect(container.querySelector(".pluto-arrow")?.getAttribute("title")).toBe(
      "Double-click to navigate",
    );
  });

  it("should show no tooltip when the page is unset", () => {
    const { container } = renderSymbol();
    expect(container.querySelector(".pluto-arrow")?.hasAttribute("title")).toBe(false);
  });

  it("should render unlinked with no icon when the page is unset", () => {
    const { container } = renderSymbol();
    expect(container.querySelector(".lyra-icon")).toBeNull();
    const cls = container.querySelector(".pluto-arrow")?.getAttribute("class") ?? "";
    expect(cls.includes("pluto--linked")).toBe(false);
  });
});

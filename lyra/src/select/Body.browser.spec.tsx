// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import { fireEvent, render, type RenderResult } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import { Select } from "@/select";
import { Status } from "@/status";

// Renders an open select with no data. The props replace the defaults.
const renderEmpty = (
  props: Partial<
    Omit<Select.SingleProps<string, record.Keyed<string>>, "children">
  > = {},
) =>
  render(
    <Select.Single
      visible
      data={[]}
      onChange={vi.fn()}
      resourceName="result"
      {...props}
    >
      {() => <div>Hello</div>}
    </Select.Single>,
  );

describe("Select.Single dialog body", () => {
  it("should render the default empty content when the list has no data", () => {
    const onChange = vi.fn();
    const c = renderEmpty({ onChange });
    expect(c.getByText("No results found")).toBeTruthy();
  });

  it("should render status content when the status is not success", () => {
    const onChange = vi.fn();
    const c = renderEmpty({
      onChange,
      status: Status.create({ variant: "error", message: "Error" }),
    });
    expect(c.getByText("Error")).toBeTruthy();
  });

  it("should accept a custom empty content", () => {
    const onChange = vi.fn();
    const c = renderEmpty({ onChange, emptyContent: <div>Hello</div> });
    expect(c.getByText("Hello")).toBeTruthy();
  });

  it("should accept a string as empty content", () => {
    const onChange = vi.fn();
    const c = renderEmpty({ onChange, emptyContent: "Hello" });
    expect(c.getByText("Hello")).toBeTruthy();
  });

  it("should say that no item matches a search that finds nothing", () => {
    const c = renderEmpty({ onSearch: vi.fn(), emptyContent: "No results discovered" });
    const search = c.getByPlaceholderText("Search results...");
    fireEvent.change(search, { target: { value: "STG" } });
    expect(c.getByText('No results match "STG"')).toBeTruthy();
    expect(c.queryByText("No results discovered")).toBeNull();
    fireEvent.change(search, { target: { value: "" } });
    expect(c.getByText("No results discovered")).toBeTruthy();
  });

  it("should not deny a match while a fixed option matches the search", () => {
    const c = renderEmpty({
      onSearch: vi.fn(),
      fixedItems: (
        <Select.Item itemKey="stage" textValue="Stage">
          Stage
        </Select.Item>
      ),
    });
    fireEvent.change(c.getByPlaceholderText("Search results..."), {
      target: { value: "stage" },
    });
    expect(c.getByText("Stage")).toBeTruthy();
    expect(c.queryByText(/^No results/)).toBeNull();
  });

  it("should show no empty content under a fixed option in the list", () => {
    const c = renderEmpty({
      fixedItems: (
        <Select.Item itemKey="stage" textValue="Stage">
          Stage
        </Select.Item>
      ),
    });
    expect(c.getByText("Stage")).toBeTruthy();
    expect(c.queryByText("No results found")).toBeNull();
  });

  it("should show the empty content above an option pinned in the footer", () => {
    const c = renderEmpty({
      footer: (
        <Select.Item itemKey="none" textValue="No result">
          No result
        </Select.Item>
      ),
    });
    expect(c.getByText("No result")).toBeTruthy();
    expect(c.getByText("No results found")).toBeTruthy();
  });

  it("should ignore spaces around a search term", () => {
    const c = renderEmpty({ onSearch: vi.fn(), emptyContent: "No results discovered" });
    const search = c.getByPlaceholderText("Search results...");
    fireEvent.change(search, { target: { value: "  " } });
    expect(c.getByText("No results discovered")).toBeTruthy();
    fireEvent.change(search, { target: { value: "STG " } });
    expect(c.getByText('No results match "STG"')).toBeTruthy();
  });

  describe("list height", () => {
    const renderDialog = (data: string[], itemHeight: number) =>
      render(
        <Select.Single
          visible
          data={data}
          onChange={vi.fn()}
          itemHeight={itemHeight}
          resourceName="result"
        >
          {({ key }) => <div key={key}>{key}</div>}
        </Select.Single>,
      );
    const heightOf = (c: RenderResult) =>
      c.baseElement.querySelector<HTMLElement>(".lyra-list__scroll")?.style.height;

    it("should size the list from the rows that fit the dialog", () => {
      // 220px of room at 40px a row leaves 5 whole rows.
      const c = renderDialog(
        Array.from({ length: 20 }, (_, i) => `${i}`),
        40,
      );
      expect(heightOf(c)).toBe("213px");
    });

    it("should shrink to the data when fewer rows than fit", () => {
      const c = renderDialog(["a", "b"], 40);
      expect(heightOf(c)).toBe("93px");
    });

    it("should animate the height so the dialog grows smoothly", () => {
      const c = renderDialog(["a", "b"], 40);
      expect(c.baseElement.querySelector(".lyra-list__scroll")?.className).toContain(
        "lyra-list__scroll--animate-height",
      );
    });
  });

  describe("footer", () => {
    const renderDialog = (footer?: ReactNode) => renderEmpty({ footer });

    it("should render the footer", () => {
      const c = renderDialog(<button type="button">Create</button>);
      expect(c.getByText("Create")).toBeTruthy();
    });

    it("should keep the footer outside the scrolling list", () => {
      const c = renderDialog(<button type="button">Create</button>);
      const items = c.baseElement.querySelector(".lyra-list__scroll");
      expect(items).not.toBeNull();
      expect(items?.contains(c.getByText("Create"))).toBe(false);
    });

    it("should move the border onto the wrapper so the footer sits inside it", () => {
      const c = renderDialog(<button type="button">Create</button>);
      const body = c.baseElement.querySelector(".lyra-select__body");
      expect(body).not.toBeNull();
      expect(body?.contains(c.getByText("Create"))).toBe(true);
      expect(body?.className).toContain("lyra--bordered");
      expect(
        c.baseElement.querySelector(".lyra-list__scroll")?.className,
      ).not.toContain("lyra--bordered");
    });

    it("should keep the options mounted when the footer appears", () => {
      const renderSelect = (footer?: ReactNode) => (
        <Select.Single
          visible
          data={["a"]}
          onChange={vi.fn()}
          resourceName="result"
          footer={footer}
        >
          {({ key }) => <div key={key}>{key}</div>}
        </Select.Single>
      );
      const c = render(renderSelect());
      const option = c.getByText("a");
      c.rerender(renderSelect(<button type="button">Create</button>));
      expect(c.getByText("Create")).toBeTruthy();
      expect(c.getByText("a")).toBe(option);
    });

    it("should leave the border on the list when there is no footer", () => {
      const c = renderDialog();
      expect(c.baseElement.querySelector(".lyra-select__body")).toBeNull();
      expect(c.baseElement.querySelector(".lyra-list__scroll")?.className).toContain(
        "lyra--bordered",
      );
    });
  });
});

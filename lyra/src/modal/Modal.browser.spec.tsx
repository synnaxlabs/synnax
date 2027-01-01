// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server } from "vitest/browser";

import { Button } from "@/button";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Icon } from "@/icon";
import { Input } from "@/input";
import { Modal } from "@/modal";
import { Nav } from "@/nav";
import { Shortcut } from "@/shortcut";
import { Status } from "@/status";
import { computed, renderThemed, resolve, sideGaps, withScrollbars } from "@/styletest";
import { Tooltip } from "@/tooltip";

const renderModal = async (
  body: ReactNode = "Body",
  header: ReactNode = <Modal.Header>Title</Modal.Header>,
  footerStart?: ReactNode,
): Promise<Element> => {
  await renderThemed(
    <Shortcut.Provider>
      <Dialog.Frame variant="modal" visible>
        <Modal.Frame>
          {header}
          <Modal.Body>{body}</Modal.Body>
          <Modal.Footer>
            {footerStart != null && <Nav.Bar.Start>{footerStart}</Nav.Bar.Start>}
            <Nav.Bar.End>
              <Button.Button>Save</Button.Button>
            </Nav.Bar.End>
          </Modal.Footer>
        </Modal.Frame>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  const surface = page
    .getByRole("dialog")
    .element()
    .querySelector(`.${CSS.B("modal")}`);
  assert(surface != null);
  return surface;
};

const Growing = () => {
  const [height, setHeight] = useState(100);
  return (
    <div data-testid="growing" style={{ height, flexShrink: 0 }}>
      <button onClick={() => setHeight(3000)}>Grow</button>
    </div>
  );
};

const px = (el: Element, property: string): number =>
  parseFloat(computed(el, property));

const part = (parent: Element, block: string, element: string): Element =>
  parent.querySelector(`.${CSS.BE(block, element)}`)!;

describe("Modal", () => {
  it("should inset the header and the footer bottom by one shared amount", async () => {
    const modal = await renderModal();
    const header = part(modal, "modal", "header");
    const footer = part(modal, "modal", "footer");
    const inset = px(header, "padding-top");
    expect(inset).toBeGreaterThan(0);
    expect(px(header, "padding-bottom")).toBe(inset);
    expect(px(part(header, "navbar", "content"), "padding-left")).toBe(inset);
    expect(px(footer, "padding-bottom")).toBe(inset);
  });

  it("should end the footer buttons on the content edge of the body", async () => {
    const modal = await renderModal();
    const body = part(modal, "modal", "body");
    const contentEdge = body.getBoundingClientRect().right - px(body, "padding-right");
    const save = page.getByRole("button", { name: "Save" }).element();
    expect(save.getBoundingClientRect().right).toBe(contentEdge);
  });

  it("should fit the window and scroll a tall body", async () => {
    const modal = await renderModal(
      <div style={{ height: 3000, flexShrink: 0 }}>Tall</div>,
    );
    await expect
      .poll(() => modal.getBoundingClientRect().bottom)
      .toBeLessThanOrEqual(window.innerHeight);
    const body = part(modal, "modal", "body");
    expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
    expect(computed(body, "overflow-y")).toBe("auto");
  });

  it("should keep the place of its content when the body starts to scroll", async () => {
    await withScrollbars(async () => {
      const modal = await renderModal(<Growing />);
      const body = part(modal, "modal", "body");
      const content = page.getByTestId("growing").element();
      const short = sideGaps(content, body);
      expect(body.scrollHeight).toBe(body.clientHeight);
      await page.getByRole("button", { name: "Grow" }).click();
      expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
      expect(sideGaps(content, body)).toEqual(short);
      expect(body.scrollWidth).toBe(body.clientWidth);
    });
  });

  it("should keep a section gap under a title in a field when an error shows", async () => {
    const message = "A channel named tank_time already exists";
    const Fields = () => {
      const [error, setError] = useState<string>();
      return (
        <>
          <Input.Item helpText={error} status={error != null ? "error" : "success"}>
            <Input.Text level="h2" variant="text" value="tank" onChange={vi.fn()} />
          </Input.Item>
          <Input.Item label="Description">
            <Input.Text value="" onChange={vi.fn()} />
          </Input.Item>
          <button onClick={() => setError(message)}>Refuse</button>
        </>
      );
    };
    const surface = await renderModal(<Fields />);
    await document.fonts.ready;
    const title = surface.querySelector(".lyra-input");
    const next = screen.getByText("Description").closest(".lyra-input__item");
    assert(title != null && next != null);
    const edges = () => ({
      title: title.getBoundingClientRect().bottom,
      next: next.getBoundingClientRect().top,
    });
    const before = edges();
    const gap = parseFloat(resolve("var(--pluto-section-gap)", "width"));
    expect(before.next - before.title).toBeCloseTo(gap, 0);
    fireEvent.click(screen.getByText("Refuse"));
    const text = document.createRange();
    text.selectNodeContents(await screen.findByText(message));
    expect(edges()).toEqual(before);
    const { top, bottom } = text.getBoundingClientRect();
    expect(top).toBeGreaterThanOrEqual(before.title);
    expect(before.next - bottom).toBeGreaterThan(top - before.title);
  });

  it("should start a status that leads the footer on the content edge of the body", async () => {
    const modal = await renderModal(
      "Body",
      undefined,
      <Status.Summary
        variant="warning"
        message="Driver not running"
        description="Start the Driver."
        center={false}
      />,
    );
    const body = part(modal, "modal", "body");
    const contentEdge = body.getBoundingClientRect().left + px(body, "padding-left");
    const summary = part(modal, "status", "summary");
    expect(summary.getBoundingClientRect().left).toBe(contentEdge);
  });

  it("should start a status with no description on the content edge of the body", async () => {
    const modal = await renderModal(
      "Body",
      undefined,
      <Status.Summary variant="error" message="Upload failed" />,
    );
    const body = part(modal, "modal", "body");
    const contentEdge = body.getBoundingClientRect().left + px(body, "padding-left");
    const text = part(modal, "status", "text");
    expect(text.getBoundingClientRect().left).toBe(contentEdge);
  });

  it("should keep a long status off the footer buttons", async () => {
    const modal = await renderModal(
      "Body",
      undefined,
      <Status.Summary
        variant="error"
        message="Upload failed"
        description={"The server refused the file. ".repeat(20)}
      />,
    );
    const summary = part(modal, "status", "summary").getBoundingClientRect();
    const save = page.getByRole("button", { name: "Save" }).element();
    const inset = px(part(modal, "modal", "footer"), "padding-bottom");
    expect(save.getBoundingClientRect().left - summary.right).toBeCloseTo(inset);
  });

  it("should keep the close button in the header when the badge is too wide", async () => {
    await page.viewport(400, 600);
    const badge = (
      <span style={{ minWidth: 0, overflow: "hidden", whiteSpace: "nowrap" }}>
        {"location ".repeat(40)}
      </span>
    );
    const modal = await renderModal(
      "Body",
      <Modal.Header badge={badge}>Title</Modal.Header>,
    );
    const header = part(modal, "modal", "header");
    const close = page.getByRole("button", { name: "Close" }).element();
    expect(close.getBoundingClientRect().right).toBeLessThanOrEqual(
      header.getBoundingClientRect().right,
    );
  });

  it("should fade a long name before the close button and keep the last segment whole", async () => {
    const initial = server.config.browser.viewport;
    onTestFinished(async () => await page.viewport(initial.width, initial.height));
    await page.viewport(400, 600);
    const modal = await renderModal(
      "Body",
      <Modal.Header>
        {[
          "skid_a_inlet_line_pressure_transducer_behind_the_strainer",
          "Edit description",
        ]}
      </Modal.Header>,
    );
    const breadcrumb = modal.querySelector(`.${CSS.B("breadcrumb")}`);
    assert(breadcrumb != null);
    const [name, last] = breadcrumb.querySelectorAll(
      `.${CSS.BE("breadcrumb", "segment")}`,
    );
    assert(name != null && last != null);
    const close = page.getByRole("button", { name: "Close" }).element();
    expect(breadcrumb.getBoundingClientRect().right).toBeLessThanOrEqual(
      close.getBoundingClientRect().left,
    );
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    const width = last.getBoundingClientRect().width;
    await page.viewport(1200, 600);
    expect(name.scrollWidth).toBe(name.clientWidth);
    expect(last.getBoundingClientRect().width).toBe(width);
  });
});

describe("Modal", () => {
  const renderModal = (ui: ReactNode, onVisibleChange = vi.fn()) => ({
    ...render(
      <Shortcut.Provider>
        <Dialog.Frame variant="modal" visible onVisibleChange={onVisibleChange}>
          {ui}
        </Dialog.Frame>
      </Shortcut.Provider>,
    ),
    onVisibleChange,
  });

  describe("Frame", () => {
    it.each([
      ["the title in its header", {}, "Channel Create"],
      ["the label it is given", { "aria-label": "New channel" }, "New channel"],
      ["the element it points to", { "aria-labelledby": "question" }, "Which one?"],
    ])("should take its name from %s", (_, props, name) => {
      renderModal(
        <Modal.Frame {...props}>
          <Modal.Header>Channel.Create</Modal.Header>
          <p id="question">Which one?</p>
        </Modal.Frame>,
      );
      expect(screen.getByRole("dialog", { name })).toBeTruthy();
    });

    it("should render children inside the modal element and forward className", () => {
      const { baseElement } = renderModal(
        <Modal.Frame className="extra">
          <span>frame body</span>
        </Modal.Frame>,
      );
      const el = baseElement.querySelector(".lyra-modal");
      expect(el).not.toBeNull();
      expect(el?.className).toContain("extra");
      expect(screen.getByText("frame body")).toBeTruthy();
    });
  });

  describe("Header", () => {
    it("should split a dotted name into one breadcrumb segment per part", () => {
      renderModal(<Modal.Header>Group.Channel.Name</Modal.Header>);
      expect(screen.getByText("Group")).toBeTruthy();
      expect(screen.getByText("Channel")).toBeTruthy();
      expect(screen.getByText("Name")).toBeTruthy();
    });

    it("should keep pre-split segments whole even when they contain dots", () => {
      renderModal(<Modal.Header>{["Role", "Assign", "user.name"]}</Modal.Header>);
      expect(screen.getByText("user.name")).toBeTruthy();
    });

    it("should draw the last segment at full contrast", () => {
      renderModal(<Modal.Header>Channel.Create</Modal.Header>);
      expect(screen.getByText("Channel").className).toContain("lyra--color-9");
      expect(screen.getByText("Create").className).toContain("lyra--color-11");
    });

    it("should frame the icon in a tile, with no separator after it", () => {
      const withIcon = renderModal(
        <Modal.Header icon={<Icon.Add className="test-icon" />}>Title</Modal.Header>,
      );
      expect(
        withIcon.baseElement.querySelector(".lyra-icon-tile > .test-icon"),
      ).not.toBeNull();
      expect(
        withIcon.baseElement.querySelector(".lyra-breadcrumb__separator"),
      ).toBeNull();
      withIcon.unmount();
      const withoutIcon = renderModal(<Modal.Header>Title</Modal.Header>);
      expect(withoutIcon.baseElement.querySelector(".test-icon")).toBeNull();
    });

    it("should show the badge after the breadcrumb", () => {
      renderModal(
        <Modal.Header badge={<span>USB</span>}>{["Configure", "T7"]}</Modal.Header>,
      );
      const title = screen.getByText("T7");
      const badge = screen.getByText("USB");
      expect(badge.closest(".lyra-breadcrumb")).toBeNull();
      expect(
        title.compareDocumentPosition(badge) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });

    it("should name the close action and its escape key in the tooltip", async () => {
      renderModal(
        <Tooltip.Config delay={0}>
          <Modal.Header>Title</Modal.Header>
        </Tooltip.Config>,
      );
      const close = screen.getByLabelText("Close");
      close.getBoundingClientRect = () => new DOMRect(100, 100, 24, 24);
      fireEvent.pointerOver(close, { pointerType: "mouse" });
      const tip = await waitFor(() => {
        const el = document.querySelector<HTMLElement>(".lyra-tooltip");
        if (el == null) throw new Error("tooltip did not open");
        return el;
      });
      expect(tip.textContent).toBe("CloseEsc");
    });

    it("should close the enclosing dialog from the close button", () => {
      const { onVisibleChange } = renderModal(<Modal.Header>Title</Modal.Header>);
      fireEvent.click(screen.getByLabelText("Close"));
      expect(onVisibleChange).toHaveBeenCalledWith(false);
    });

    it("should omit the close button when hidden", () => {
      renderModal(<Modal.Header closeHidden>Title</Modal.Header>);
      expect(screen.queryByLabelText("Close")).toBeNull();
    });

    it("should not close the enclosing dialog from a disabled close button", () => {
      const { onVisibleChange } = renderModal(
        <Modal.Header closeDisabled>Title</Modal.Header>,
      );
      const close = screen.getByLabelText("Close");
      expect(close).toHaveAttribute("aria-disabled", "true");
      fireEvent.click(close);
      expect(onVisibleChange).not.toHaveBeenCalled();
    });
  });

  describe("Body", () => {
    it("should render children inside the modal body element", () => {
      const { baseElement } = renderModal(
        <Modal.Body className="extra">body content</Modal.Body>,
      );
      const el = baseElement.querySelector(".lyra-modal__body");
      expect(el?.className).toContain("extra");
      expect(screen.getByText("body content")).toBeTruthy();
    });

    it("should stack its children one field gap apart by default", () => {
      const { baseElement } = renderModal(<Modal.Body>body</Modal.Body>);
      const el = baseElement.querySelector(".lyra-modal__body");
      expect(el?.className).toContain("lyra--field-gap");
    });

    it.each([
      ["gap", { gap: "small" }],
      ["pack", { pack: true }],
      ["empty", { empty: true }],
    ] as const)(
      "should leave the spacing to %s when the caller sets it",
      (_, props) => {
        const { baseElement } = renderModal(<Modal.Body {...props}>body</Modal.Body>);
        const el = baseElement.querySelector(".lyra-modal__body");
        expect(el?.className).not.toContain("lyra--field-gap");
      },
    );
  });

  describe("Footer", () => {
    it("should render children inside the modal footer element", () => {
      const { baseElement } = renderModal(
        <Modal.Footer className="extra">footer content</Modal.Footer>,
      );
      const el = baseElement.querySelector(".lyra-modal__footer");
      expect(el?.className).toContain("extra");
      expect(screen.getByText("footer content")).toBeTruthy();
    });
  });
});

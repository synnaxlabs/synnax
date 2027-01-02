// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { lazy, type PropsWithChildren, type ReactElement, useState } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Modals } from "@/platform/modals";
import {
  createModalWrapper,
  isModalDrawn,
  pressEscape,
  renderWithModals,
} from "@/platform/modals/testutil";
import { Session } from "@/session";

interface OpenerProps {
  text: string;
}

const Content: Modals.Content<OpenerProps, void> = ({ text, close }) => (
  <div>
    <span>{text}</span>
    <Button.Button onClick={() => close()}>close-{text}</Button.Button>
  </div>
);

const useOpen = Modals.create(Content);

const Opener = ({ text }: OpenerProps): ReactElement => {
  const open = useOpen();
  return <Button.Button onClick={() => open({ text })}>open-{text}</Button.Button>;
};

interface PendingProps {
  pending: boolean;
}

const PendingContent: Modals.Content<PendingProps, void> = ({ pending }) => {
  const drawn = Modals.usePending(pending);
  return (
    <Modal.Frame aria-label="Pending">
      <span>{drawn ? "Drawn" : "Unseen"}</span>
    </Modal.Frame>
  );
};

const useOpenPending = Modals.create(PendingContent);

const PendingOpener = ({ pending }: PendingProps): ReactElement => {
  const open = useOpenPending();
  return <Button.Button onClick={() => open({ pending })}>open</Button.Button>;
};

const clickText = (text: string): void => {
  const el = screen.getByText(text).closest("button") ?? screen.getByText(text);
  fireEvent.click(el);
};

/** @returns true when the element is the topmost one at its own center. */
const onTop = (el: Element): boolean => {
  const { left, top, width, height } = el.getBoundingClientRect();
  const hit = document.elementFromPoint(left + width / 2, top + height / 2);
  return hit != null && el.contains(hit);
};

describe("Stack", () => {
  it("should render nothing when no modals are open", () => {
    renderWithModals(<Opener text="A" />);
    expect(screen.queryByText("A")).toBeNull();
  });

  it("should mount a modal for each open entry", async () => {
    renderWithModals(
      <>
        <Opener text="A" />
        <Opener text="B" />
      </>,
    );
    clickText("open-A");
    clickText("open-B");
    await waitFor(() => {
      expect(screen.getByText("A")).toBeTruthy();
      expect(screen.getByText("B")).toBeTruthy();
    });
  });

  it("should paint the newest modal above the older modal and the page", async () => {
    const Framed: Modals.Content<OpenerProps, void> = ({ text }) => (
      <Modal.Frame>
        <span>framed-{text}</span>
      </Modal.Frame>
    );
    const useOpenFramed = Modals.create(Framed);
    const FramedOpener = ({ text }: OpenerProps): ReactElement => {
      const open = useOpenFramed();
      return <Button.Button onClick={() => open({ text })}>open-{text}</Button.Button>;
    };
    renderWithModals(
      <>
        <FramedOpener text="A" />
        <FramedOpener text="B" />
      </>,
    );
    const opener = screen.getByText("open-A");
    clickText("open-A");
    clickText("open-B");
    expect(onTop(await screen.findByText("framed-B"))).toBe(true);
    expect(onTop(screen.getByText("framed-A"))).toBe(false);
    expect(onTop(opener)).toBe(false);
  });

  it("should remove only the dismissed modal from the DOM", async () => {
    renderWithModals(
      <>
        <Opener text="A" />
        <Opener text="B" />
      </>,
    );
    clickText("open-A");
    clickText("open-B");
    await waitFor(() => expect(screen.getByText("A")).toBeTruthy());
    clickText("close-A");
    await waitFor(() => expect(screen.queryByText("A")).toBeNull());
    expect(screen.getByText("B")).toBeTruthy();
  });

  it("should ignore the second click of the double click that opened it", async () => {
    renderWithModals(<Opener text="A" />);
    fireEvent.click(screen.getByText("open-A"), { detail: 1 });
    const button = await screen.findByText("close-A");
    fireEvent.mouseDown(button, { detail: 2 });
    fireEvent.click(button, { detail: 2 });
    expect(screen.getByText("A")).toBeTruthy();
    fireEvent.mouseDown(button, { detail: 1 });
    fireEvent.click(button, { detail: 1 });
    await waitFor(() => expect(screen.queryByText("A")).toBeNull());
  });

  it("should dismiss a modal when its dialog requests close", async () => {
    const DialogCloser: Modals.Content<Record<never, never>, void> = () => {
      const { close } = Dialog.useContext();
      return <Button.Button onClick={() => close()}>dialog-close</Button.Button>;
    };
    const useOpenCloser = Modals.create(DialogCloser);
    const CloserOpener = (): ReactElement => {
      const open = useOpenCloser();
      return <Button.Button onClick={() => open()}>open-closer</Button.Button>;
    };
    renderWithModals(<CloserOpener />);
    clickText("open-closer");
    await waitFor(() => expect(screen.getByText("dialog-close")).toBeTruthy());
    clickText("dialog-close");
    await waitFor(() => expect(screen.queryByText("dialog-close")).toBeNull());
  });

  it("should suspense-render lazily loaded modal content", async () => {
    const Lazy = lazy(async () => ({
      default: (): ReactElement => <span>lazy loaded</span>,
    }));
    const LazyContent: Modals.Content<Record<never, never>, void> = () => <Lazy />;
    const useOpenLazy = Modals.create(LazyContent);
    const LazyOpener = (): ReactElement => {
      const open = useOpenLazy();
      return <Button.Button onClick={() => open()}>open-lazy</Button.Button>;
    };
    renderWithModals(<LazyOpener />);
    clickText("open-lazy");
    await waitFor(() => expect(screen.getByText("lazy loaded")).toBeTruthy());
  });

  it("should show a crash of the modal content inside its dialog", async () => {
    const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
    const Crash: Modals.Content<Record<never, never>, void> = () => {
      throw new Error("boom");
    };
    const useOpenCrash = Modals.create(Crash);
    const CrashOpener = (): ReactElement => {
      const open = useOpenCrash();
      return <Button.Button onClick={() => open()}>open-crash</Button.Button>;
    };
    renderWithModals(<CrashOpener />);
    clickText("open-crash");
    const dialog = await screen.findByRole("dialog", { name: "Error" });
    const message = dialog.querySelector(".pluto-error-fallback__message");
    expect(message?.textContent).toBe("boom\nCore: none");
    errorSpy.mockRestore();
  });

  describe("pending", () => {
    it("should draw a modal at once when its content is not pending", async () => {
      renderWithModals(<PendingOpener pending={false} />);
      clickText("open");
      await screen.findByText("Drawn");
      expect(isModalDrawn()).toBe(true);
    });

    it("should hold a pending modal unseen, then draw it once the limit passes", () => {
      renderWithModals(<PendingOpener pending />);
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        clickText("open");
        screen.getByText("Unseen");
        expect(isModalDrawn()).toBe(false);
        act(() => {
          vi.advanceTimersByTime(299);
        });
        expect(isModalDrawn()).toBe(false);
        act(() => {
          vi.advanceTimersByTime(1);
        });
      } finally {
        vi.useRealTimers();
      }
      expect(isModalDrawn()).toBe(true);
      screen.getByText("Drawn");
    });

    it("should give the focus back to the opener on Escape while pending", async () => {
      renderWithModals(<PendingOpener pending />);
      const opener = screen.getByText("open").closest("button");
      assert(opener != null);
      opener.focus();
      // The pending limit must not pass before Escape, however slow the runner is.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        fireEvent.click(opener);
        expect(isModalDrawn()).toBe(false);
        await pressEscape();
      } finally {
        vi.useRealTimers();
      }
      await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
      expect(document.activeElement).toBe(opener);
    });
  });

  describe("keys", () => {
    const Noop: Modals.Content = () => null;

    const PAGE_COMMAND = "page";
    const LISTEN_COMMAND = "listen";

    interface ListenerProps {
      onRun?: () => void;
      // Closes its modal on the key.
      selfClosing?: boolean;
    }

    const Listener: Modals.Content<ListenerProps, void> = ({
      onRun,
      selfClosing = false,
      close,
    }) => {
      Shortcut.useCommand(LISTEN_COMMAND, () => {
        onRun?.();
        if (selfClosing) close();
      });
      return null;
    };

    const KEYS: Record<string, string> = {
      ControlLeft: "Control",
      Enter: "Enter",
      Escape: "Escape",
      KeyT: "t",
      KeyW: "w",
    };

    // A browser sends a key to the focused element, which a modal holds while open.
    const press = (...codes: string[]): void => {
      const target = document.activeElement ?? document.body;
      const ctrlKey = codes.includes("ControlLeft");
      const init = (code: string) => ({ code, key: KEYS[code], ctrlKey });
      for (const code of codes) fireEvent.keyDown(target, init(code));
      for (const code of [...codes].reverse()) fireEvent.keyUp(target, init(code));
    };

    /** Renders a page command inside the stack, as the window renders its page. */
    const renderPage = (key: string) => {
      const callback = vi.fn();
      const KeysWrapper = createModalWrapper({
        bindings: { [PAGE_COMMAND]: [key], [LISTEN_COMMAND]: ["Control+Enter"] },
      });
      const StackWrapper = ({ children }: PropsWithChildren): ReactElement => (
        <KeysWrapper>
          <Modals.Stack>{children}</Modals.Stack>
        </KeysWrapper>
      );
      const { result } = renderHook(
        () => {
          Shortcut.useCommand(PAGE_COMMAND, callback);
          return Session.Modals.useStore("Stack.spec");
        },
        { wrapper: StackWrapper },
      );
      return { callback, modals: result.current };
    };

    it("should withhold page keys while a modal is open", () => {
      const { callback, modals } = renderPage("Control+T");
      act(() => modals.push(Noop, {}, () => {}));
      press("ControlLeft", "KeyT");
      expect(callback).not.toHaveBeenCalled();
      act(() => modals.closeTop());
      press("ControlLeft", "KeyT");
      expect(callback).toHaveBeenCalledOnce();
    });

    it("should let only the top modal hear its keys", () => {
      const { modals } = renderPage("Control+T");
      const below = vi.fn();
      const above = vi.fn();
      act(() => {
        modals.push(Listener, { onRun: below }, () => {});
        modals.push(Listener, { onRun: above }, () => {});
      });
      press("ControlLeft", "Enter");
      expect(above).toHaveBeenCalledOnce();
      expect(below).not.toHaveBeenCalled();
      act(() => modals.closeTop());
      press("ControlLeft", "Enter");
      expect(below).toHaveBeenCalledOnce();
    });

    it("should not pass a press below when the top modal closes on it", () => {
      const { modals } = renderPage("Control+T");
      const below = vi.fn();
      act(() => {
        modals.push(Listener, { onRun: below }, () => {});
        modals.push(Listener, { selfClosing: true }, () => {});
      });
      act(() => press("ControlLeft", "Enter"));
      expect(modals.getState()).toHaveLength(1);
      expect(below).not.toHaveBeenCalled();
    });

    it("should not pass a press to the page when the last modal closes on it", () => {
      const { callback, modals } = renderPage("Control+Enter");
      act(() => modals.push(Listener, { selfClosing: true }, () => {}));
      act(() => press("ControlLeft", "Enter"));
      expect(modals.isAnyOpen()).toBe(false);
      expect(callback).not.toHaveBeenCalled();
    });

    const Saving: Modals.Content = () => {
      const [busy, setBusy] = useState(true);
      Modals.useBusy(busy);
      return (
        <Modal.Frame>
          <Button.Button onClick={() => setBusy(false)}>finish</Button.Button>
        </Modal.Frame>
      );
    };

    it("should keep a busy modal open on Escape until it is idle", () => {
      const { modals } = renderPage("Control+T");
      act(() => modals.push(Saving, {}, () => {}));
      act(() => press("Escape"));
      expect(modals.isAnyOpen()).toBe(true);
      clickText("finish");
      act(() => press("Escape"));
      expect(modals.isAnyOpen()).toBe(false);
    });

    const Unsaved: Modals.Content = () => {
      Modals.useUnsaved(() => true);
      return (
        <Modal.Frame>
          <span>edits</span>
        </Modal.Frame>
      );
    };

    it("should ask before the close key closes an unsaved modal", async () => {
      const { modals } = renderPage("Control+T");
      act(() => modals.push(Unsaved, {}, () => {}));
      act(() => press("ControlLeft", "KeyW"));
      expect(await screen.findByText("Discard unsaved edits?")).toBeDefined();
      clickText("Keep editing");
      await waitFor(() => expect(modals.getState()).toHaveLength(1));
      act(() => press("Escape"));
      await screen.findByText("Discard unsaved edits?");
      clickText("Discard");
      await waitFor(() => expect(modals.isAnyOpen()).toBe(false));
    });

    it("should keep a busy modal open on the close key", () => {
      const { callback, modals } = renderPage("Control+W");
      act(() => modals.push(Saving, {}, () => {}));
      act(() => press("ControlLeft", "KeyW"));
      expect(modals.isAnyOpen()).toBe(true);
      expect(callback).not.toHaveBeenCalled();
    });

    it("should close the top modal on the close key, out of the page's hearing", () => {
      const { callback, modals } = renderPage("Control+W");
      act(() => {
        modals.push(Noop, {}, () => {});
        modals.push(Noop, {}, () => {});
      });
      act(() => press("ControlLeft", "KeyW"));
      expect(modals.getState()).toHaveLength(1);
      act(() => press("ControlLeft", "KeyW"));
      expect(modals.isAnyOpen()).toBe(false);
      expect(callback).not.toHaveBeenCalled();
      press("ControlLeft", "KeyW");
      expect(callback).toHaveBeenCalledOnce();
    });
  });
});

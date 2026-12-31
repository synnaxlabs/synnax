// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection, Synnax } from "@synnaxlabs/client";
import { type Clock, ClockProvider } from "@synnaxlabs/lyra/hooks";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { aether } from "@synnaxlabs/pluto/ether";
import { deep, TimeStamp } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  renderHook,
  type RenderHookResult,
  type RenderOptions,
  type RenderResult,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement, ReactNode } from "react";
import { Provider } from "react-redux";
import { expect } from "vitest";

import { Analytics } from "@/platform/analytics";
import { Command } from "@/platform/command";
import { Modals } from "@/platform/modals";
import { Portal } from "@/platform/portal";
import { createTestPortal } from "@/platform/portal/testutil";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  createMinimalStore,
  createSynnaxWrapper,
  SHORTCUT_OS,
  type TestStore,
} from "@/testutil";

const PORTAL = createTestPortal().client;

const BINDINGS = Command.createBindings(Modals.COMMANDS);

// Modal content mounts inside an error Boundary that reads the layout slice, so the
// stack needs a Redux Provider even though modals themselves live in a separate store.
const store = createMinimalStore({
  reducer: Session.reducer,
  preloadedState: deep.copy(Session.ZERO_STATE),
});

export interface ModalWrapperOptions {
  /** Connection status the Synnax context reports; defaults to disconnected. */
  connectionStatus?: connection.Status;
  /** Keys for commands a spec provides, beside the modal keys. */
  bindings?: Record<string, string[]>;
}

/** Builds the provider stack of {@link Wrapper} with the given options. */
export const createModalWrapper = ({
  connectionStatus,
  bindings,
}: ModalWrapperOptions = {}): FC<PropsWithChildren> => {
  const Base = createSynnaxWrapper({ client: null, connectionStatus });
  const keys = { ...BINDINGS, ...bindings };
  const InnerWrapper: FC<PropsWithChildren> = ({ children }): ReactElement => (
    <Base>
      <Portal.Provider client={PORTAL}>
        <Provider store={store}>
          <Shortcut.Provider bindings={keys} os={SHORTCUT_OS}>
            <Session.Modals.Context>{children}</Session.Modals.Context>
          </Shortcut.Provider>
        </Provider>
      </Portal.Provider>
    </Base>
  );
  InnerWrapper.displayName = "Wrapper";
  return InnerWrapper;
};

/**
 * The provider stack every modal spec renders within: the proven Pluto-rendering Synnax
 * wrapper (with a null client, since modals never touch the Core), a portal that cannot
 * be reached, a Redux Provider backing the error Boundary, the modal keys, and the
 * per-window modal store Provider.
 */
const Wrapper = createModalWrapper();

export interface RenderWithModalsOptions {
  /** Connection status the Synnax context reports; defaults to disconnected. */
  connectionStatus?: connection.Status;
}

/**
 * Renders ui inside a live {@link Modals.Stack} within {@link Wrapper}, as the window
 * renders its page, so modals pushed during the test actually mount. Modals portal to
 * the document body; query them via the returned result's baseElement or
 * testing-library's screen.
 */
export const renderWithModals = (
  ui: ReactNode,
  { connectionStatus }: RenderWithModalsOptions = {},
): RenderResult =>
  render(<Modals.Stack>{ui}</Modals.Stack>, {
    wrapper:
      connectionStatus == null ? Wrapper : createModalWrapper({ connectionStatus }),
  });

/** The value a modal hook yields, paired with the live store backing it. */
export interface ModalHookHandle<T> {
  hook: T;
  store: Session.Modals.Store;
}

/**
 * Renders a modal hook (an opener or prompt hook) within {@link Wrapper} and returns
 * its value alongside the window's modal store, letting a spec invoke the opener and
 * inspect or settle the resulting stack directly.
 */
export const renderModalHook = <T,>(
  useHook: () => T,
): RenderHookResult<ModalHookHandle<T>, undefined> => {
  const useHandle = () => ({ hook: useHook(), store: Session.Modals.useStore("test") });
  return renderHook(useHandle, { wrapper: Wrapper });
};

/**
 * Presses Escape through the browser driver. A native modal dialog sees only a real key
 * press, which the browser sends from wherever the focus is.
 */
export const pressEscape = async (): Promise<void> => {
  await act(async () => {
    // jsdom specs import this file too, and vitest/browser loads only in a browser.
    // The import yields to timers, so it runs inside the act scope.
    const { userEvent } = await import("vitest/browser");
    await userEvent.keyboard("{Escape}");
  });
};

/** Focuses the field and presses Enter through the browser driver, as a user does. */
export const pressEnterIn = async (field: HTMLElement): Promise<void> => {
  await act(async () => {
    const { userEvent } = await import("vitest/browser");
    field.focus();
    await userEvent.keyboard("{Enter}");
  });
};

/**
 * Pulls the close callback the store bound into the topmost modal's rendered content.
 */
export const closeOf = (
  store: Session.Modals.Store,
): Session.Modals.ContentProps["close"] =>
  (store.getState().at(-1)?.render() as ReactElement<Session.Modals.ContentProps>).props
    .close;

export interface RenderModalOpenerOptions extends Pick<RenderOptions, "onCaughtError"> {
  /** Client backing the Console wrapper; null (default) for Core-free specs. */
  client?: Synnax | null;
  preloadedState?: ConsolePreloadedState;
  store?: TestStore;
  /** Extra Aether components merged over the default Console test registry. */
  additionalRegistry?: aether.ComponentRegistry;
  /** Receives every event the modal reports; discards them by default. */
  analytics?: Analytics.Sink;
  /** Extra siblings rendered alongside the modal stack, e.g. CaptureStatuses. */
  extra?: ReactNode;
  /** Wraps the hook but not the modal stack, such as a context that the hook reads. */
  provider?: FC<PropsWithChildren>;
  /** Builds the console stack. Defaults to createConsoleWrapper. */
  createWrapper?: typeof createConsoleWrapper;
  /** The keys of the commands the modal provides, for its Shortcut.Provider. */
  bindings?: Record<string, string[]>;
  /** The clock that the hook and the modals read; the real clock by default. */
  clock?: Clock;
}

export interface ModalOpenerHandle<R> {
  store: TestStore;
  /** The DOM root modals portal into. */
  baseElement: HTMLElement;
  /** The value returned by the most recent opener invocation. */
  result: () => R | undefined;
  /** Invokes the opener again (e.g. after the modal was closed). */
  reopen: () => void;
  unmount: () => void;
}

/**
 * Mounts a modal-opener hook inside the full console provider stack with a live
 * {@link Modals.Stack}, invokes the opener with args, and returns the backing store
 * plus the opener's return value (a promise for prompt-style hooks).
 */
export const renderModalOpener = async <Args extends unknown[], R>(
  useOpen: () => (...args: Args) => R,
  args: Args,
  options: RenderModalOpenerOptions = {},
): Promise<ModalOpenerHandle<R>> => {
  const {
    client = null,
    preloadedState,
    store,
    additionalRegistry,
    onCaughtError,
    analytics = Analytics.NOOP,
    extra,
    provider: HookProvider,
    createWrapper = createConsoleWrapper,
    bindings,
    clock = () => TimeStamp.now(),
  } = options;
  const { wrapper: Console, store: resolvedStore } = await createWrapper({
    client,
    preloadedState,
    store,
    additionalRegistry,
    bindings,
  });
  // The Console draws its modals under the tree provider of its root, which the change
  // dialog reads.
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <ClockProvider value={clock}>
        <Analytics.Provider sink={analytics}>
          <Tree.Provider items={{}}>
            {HookProvider == null ? children : <HookProvider>{children}</HookProvider>}
            <Modals.Stack />
            {extra}
          </Tree.Provider>
        </Analytics.Provider>
      </ClockProvider>
    </Console>
  );
  const { result, unmount } = renderHook(useOpen, { wrapper, onCaughtError });
  const box: { current?: R } = {};
  const reopen = () => {
    act(() => {
      box.current = result.current(...args);
    });
  };
  // Modal content that suspends is discarded when it opens inside a synchronous act
  // scope, so the first open needs an awaited one.
  await act(async () => {
    box.current = result.current(...args);
  });
  return {
    store: resolvedStore,
    baseElement: document.body,
    result: () => box.current,
    reopen,
    unmount,
  };
};

export interface OpenModalOptions<P> extends Pick<
  RenderModalOpenerOptions,
  "extra" | "createWrapper" | "clock"
> {
  client?: Synnax | null;
  params?: P;
}

/**
 * Opens the given modal-opener hook inside the full console provider stack with a
 * mounted modal stack, and returns the render result plus the console store. Pass a
 * real client to exercise the enabled/save path, or omit it (null) to exercise the
 * no-Core branch.
 */
export const openModal = async <P,>(
  useOpen: () => Modals.Opener<P>,
  { client = null, params, extra, createWrapper, clock }: OpenModalOptions<P> = {},
): Promise<ModalOpenerHandle<void>> =>
  await renderModalOpener(useOpen as () => (params?: P) => void, [params], {
    client,
    extra,
    createWrapper,
    clock,
  });

/**
 * Presses Ctrl+Enter, the submit key of the spec Shortcut provider, on the focused
 * element, as a browser sends it.
 */
export const pressSubmit = (): void => {
  const target = document.activeElement ?? document.body;
  fireEvent.keyDown(target, { key: "Control", code: "ControlLeft", ctrlKey: true });
  fireEvent.keyDown(target, { key: "Enter", code: "Enter", ctrlKey: true });
  fireEvent.keyUp(target, { key: "Enter", code: "Enter", ctrlKey: true });
  fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
};

/**
 * Finds the rendered button whose subtree contains the given text. Pluto buttons nest
 * their label, so role-name queries often miss them.
 */
export const findButton = (text: string | RegExp): HTMLButtonElement => {
  const btn = screen
    .getAllByText(text)
    .map((el) => el.closest<HTMLButtonElement>("button"))
    .find((b) => b != null);
  if (btn == null) throw new Error(`button with text ${String(text)} not found`);
  return btn;
};

/**
 * Finds the button with the given text in the smallest element that holds both the
 * button and the given item text. Use when a list shows the same button on each item.
 */
export const findItemButton = async (
  item: string,
  text: string,
): Promise<HTMLButtonElement> => {
  let el: HTMLElement | null = await screen.findByText(item);
  while (el != null && within(el).queryByText(text) == null) el = el.parentElement;
  const btn = el == null ? null : within(el).getByText(text).closest("button");
  if (btn == null) throw new Error(`button with text ${text} not found for ${item}`);
  return btn;
};

/**
 * Like {@link findButton}, but returns the last matching button in document order. Use
 * when a modal's button label also appears in UI mounted before the modal (e.g. a
 * statically rendered context menu item with the same text).
 */
export const findLastButton = (text: string): HTMLButtonElement => {
  const buttons = screen
    .getAllByText(text)
    .map((el) => el.closest<HTMLButtonElement>("button"))
    .filter((b) => b != null);
  const btn = buttons.at(-1);
  if (btn == null) throw new Error(`button with text ${text} not found`);
  return btn;
};

/** Waits until the last button with the text takes a click, then returns it. */
export const findLastEnabledButton = async (text: string): Promise<HTMLButtonElement> =>
  await waitFor(() => {
    const btn = findLastButton(text);
    expect(btn.getAttribute("aria-disabled")).toBeNull();
    return btn;
  });

/**
 * Finds the surface of the open modal: the box inside its native dialog that holds the
 * modal's content and class names.
 */
export const findSurface = (): HTMLElement => {
  const dialog = screen.getByRole("dialog", { hidden: true });
  const surface = dialog.querySelector<HTMLElement>(":scope > .lyra--modal");
  if (surface == null) throw new Error("modal surface not found");
  return surface;
};

/**
 * Waits for an open modal to hold the text, and returns its native dialog. It does not
 * wait for the modal to draw, which can come frames after the text, so a page that
 * stalls in between does not fail the wait. The dialog can still be unseen, and a role
 * query skips an unseen element, so query its content by text.
 */
export const findModalWithText = async (text: string): Promise<HTMLElement> =>
  await waitFor(() => {
    const dialog = screen
      .queryAllByText(text)
      .map((el) => el.closest<HTMLElement>("dialog[open]"))
      .find((d) => d != null);
    if (dialog == null) throw new Error(`no open modal holds the text ${text}`);
    return dialog;
  });

/**
 * Waits for a prompt that opens over another form, and returns its input with the
 * label. The form below holds an input with the same label.
 */
export const findPromptInput = async (label: string): Promise<HTMLInputElement> =>
  await waitFor(() => {
    const inputs = screen.getAllByLabelText<HTMLInputElement>(label);
    const input = inputs[inputs.length - 1];
    const top = Array.from(document.querySelectorAll("dialog[open]")).at(-1);
    if (inputs.length < 2 || input.closest("dialog[open]") !== top)
      throw new Error(`no prompt with the input ${label} is open over the form`);
    return input;
  });

/**
 * Whether the top open modal draws. A pending modal holds the page but draws nothing. A
 * dropdown open in the modal does not count as a second modal.
 */
export const isModalDrawn = (): boolean => {
  const modals = document.querySelectorAll("dialog[open]");
  const top = modals.item(modals.length - 1);
  if (top == null) throw new Error("no open modal");
  return getComputedStyle(top).visibility === "visible";
};

/** Finds the icon-only dismiss button a modal Header renders. */
export const findDismissButton = (): HTMLButtonElement => {
  const btn = screen
    .getAllByRole("button")
    .find((b) => b.getAttribute("aria-label") === "Close");
  if (btn == null) throw new Error("modal dismiss button not found");
  return btn as HTMLButtonElement;
};

/** Finds the checkbox input backing the Pluto switch field with the given label. */
export const getSwitch = (label: string): HTMLInputElement => {
  const input = screen
    .getByText(label)
    .closest("*")
    ?.parentElement?.querySelector<HTMLInputElement>("input[type='checkbox']");
  if (input == null) throw new Error(`switch ${label} not found`);
  return input;
};

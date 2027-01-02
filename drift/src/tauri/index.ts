// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Action, UnknownAction } from "@reduxjs/toolkit";
import { box, deep, dimensions, runtime, scheduler, TimeSpan, xy } from "@synnaxlabs/x";
import {
  emit,
  type Event as TauriEvent,
  listen,
  TauriEvent as TauriEventKey,
  type UnlistenFn,
} from "@tauri-apps/api/event";
import {
  getAllWebviewWindows,
  getCurrentWebviewWindow,
  WebviewWindow,
} from "@tauri-apps/api/webviewWindow";
import {
  availableMonitors,
  type BackgroundThrottlingPolicy,
  LogicalPosition,
  LogicalSize,
  type PhysicalPosition,
  type PhysicalSize,
} from "@tauri-apps/api/window";
import * as z from "zod";

import type { Event, Runtime } from "@/runtime";
import { decode, encode } from "@/serialization";
import {
  runtimeSetWindowProps,
  type RuntimeSetWindowProsPayload,
  type StoreState,
} from "@/state";
import { MAIN_WINDOW, type WindowProps } from "@/window";

const actionEvent = "drift://action";
const tauriError = "tauri://error";
const tauriCreated = "tauri://created";
const destroyedKey = (label: string): string =>
  `${TauriEventKey.WINDOW_DESTROYED}/${label}`;
const notFound = (key: string): Error => new Error(`Window not found: ${key}`);

// Prevent the user or a programming error from creating a tiny window.
const MIN_DIM = 250;

// On Windows and Linux, the OS does not automatically reposition windows when a monitor
// is disconnected. We poll for monitor changes and move off-screen windows back onto a
// visible display.
const MONITOR_CHANGE_POLL_INTERVAL = TimeSpan.seconds(1);

const clampDims = (dims?: dimensions.Dimensions): dimensions.Dimensions | undefined => {
  if (dims == null) return undefined;
  return {
    width: Math.max(dims.width, MIN_DIM),
    height: Math.max(dims.height, MIN_DIM),
  };
};

const capWindowDimensions = (
  props: Omit<WindowProps, "key">,
): Omit<WindowProps, "key"> => {
  const { size, maxSize } = props;
  return { ...props, maxSize: clampDims(maxSize), size: clampDims(size) };
};

const monitorBoxes = async (): Promise<box.Box[]> => {
  const monitors = await availableMonitors();
  return monitors.map((monitor) => {
    const pos = parsePosition(monitor.position, monitor.scaleFactor);
    const dims = parseSize(monitor.size, monitor.scaleFactor);
    return box.construct(pos, dims);
  });
};

const isPositionVisible = async (position: xy.XY): Promise<boolean> => {
  const boxes = await monitorBoxes();
  return boxes.some((b) => box.contains(b, position));
};

// Tauri exports its policy enum as a type only.
const backgroundThrottlingZ = z.custom<BackgroundThrottlingPolicy>(
  (v) => v === "disabled" || v === "throttle" || v === "suspend",
);

export interface TauriRuntimeProps {
  /** The window this runtime drives. Defaults to the current window. */
  window?: WebviewWindow;
  /** Where macOS draws the window controls in each window the runtime creates. */
  trafficLightPosition?: xy.XY;
  /**
   * How the webview of each window the runtime creates runs while the window is
   * hidden. Applies on macOS 14 and later. Defaults to Tauri's default, which suspends
   * the webview.
   */
  backgroundThrottling?: "disabled" | "throttle" | "suspend";
  /**
   * Runs before the runtime closes the window with the given label. The window stays
   * open until it resolves.
   */
  beforeClose?: (label: string) => Promise<void>;
}

/** A Tauri backed implementation of the drift Runtime. */
export class TauriRuntime<
  S extends StoreState,
  A extends Action = UnknownAction,
> implements Runtime<S, A> {
  private readonly win: WebviewWindow;
  private readonly trafficLightPosition?: LogicalPosition;
  private readonly backgroundThrottling?: BackgroundThrottlingPolicy;
  private readonly beforeClose?: (label: string) => Promise<void>;
  private unsubscribe: Record<string, UnlistenFn>;
  private monitorChangePoll: NodeJS.Timeout | null = null;
  private handleDestroyed?: (label: string) => void;

  constructor({
    window,
    trafficLightPosition,
    backgroundThrottling,
    beforeClose,
  }: TauriRuntimeProps = {}) {
    this.win = window ?? getCurrentWebviewWindow();
    this.backgroundThrottling = backgroundThrottlingZ
      .optional()
      .parse(backgroundThrottling);
    this.beforeClose = beforeClose;
    if (trafficLightPosition != null)
      this.trafficLightPosition = new LogicalPosition(
        trafficLightPosition.x,
        trafficLightPosition.y,
      );
    this.unsubscribe = {};
  }

  async configure(): Promise<void> {
    this.startMonitorChangePoll();
  }

  private startMonitorChangePoll(): void {
    // macOS automatically repositions windows when a monitor is disconnected, so we
    // only need this on Windows and Linux.
    if (runtime.getOS() === "macOS") return;
    if (this.monitorChangePoll != null) clearInterval(this.monitorChangePoll);
    this.monitorChangePoll = setInterval(() => {
      this.repositionIfOffScreen().catch((err: unknown) => {
        console.error(`failed to reposition off-screen window ${this.win.label}`, err);
      });
    }, MONITOR_CHANGE_POLL_INTERVAL.milliseconds);
  }

  private async repositionIfOffScreen(): Promise<void> {
    if (await this.win.isMinimized()) return;
    const scaleFactor = await this.win.scaleFactor();
    const position = parsePosition(await this.win.innerPosition(), scaleFactor);
    const visible = await isPositionVisible(position);
    if (!visible) await this.win.center();
  }

  label(): string {
    return this.win.label;
  }

  isMain(): boolean {
    return this.win.label === MAIN_WINDOW;
  }

  release(): void {
    for (const f of Object.values(this.unsubscribe)) f?.();
    if (this.monitorChangePoll != null) clearInterval(this.monitorChangePoll);
    this.unsubscribe = {};
  }

  async emit(
    event_: Omit<Event<S, A>, "emitter">,
    to?: string,
    emitter: string = this.label(),
  ): Promise<void> {
    const event = encode({ ...event_, emitter });
    if (to == null) return await emit(actionEvent, event);
    const win = await WebviewWindow.getByLabel(to);
    if (win == null) throw notFound(to);
    await win.emit(actionEvent, event);
  }

  async subscribe(lis: (action: Event<S, A>) => void): Promise<void> {
    this.release();
    this.startMonitorChangePoll();
    this.unsubscribe[actionEvent] = await listen<string>(
      actionEvent,
      (event: TauriEvent<string>) => lis(decode(event.payload)),
    );
    for (const entry of newWindowPropsHandlers()) await this.listenPropChange(entry);
  }

  private async listenPropChange({
    key,
    handler,
    debounce,
  }: HandlerEntry): Promise<void> {
    this.unsubscribe[key] = await this.win.listen(
      key,
      scheduler.debounce(() => {
        this.applyPropChange(handler).catch((err: unknown) =>
          console.error(
            `failed to handle window prop change "${key}" for ${this.win.label}`,
            err,
          ),
        );
      }, debounce),
    );
  }

  private async applyPropChange(handler: HandlerEntry["handler"]): Promise<void> {
    const action = await handler(this.win);
    if (action == null) return;
    await this.emit({ action: action as A }, undefined, "WHITELIST");
  }

  onCloseRequested(cb: () => void): void {
    this.win
      .onCloseRequested((e) => {
        e.preventDefault();
        cb();
      })
      .catch((err: unknown) =>
        console.error(`failed to register close handler for ${this.win.label}`, err),
      );
  }

  async onWindowDestroyed(cb: (label: string) => void): Promise<void> {
    this.handleDestroyed = cb;
    for (const win of await getAllWebviewWindows())
      if (win.label !== this.label()) await this.listenDestroyed(win);
  }

  private async listenDestroyed(win: WebviewWindow): Promise<void> {
    const { handleDestroyed } = this;
    if (handleDestroyed == null) return;
    // The event carries no label, so each window needs its own listener.
    this.unsubscribe[destroyedKey(win.label)] = await win.once(
      TauriEventKey.WINDOW_DESTROYED,
      () => {
        delete this.unsubscribe[destroyedKey(win.label)];
        handleDestroyed(win.label);
      },
    );
  }

  private unlistenDestroyed(label: string): void {
    const key = destroyedKey(label);
    this.unsubscribe[key]?.();
    delete this.unsubscribe[key];
  }

  async create(label: string, props: Omit<WindowProps, "key">): Promise<void> {
    props = deep.copy(props);
    const { size, minSize, maxSize, position, ...rest } = capWindowDimensions(props);
    if (position != null) {
      const isVisible = await isPositionVisible(position);
      if (!isVisible) {
        position.x = 0;
        position.y = 0;
      }
    }
    const w = new WebviewWindow(label, {
      x: position?.x,
      y: position?.y,
      width: size?.width,
      height: size?.height,
      minWidth: minSize?.width,
      minHeight: minSize?.height,
      maxWidth: maxSize?.width,
      maxHeight: maxSize?.height,
      titleBarStyle: "overlay",
      hiddenTitle: true,
      trafficLightPosition: this.trafficLightPosition,
      backgroundThrottling: this.backgroundThrottling,
      dragDropEnabled: false,
      ...rest,
    });
    await new Promise<void>((resolve, reject) => {
      w.once(tauriError, (e) => reject(new Error(JSON.stringify(e.payload)))).catch(
        reject,
      );
      w.once(tauriCreated, () => resolve()).catch(reject);
    });
    await this.listenDestroyed(w);
  }

  async close(label: string): Promise<void> {
    await this.beforeClose?.(label);
    // The state can keep a window that Drift closes, such as when the main window
    // closes, so only a window that something else destroyed is reported.
    this.unlistenDestroyed(label);
    const win = await WebviewWindow.getByLabel(label);
    // A window that something else destroyed is already gone.
    if (win == null) return;
    try {
      await win.destroy();
    } catch (e) {
      console.error(e, label);
    }
  }

  async listLabels(): Promise<string[]> {
    const res = await getAllWebviewWindows();
    return res.map((w) => w.label);
  }

  async focus(): Promise<void> {
    return await this.win.setFocus();
  }

  async setMinimized(value: boolean): Promise<void> {
    return value ? await this.win.minimize() : await this.win.unminimize();
  }

  async setMaximized(value: boolean): Promise<void> {
    return value ? await this.win.maximize() : await this.win.unmaximize();
  }

  async setVisible(value: boolean): Promise<void> {
    return value ? await this.win.show() : await this.win.hide();
  }

  async setFullscreen(value: boolean): Promise<void> {
    await this.win.setFullscreen(value);
  }

  async center(): Promise<void> {
    return await this.win.center();
  }

  async setPosition(crude: xy.Crude): Promise<void> {
    const pos = xy.construct(crude);
    const logicalPos = new LogicalPosition(pos.x, pos.y);
    const isVisible = await isPositionVisible(pos);
    if (!isVisible) {
      logicalPos.x = 0;
      logicalPos.y = 0;
    }
    await this.win.setPosition(logicalPos);
  }

  async setSize(crude: dimensions.Crude): Promise<void> {
    const dims = clampDims(dimensions.construct(crude)) as dimensions.Dimensions;
    await this.win.setSize(new LogicalSize(dims.width, dims.height));
  }

  async setMinSize(crude: dimensions.Crude): Promise<void> {
    const dims = clampDims(dimensions.construct(crude)) as dimensions.Dimensions;
    await this.win.setMinSize(new LogicalSize(dims.width, dims.height));
  }

  async setMaxSize(crude: dimensions.Crude): Promise<void> {
    const dims = clampDims(dimensions.construct(crude)) as dimensions.Dimensions;
    await this.win.setMaxSize(new LogicalSize(dims.width, dims.height));
  }

  async setResizable(value: boolean): Promise<void> {
    // A resize listener on a window that is not resizable causes errors, so remove it.
    const resized = TauriEventKey.WINDOW_RESIZED;
    if (!value && resized in this.unsubscribe) {
      this.unsubscribe[resized]?.();
      delete this.unsubscribe[resized];
    }
    await this.win.setResizable(value);
    if (value && actionEvent in this.unsubscribe && !(resized in this.unsubscribe))
      await this.listenPropChange(RESIZED_HANDLER);
  }

  async setSkipTaskbar(value: boolean): Promise<void> {
    return await this.win.setSkipTaskbar(value);
  }

  async setAlwaysOnTop(value: boolean): Promise<void> {
    return await this.win.setAlwaysOnTop(value);
  }

  async setTitle(title: string): Promise<void> {
    return await this.win.setTitle(title);
  }

  async setDecorations(value: boolean): Promise<void> {
    return await this.win.setDecorations(value);
  }

  async getProps(): Promise<Omit<WindowProps, "key">> {
    const scaleFactor = await this.win.scaleFactor();
    const visible = await this.win.isVisible();
    return {
      position: parsePosition(await this.win.innerPosition(), scaleFactor),
      size: parseSize(await this.win.innerSize(), scaleFactor),
      maximized: await this.win.isMaximized(),
      visible,
      fullscreen: await this.win.isFullscreen(),
    };
  }
}

interface HandlerEntry {
  key: TauriEventKey;
  debounce: TimeSpan;
  handler: (win: WebviewWindow) => Promise<UnknownAction | null>;
}

const PROP_CHANGE_DEBOUNCE = TimeSpan.milliseconds(200);

const RESIZED_HANDLER: HandlerEntry = {
  key: TauriEventKey.WINDOW_RESIZED,
  debounce: PROP_CHANGE_DEBOUNCE,
  // A window resizes as it enters and leaves fullscreen, which is the only signal
  // Tauri gives for either.
  handler: async (window) => {
    const scaleFactor = await window.scaleFactor();
    const visible = await window.isVisible();
    const nextProps: RuntimeSetWindowProsPayload = {
      label: window.label,
      maximized: await window.isMaximized(),
      fullscreen: await window.isFullscreen(),
      visible,
      minimized: !visible,
      position: parsePosition(await window.innerPosition(), scaleFactor),
      size: parseSize(await window.innerSize(), scaleFactor),
    };
    return runtimeSetWindowProps(nextProps);
  },
};

const newWindowPropsHandlers = (): HandlerEntry[] => [
  RESIZED_HANDLER,
  {
    key: TauriEventKey.WINDOW_MOVED,
    debounce: PROP_CHANGE_DEBOUNCE,
    handler: async (window) => {
      const scaleFactor = await window.scaleFactor();
      const position = parsePosition(await window.innerPosition(), scaleFactor);
      const visible = await window.isVisible();
      const nextProps: RuntimeSetWindowProsPayload = {
        label: window.label,
        visible,
        position,
      };
      return runtimeSetWindowProps(nextProps);
    },
  },
  {
    key: TauriEventKey.WINDOW_BLUR,
    debounce: TimeSpan.ZERO,
    handler: async (window) =>
      runtimeSetWindowProps({ focus: false, label: window.label }),
  },
  {
    key: TauriEventKey.WINDOW_FOCUS,
    debounce: TimeSpan.ZERO,
    handler: async (window) =>
      runtimeSetWindowProps({
        focus: true,
        visible: true,
        minimized: false,
        label: window.label,
      }),
  },
];

const parsePosition = (position: PhysicalPosition, scaleFactor: number): xy.XY =>
  xy.scale(position, 1 / scaleFactor);

const parseSize = (size: PhysicalSize, scaleFactor: number): dimensions.Dimensions =>
  dimensions.scale(size, 1 / scaleFactor);

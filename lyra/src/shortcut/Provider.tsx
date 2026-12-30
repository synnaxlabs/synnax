// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, runtime, TimeSpan } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  useEffect,
  useRef,
  useState,
} from "react";

import { context } from "@/context";
import { useCombinedStateAndRef, useSyncedRef } from "@/hooks";
import {
  AreaContext,
  type AreaContextValue,
  isActive,
  isFocused,
  type Node,
} from "@/shortcut/Area";
import {
  type Binding,
  type Chord,
  eventChords,
  format,
  isMac,
  parse,
} from "@/shortcut/chord";
import { isInputOrContentEditable } from "@/util";

/** How long a sequence waits for its next chord. */
export const SEQUENCE_TIMEOUT = TimeSpan.seconds(1);

// The chords a text field keeps for itself, though they hold Mod.
const FIELD_CHORDS = new Set([
  "Mod+A",
  "Mod+C",
  "Mod+V",
  "Mod+X",
  "Mod+Y",
  "Mod+Z",
  "Mod+Shift+Z",
]);

// Mod and these keys move the caret or delete a word or line, with or without Shift.
const CARET_KEYS = new Set([
  "Backspace",
  "Delete",
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Home",
  "End",
]);

const fieldKeeps = (chord: Chord): boolean =>
  FIELD_CHORDS.has(format([chord])) ||
  (!chord.alt && !chord.control && CARET_KEYS.has(chord.key));

// Alt with a character types a symbol on macOS, and Alt with a caret key moves by word,
// so only Alt with a key that types nothing, such as Enter or F2, leaves the field.
const typesNothing = ({ key }: Chord): boolean =>
  key.length > 1 && key !== "Space" && key !== "Plus" && !CARET_KEYS.has(key);

const isPlain = ({ mod, control, alt }: Chord): boolean => !mod && !control && !alt;

const reachesCommands = (chord: Chord): boolean =>
  chord.key === "Escape" ||
  (chord.mod && !fieldKeeps(chord)) ||
  (chord.alt && typesNothing(chord));

/**
 * @returns whether each chord of the binding reaches the commands while a text field
 * has the focus. The field keeps the other chords, such as a letter, Mod+C, or Control
 * with a letter on macOS. Pass a binding as {@link ContextValue.bindings} returns it,
 * since off macOS the provider reads Control as Mod.
 */
export const reachesCommandsInField = (binding: Binding): boolean =>
  binding.every(reachesCommands);

interface Handler {
  command: string;
  node: Node;
  order: number;
  run: RefObject<() => void>;
  onKey: RefObject<() => void>;
  repeat: RefObject<boolean>;
}

const overlayOf = (node: Node | null): Node | null => {
  for (let n = node; n != null; n = n.parent) if (n.overlay) return n;
  return null;
};

const within = (node: Node | null, ancestor: Node): boolean => {
  for (let n = node; n != null; n = n.parent) if (n === ancestor) return true;
  return false;
};

// An overlay shows over the one around it, and over each one opened before it.
const isAbove = (a: Node, b: Node): boolean => {
  if (within(a, b)) return true;
  if (within(b, a)) return false;
  return a.mounted.current > b.mounted.current;
};

// An overlay shows over the page and over each overlay opened before it, so it wins
// whatever its depth. Under the same overlay, an area that holds the focus wins, then
// the deeper area, then the area mounted later, then the handler provided later.
const outranks = (a: Handler, b: Handler): boolean => {
  const overlayA = overlayOf(a.node);
  const overlayB = overlayOf(b.node);
  if (overlayA !== overlayB) {
    if (overlayB == null) return true;
    if (overlayA == null) return false;
    return isAbove(overlayA, overlayB);
  }
  const focused = isFocused(a.node);
  if (focused !== isFocused(b.node)) return focused;
  if (a.node.depth !== b.node.depth) return a.node.depth > b.node.depth;
  if (a.node !== b.node) return a.node.mounted.current > b.node.mounted.current;
  return a.order > b.order;
};

/** What {@link useContext} returns. Each function reads the areas when called. */
export interface ContextValue {
  /** Runs the command in the area that wins it. @returns false when no area does. */
  run: (command: string) => boolean;
  /** @returns whether an active area provides the command. */
  available: (command: string) => boolean;
  /** @returns the bindings of the command. */
  bindings: (command: string) => Binding[];
  /**
   * @returns each command that has bindings, with its bindings. The map stays the same
   * object until the bindings change.
   */
  allBindings: () => ReadonlyMap<string, Binding[]>;
  /**
   * @returns the command that the binding runs now, or undefined when none does. It
   * also names a command that a plain key does not reach behind an open overlay, so a
   * shortcut sheet lists the keys of the page behind it.
   */
  commandOf: (binding: Binding) => string | undefined;
  /**
   * @returns the name of the nearest named area around the handler that a key runs for
   * the command now, or undefined when no named area holds it or no key runs it. It
   * looks behind an open overlay as {@link ContextValue.commandOf} does.
   */
  areaOf: (command: string) => string | undefined;
  /**
   * Calls handler when an area starts or stops providing a command, which can change
   * what `available` and `commandOf` return. A change of focus or of an area's
   * condition calls nothing.
   * @returns a function that stops the calls.
   */
  onChange: (handler: () => void) => destructor.Destructor;
  /** The platform that decides what Mod means. */
  os: runtime.OS | undefined;
}

const NO_COMMAND_BINDINGS: ReadonlyMap<string, Binding[]> = new Map();

// Outside a provider, no command runs and none has keys.
const INERT: ContextValue = {
  run: () => false,
  available: () => false,
  bindings: () => [],
  allBindings: () => NO_COMMAND_BINDINGS,
  commandOf: () => undefined,
  areaOf: () => undefined,
  onChange: () => () => {},
  os: undefined,
};

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: INERT,
  displayName: "Shortcut.Context",
});

/** @returns the commands the {@link Provider} knows and the means to run them. */
export { useContext };

/**
 * Closes the dialog or menu on top. Each open dialog and context menu provides it, and
 * its keys default to Escape.
 */
export const CANCEL_COMMAND = "cancel";
/** Submits the open form, as its primary button does. Its keys default to Mod+Enter. */
export const SUBMIT_COMMAND = "submit";
/** Undoes the last change of the focused document. Its keys default to Mod+Z. */
export const UNDO_COMMAND = "undo";
/** Redoes the last undone change. Its keys default to Mod+Shift+Z. */
export const REDO_COMMAND = "redo";
/**
 * Copies the selection. Its keys default to Mod+C. Where no area provides it, Mod+C
 * stays with the page, as a native copy.
 */
export const COPY_COMMAND = "copy";
/**
 * Cuts the selection. Its keys default to Mod+X. Where no area provides it, Mod+X stays
 * with the page, as a native cut.
 */
export const CUT_COMMAND = "cut";
/**
 * Pastes the clipboard. Its keys default to Mod+V. Where no area provides it, Mod+V
 * stays with the page, as a native paste.
 */
export const PASTE_COMMAND = "paste";

/**
 * The keys of Lyra's own commands, which {@link ProviderProps.bindings} can replace.
 */
export const DEFAULT_BINDINGS = {
  [CANCEL_COMMAND]: ["Escape"],
  [SUBMIT_COMMAND]: ["Mod+Enter"],
  [UNDO_COMMAND]: ["Mod+Z"],
  [REDO_COMMAND]: ["Mod+Shift+Z"],
  [COPY_COMMAND]: ["Mod+C"],
  [CUT_COMMAND]: ["Mod+X"],
  [PASTE_COMMAND]: ["Mod+V"],
} satisfies Record<string, string[]>;

const [PendingContext, usePending] = context.create<Binding>({
  defaultValue: [],
  displayName: "Shortcut.Pending",
});
/** @returns the chords of a sequence pressed so far, or none. */
export { usePending };

interface Index {
  byCommand: Map<string, Binding[]>;
  byBinding: Map<string, string[]>;
}

// Off macOS, Control is the Ctrl key, the same key as Mod.
const foldControl = (chord: Chord): Chord =>
  chord.control ? { ...chord, mod: true, control: false } : chord;

const parseFor = (text: string, mac: boolean): Binding =>
  mac ? parse(text) : parse(text).map(foldControl);

const index = (bindings: Record<string, string[]>, mac: boolean): Index => {
  const byCommand = new Map<string, Binding[]>();
  const byBinding = new Map<string, string[]>();
  for (const [command, texts] of Object.entries(bindings)) {
    const list = texts.map((text) => parseFor(text, mac));
    byCommand.set(command, list);
    for (const binding of list) {
      const text = format(binding);
      byBinding.set(text, [...(byBinding.get(text) ?? []), command]);
    }
  }
  return { byCommand, byBinding };
};

/** Props for {@link Provider}. */
export interface ProviderProps extends PropsWithChildren {
  /**
   * The bindings of each command, such as { save: ["Mod+S"] }. They replace the default
   * bindings of the same command, such as Escape for {@link CANCEL_COMMAND}. Defaults
   * to none.
   */
  bindings?: Record<string, string[]>;
  /**
   * Chords, such as "Mod+P", that the browser never acts on, even when no command runs
   * them. Defaults to none.
   */
  preventDefaultOn?: string[];
  /** The platform that decides what Mod means. Defaults to the one the page runs on. */
  os?: runtime.OS;
}

const NO_BINDINGS: Record<string, string[]> = {};
const NO_CHORDS: string[] = [];

/**
 * Listens for keydown on the document and runs the command a press is bound to. A key
 * that runs a command or starts a sequence goes no further, so a listener on the window
 * does not see it. In a text field, only Escape, Mod chords, and Alt with a key that
 * types nothing, such as Alt+Enter, reach commands. The field keeps its own Mod chords:
 * select all, copy, cut, paste, undo, redo, and the caret and delete keys. While an
 * overlay shows, a key with no modifier but Shift runs only the commands inside it.
 * Mount one near the root.
 */
export const Provider = ({
  bindings = NO_BINDINGS,
  preventDefaultOn = NO_CHORDS,
  os = runtime.getOS(),
  children,
}: ProviderProps): ReactElement => {
  const parsed = index({ ...DEFAULT_BINDINGS, ...bindings }, isMac(os));
  const blocked = new Set(
    preventDefaultOn.map((text) => format(parseFor(text, isMac(os)))),
  );
  const handlers = useRef(new Map<string, Handler[]>());
  const overlays = useRef(new Set<Node>());
  const listeners = useRef(new Set<() => void>());
  const order = useRef(0);
  const [pending, setPending, pendingRef] = useCombinedStateAndRef<Binding>([]);
  const timeout = useRef<ReturnType<typeof setTimeout>>(undefined);

  const [area] = useState<AreaContextValue>(() => ({
    node: {
      parent: null,
      depth: 0,
      active: { current: true },
      keysActive: { current: true },
      overlay: false,
      focus: null,
      mounted: { current: 0 },
      name: { current: undefined },
    },
    next: () => ++order.current,
    show: (overlay) => {
      overlays.current.add(overlay);
      return () => overlays.current.delete(overlay);
    },
    provide: (command, node, run, onKey, repeat) => {
      const handler: Handler = {
        command,
        node,
        order: order.current++,
        run,
        onKey,
        repeat,
      };
      handlers.current.set(command, [
        ...(handlers.current.get(command) ?? []),
        handler,
      ]);
      listeners.current.forEach((l) => l());
      return () => {
        const rest = (handlers.current.get(command) ?? []).filter((h) => h !== handler);
        handlers.current.set(command, rest);
        listeners.current.forEach((l) => l());
      };
    },
  }));

  // A key skips the areas whose keys are off, and run and available do not.
  const winner = (commands: string[], keys: boolean): Handler | undefined => {
    let best: Handler | undefined;
    for (const command of commands)
      for (const h of handlers.current.get(command) ?? [])
        if (isActive(h.node, keys) && (best == null || outranks(h, best))) best = h;
    return best;
  };

  const topOverlay = (): Node | null => {
    let top: Node | null = null;
    for (const overlay of overlays.current)
      if (isActive(overlay) && (top == null || isAbove(overlay, top))) top = overlay;
    return top;
  };

  // A dialog or a menu can lose the focus to the page, so a plain key pressed over it
  // must not act on what is behind it.
  const pressWinner = (binding: Binding): Handler | undefined => {
    const h = winner(parsed.byBinding.get(format(binding)) ?? [], true);
    if (h == null || !binding.some(isPlain)) return h;
    const top = topOverlay();
    return top == null || within(h.node, top) ? h : undefined;
  };

  // What the last press ran, which a repeat of the held key may run again.
  const ran = useRef<{ handler: Handler; binding: Binding } | null>(null);

  const runBinding = (binding: Binding): boolean => {
    const h = pressWinner(binding);
    if (h == null) return false;
    ran.current = { handler: h, binding };
    h.onKey.current();
    return true;
  };

  const continues = (binding: Binding): boolean => {
    const prefix = `${format(binding)} `;
    for (const text of parsed.byBinding.keys())
      if (text.startsWith(prefix) && pressWinner(parse(text)) != null) return true;
    return false;
  };

  const wait = (binding: Binding): void => {
    if (binding.length === 0 && pendingRef.current.length === 0) return;
    clearTimeout(timeout.current);
    setPending(binding);
    if (binding.length === 0) return;
    timeout.current = setTimeout(() => wait([]), SEQUENCE_TIMEOUT.milliseconds);
  };

  // A press runs the longest binding it completes, and waits while a longer binding
  // starts with the chords pressed so far.
  const press = (chords: Chord[]): boolean => {
    const prior = pendingRef.current;
    if (prior.length > 0) {
      const continued = chords.map((c) => [...prior, c]);
      for (const binding of continued)
        if (runBinding(binding)) {
          wait(continues(binding) ? binding : []);
          return true;
        }
      const next = continued.find(continues);
      if (next != null) {
        wait(next);
        return true;
      }
    }
    for (const chord of chords)
      if (runBinding([chord])) {
        wait(continues([chord]) ? [chord] : []);
        return true;
      }
    const started = chords.find((c) => continues([c]));
    wait(started != null ? [started] : []);
    return started != null;
  };

  // A held key repeats. A repeat runs the handler of the first press again only when
  // that handler opts in and still wins the keys. Otherwise it runs nothing, but it
  // still blocks the default when the first press ran or started a binding, so the
  // browser does not act on it.
  const claimed = useRef<Set<string>>(new Set());

  const runAgain = (): void => {
    if (ran.current == null) return;
    const { handler, binding } = ran.current;
    if (handler.repeat.current && pressWinner(binding) === handler)
      handler.onKey.current();
  };

  const handleKeyDown = (e: KeyboardEvent): void => {
    let chords = eventChords(e, os);
    if (isInputOrContentEditable(e)) chords = chords.filter(reachesCommands);
    if (chords.length === 0) return;
    const texts = chords.map((c) => format([c]));
    let handled: boolean;
    if (e.repeat) {
      handled = texts.some((t) => claimed.current.has(t));
      if (handled) runAgain();
    } else {
      ran.current = null;
      handled = press(chords);
      claimed.current = new Set(handled ? texts : []);
    }
    if (!handled) {
      if (texts.some((t) => blocked.has(t))) e.preventDefault();
      return;
    }
    e.preventDefault();
    e.stopPropagation();
  };
  const handleKeyDownRef = useSyncedRef(handleKeyDown);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => handleKeyDownRef.current(e);
    const onBlur = () => wait([]);
    // The document hears a key before the window, so a key that runs a command stops
    // here and never reaches a window listener too.
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("blur", onBlur);
      clearTimeout(timeout.current);
    };
  }, []);

  const value: ContextValue = {
    run: (command) => {
      const h = winner([command], false);
      h?.run.current();
      return h != null;
    },
    available: (command) => winner([command], false) != null,
    bindings: (command) => parsed.byCommand.get(command) ?? [],
    allBindings: () => parsed.byCommand,
    commandOf: (binding) =>
      winner(parsed.byBinding.get(format(binding)) ?? [], true)?.command,
    areaOf: (command) => {
      for (let n = winner([command], true)?.node ?? null; n != null; n = n.parent)
        if (n.name.current != null) return n.name.current;
      return undefined;
    },
    onChange: (handler) => {
      listeners.current.add(handler);
      return () => {
        listeners.current.delete(handler);
      };
    },
    os,
  };

  return (
    <Context value={value}>
      <PendingContext value={pending}>
        <AreaContext value={area}>{children}</AreaContext>
      </PendingContext>
    </Context>
  );
};

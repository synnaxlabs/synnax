// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/text/Editable.css";

import { type destructor, strings } from "@synnaxlabs/x";
import {
  type InputEvent,
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  type SyntheticEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { useCombinedRefs } from "@/hooks";
import type { Input } from "@/input";
import { paintHighlight } from "@/text/highlight";
import { Text, type TextProps } from "@/text/Text";
import { isComposing, triggerReflow } from "@/util";

/** Props for {@link Editable}. */
export type EditableProps = Omit<TextProps<"p">, "children" | "onChange" | "el"> &
  Omit<Input.Control<string>, "onChange"> & {
    /** Defaults to p. A span takes the font of the text around it. */
    el?: "p" | "span";
    /** Receives the committed text. Return false to reject it, reverting the field to
     * the last pending commit, or to value when none is pending; the field otherwise
     * holds the committed text until value catches up. Return a promise to decide
     * later: a false resolve or a rejection drops the commit as {@link revert} does. */
    onChange: (value: string) => void | boolean | Promise<boolean>;
    /** Whether a double click starts editing. Defaults to true. */
    allowDoubleClick?: boolean;
    /** Whether an empty value commits. It reverts otherwise. Defaults to false. */
    allowEmpty?: boolean;
    /** Whether to outline the field while editing. Defaults to true. */
    outline?: boolean;
    /** The most characters the field takes. Typed or pasted text past it is dropped. */
    maxLength?: number;
    /** Whether the keys and clicks of an edit stay in the field, for a name inside an
     * element that acts on them, such as a button. Defaults to false. */
    isolated?: boolean;
  };

const NOMINAL_EXIT_KEYS = ["Escape", "Enter"];
const BASE_CLASS = CSS.BM("text", "editable");
const TEXT_CLASS = CSS.B("text");
const MAX_EDIT_RETRIES = 10;
const RENAMED_EVENT_NAME = "renamed";
const ESCAPED_EVENT_NAME = "escaped";
const START_EDITING_EVENT_NAME = "start-editing";
const REVERT_EVENT_NAME = "revert";

// Read-only copies of a value carry the same id as its editable copies, so a lookup by
// id collects every copy.
const findCopies = (id: string, within: Element | Document): Element[] =>
  Array.from(within.getElementsByClassName(TEXT_CLASS)).filter((el) => el.id === id);

// startEditing starts the edit of a field. React ranks an update by the event under
// dispatch, and a custom event ranks low: the field would take the focus after the next
// key. So the field hands its start over, and it runs as part of the key press.
const startEditing = (el: Element): void => {
  let start: (() => void) | undefined;
  const detail = (handler: () => void): void => void (start = handler);
  el.dispatchEvent(new CustomEvent(START_EDITING_EVENT_NAME, { detail }));
  start?.();
};

const isEditable = (el: Element): boolean => el.classList.contains(BASE_CLASS);

// The nearest copy wins, even a read-only one. Without `near`, the first editable copy
// wins.
const findNearest = (id: string, near: Element | null): Element | undefined => {
  for (let scope = near; scope != null; scope = scope.parentElement) {
    const copies = findCopies(id, scope);
    if (copies.length > 0) return copies.find(isEditable) ?? copies[0];
  }
  return findCopies(id, document).find(isEditable);
};

/**
 * Starts editing the {@link Editable} carrying the given id, retrying for a second
 * while it mounts. Use it to rename a resource the same gesture just created.
 *
 * @param within - The item a menu opened over. When the same id shows in several
 * places, the copy nearest to it wins: inside it, then inside each of its parents.
 * @returns the final text and whether the user committed it. A rejected promise means
 * no such element appeared, or the nearest copy is read-only.
 */
export const asyncEdit = (
  id: string,
  within: Element | null = null,
): Promise<[string, boolean]> =>
  new Promise((resolve, reject) => {
    let currRetry = 0;
    const tryEdit = (): void => {
      currRetry++;
      const el = findNearest(id, within);
      if (el == null) {
        if (currRetry < MAX_EDIT_RETRIES) setTimeout(tryEdit, 100);
        else reject(new Error(`Could not find element with id ${id}`));
        return;
      }
      if (!isEditable(el)) {
        reject(new Error(`The nearest element with id ${id} is read-only`));
        return;
      }
      startEditing(el);
      el.setAttribute("contenteditable", "true");
      const handleRenamed = (e: Event): void => {
        el.removeEventListener(ESCAPED_EVENT_NAME, handleEscaped);
        resolve([getInnerText(e.target as HTMLElement), true]);
      };
      const handleEscaped = (e: Event): void => {
        el.removeEventListener(RENAMED_EVENT_NAME, handleRenamed);
        resolve([getInnerText(e.target as HTMLElement), false]);
      };
      el.addEventListener(RENAMED_EVENT_NAME, handleRenamed, { once: true });
      el.addEventListener(ESCAPED_EVENT_NAME, handleEscaped, { once: true });
    };
    tryEdit();
  });

/**
 * Takes back a commit of text that the caller of {@link asyncEdit} does not write, so
 * the field that committed it shows its value again. A copy of the id that holds no
 * such commit keeps what it shows.
 */
export const revert = (id: string, text: string): void => {
  for (const el of findCopies(id, document))
    el.dispatchEvent(new CustomEvent(REVERT_EVENT_NAME, { detail: text }));
};

/** Like {@link asyncEdit}, but discards the result. */
export const edit = (id: string, within: Element | null = null): void => {
  asyncEdit(id, within).catch(console.error);
};

const getInnerText = (el: HTMLElement): string => strings.trimSpace(el.innerText);

// Only vertical text needs a reflow after a change, and each reflow is costly.
const reflowVertical = (el: HTMLElement): void => {
  if (window.getComputedStyle(el).writingMode !== "horizontal-tb") triggerReflow(el);
};

// Typing scrolls each parent that hides its overflow to the caret, and the user cannot
// scroll it back.
const holdHiddenScroll = (el: HTMLElement): destructor.Destructor => {
  const held: [HTMLElement, "scrollLeft" | "scrollTop", number][] = [];
  for (let parent = el.parentElement; parent != null; parent = parent.parentElement) {
    const { overflowX, overflowY } = window.getComputedStyle(parent);
    if (overflowX === "hidden") held.push([parent, "scrollLeft", parent.scrollLeft]);
    if (overflowY === "hidden") held.push([parent, "scrollTop", parent.scrollTop]);
  }
  return () =>
    held.forEach(([parent, side, position]) => {
      parent[side] = position;
    });
};

const HIGH_SURROGATE = /[\uD800-\uDBFF]/;

// Input lands before the caret, so the characters past the limit are the ones just
// before it.
const dropOverflow = (el: HTMLElement, maxLength: number): void => {
  const text = el.textContent;
  const overflow = text.length - maxLength;
  if (overflow <= 0) return;
  const selection = window.getSelection();
  let caret = text.length;
  if (selection?.focusNode != null && el.contains(selection.focusNode)) {
    // Pasted markup can split the text, so the caret's offset spans every child node.
    const before = document.createRange();
    before.selectNodeContents(el);
    before.setEnd(selection.focusNode, selection.focusOffset);
    caret = before.toString().length;
  }
  const end = Math.max(caret, overflow);
  let kept = end - overflow;
  // Keep a surrogate pair whole, or the cut leaves half of an emoji.
  if (kept > 0 && HIGH_SURROGATE.test(text.charAt(kept - 1))) kept--;
  el.textContent = text.slice(0, kept) + text.slice(end);
  if (el.firstChild != null) selection?.collapse(el.firstChild, kept);
};

/**
 * Text that turns into a field in place. Commits on Enter or blur, reverts on Escape.
 * Give it an id to drive it from elsewhere with {@link edit}.
 */
export const Editable = ({
  ref: propsRef,
  onChange,
  value,
  className,
  allowDoubleClick = true,
  onDoubleClick,
  onContextMenu,
  allowEmpty = false,
  style,
  outline = true,
  maxLength,
  isolated = false,
  onInput,
  highlight,
  ...rest
}: EditableProps): ReactElement => {
  const [editable, setEditable] = useState(false);
  // Counts the reverts, so a revert paints the field again.
  const [, setReverts] = useState(0);
  const ref = useRef<HTMLElement>(null);
  // Holds the texts this field committed that value has not reached yet, in commit
  // order, and the last value seen. Exiting an edit repaints from value, which lags
  // until the caller's writes land, so the last committed text stands in until value
  // reaches it. A value outside the pending texts is a remote rename.
  const committedRef = useRef<{ pending: string[]; seen: string } | null>(null);
  // The field's text when the edit started, or null outside an edit. The browser
  // collapses spaces in innerText, so an untouched edit can differ from the shown text.
  const startTextRef = useRef<string | null>(null);
  // Enter and Escape give the focus back here, such as to a list that answers the arrow
  // keys.
  const returnFocusRef = useRef<HTMLElement | null>(null);

  const maxInlineSize = style?.maxInlineSize;
  const reflowedRef = useRef({ value, maxInlineSize });
  useLayoutEffect(() => {
    const prev = reflowedRef.current;
    if (prev.value === value && prev.maxInlineSize === maxInlineSize) return;
    reflowedRef.current = { value, maxInlineSize };
    if (ref.current != null) reflowVertical(ref.current);
  }, [value, maxInlineSize]);

  const handleDoubleClick = (e: MouseEvent<HTMLDivElement>): void => {
    if (allowDoubleClick) setEditable(true);
    onDoubleClick?.(e);
  };

  const getShownText = (): string => {
    const { current: committed } = committedRef;
    if (committed == null) return value;
    if (value !== committed.seen) {
      const reached = committed.pending.indexOf(value);
      committed.pending = reached === -1 ? [] : committed.pending.slice(reached + 1);
      committed.seen = value;
    }
    if (committed.pending.length > 0) return committed.pending.at(-1) as string;
    committedRef.current = null;
    return value;
  };

  // Drops the pending commit of text, which its caller does not write, so the field
  // shows the commit before it, or value.
  const dropCommit = (text: string): void => {
    const committed = committedRef.current;
    if (committed == null) return;
    const at = committed.pending.lastIndexOf(text);
    if (at === -1) return;
    committed.pending.splice(at, 1);
    setReverts((n) => n + 1);
  };

  const handleUpdate = (el: HTMLElement, forceEscape = false): void => {
    const startText = startTextRef.current;
    // Enter and Escape end the edit, then blur the field.
    if (startText == null) return;
    startTextRef.current = null;
    const innerText = getInnerText(el);
    const unchanged = innerText === getShownText() || el.textContent === startText;
    if (unchanged && (innerText.length > 0 || allowEmpty)) {
      // An unchanged commit is a cancel: without the event, an awaiting asyncEdit
      // caller would hang forever.
      el.dispatchEvent(new Event(ESCAPED_EVENT_NAME));
      return;
    }
    if (forceEscape || (innerText.length === 0 && !allowEmpty)) {
      el.innerText = getShownText();
      el.dispatchEvent(new Event(ESCAPED_EVENT_NAME));
    } else {
      const committed = committedRef.current ?? { pending: [], seen: value };
      committedRef.current = committed;
      committed.pending.push(innerText);
      const written = onChange?.(innerText);
      if (written === false) {
        committed.pending.pop();
        el.innerText = getShownText();
        el.dispatchEvent(new Event(ESCAPED_EVENT_NAME));
        return;
      }
      if (written instanceof Promise)
        void written.then(
          (ok) => {
            if (!ok) dropCommit(innerText);
          },
          (err: unknown) => {
            dropCommit(innerText);
            console.error(err);
          },
        );
      el.dispatchEvent(new Event(RENAMED_EVENT_NAME));
    }
  };

  const isolate = (e: SyntheticEvent): void => {
    if (isolated && editable) e.stopPropagation();
  };

  // The menu of an item around the name would take the focus and end the edit. The
  // browser's menu keeps it.
  const handleContextMenu = (e: MouseEvent<HTMLDivElement>): void => {
    if (editable) e.stopPropagation();
    onContextMenu?.(e);
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>): void => {
    isolate(e);
    if (ref.current == null) return;
    reflowVertical(ref.current);
    if (!editable || !NOMINAL_EXIT_KEYS.includes(e.key)) return;
    // The key picks or drops a word, and the edit goes on.
    if (isComposing(e.nativeEvent)) return;
    e.stopPropagation();
    e.preventDefault();
    const el = ref.current;
    setEditable(false);
    handleUpdate(el, e.key === "Escape");
    returnFocusRef.current?.focus({ preventScroll: true });
    if (document.activeElement === el) el.blur();
  };

  const handleKeyUp = (e: KeyboardEvent<HTMLDivElement>): void => {
    isolate(e);
    e.preventDefault();
  };

  useLayoutEffect(() => {
    if (ref.current == null || !editable) return;
    const { current: el } = ref;
    const restoreScroll = holdHiddenScroll(el);
    triggerReflow(el);
    // An edit runs over plain text, so the tint marks go.
    el.replaceChildren(el.textContent);
    startTextRef.current = el.textContent;
    const active = document.activeElement;
    returnFocusRef.current = active instanceof HTMLElement ? active : null;
    el.focus();
    const range = document.createRange();
    range.selectNodeContents(el);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);
    // Editing scrolls a cut field to the caret, so the end of an edit scrolls it back.
    return () => {
      el.scrollLeft = 0;
      restoreScroll();
      // The selection of the edit goes with the text it covers.
      el.replaceChildren(el.textContent);
    };
  }, [editable]);

  // Editing replaces the text React rendered, so the shown text is written by hand.
  useLayoutEffect(() => {
    if (ref.current == null || editable) return;
    paintHighlight(ref.current, getShownText(), highlight);
  });

  // A ref callback, so each element Text renders listens before asyncEdit can find it.
  const listenForEdits = (el: HTMLElement | null) => {
    if (el == null) return;
    const handleStartEditing = (e: Event): void => {
      if (e instanceof CustomEvent) e.detail(() => setEditable(true));
    };
    const handleRevert = (e: Event): void => {
      if (e instanceof CustomEvent) dropCommit(String(e.detail));
    };
    el.addEventListener(START_EDITING_EVENT_NAME, handleStartEditing);
    el.addEventListener(REVERT_EVENT_NAME, handleRevert);
    return () => {
      el.removeEventListener(START_EDITING_EVENT_NAME, handleStartEditing);
      el.removeEventListener(REVERT_EVENT_NAME, handleRevert);
    };
  };

  const combinedRef = useCombinedRefs(propsRef, ref, listenForEdits);

  return (
    <Text
      ref={combinedRef}
      className={CSS.cls(
        className,
        CSS.BM("text", "editable"),
        outline && CSS.M("outline"),
      )}
      onBlur={() => {
        setEditable(false);
        const el = ref.current;
        if (el == null) return;
        handleUpdate(el);
      }}
      onKeyDown={handleKeyDown}
      onKeyUp={handleKeyUp}
      onClick={isolate}
      onInput={(e: InputEvent<HTMLParagraphElement>) => {
        if (maxLength != null && !e.nativeEvent.isComposing)
          dropOverflow(e.currentTarget, maxLength);
        onInput?.(e);
      }}
      onDoubleClick={handleDoubleClick}
      onContextMenu={handleContextMenu}
      contentEditable={editable}
      suppressContentEditableWarning
      style={style}
      // Text squares a lone glyph as an icon. Editable text is a name, never an icon.
      square={false}
      {...rest}
    >
      {value}
    </Text>
  );
};

/** Props for {@link MaybeEditable}. */
export type MaybeEditableProps = Omit<EditableProps, "onChange"> & {
  /** A handler makes the text editable. true makes it editable but discards the edit;
   * false or absent renders plain text. */
  onChange?: EditableProps["onChange"] | boolean;
  /** Forces plain text whatever onChange says. */
  disabled?: boolean;
};

/**
 * Renders {@link Editable} when the caller can accept an edit and plain {@link Text}
 * when it cannot, so a caller gated on a permission needs no branch of its own.
 */
export const MaybeEditable = ({
  onChange,
  disabled = false,
  value,
  allowDoubleClick,
  maxLength,
  ...rest
}: MaybeEditableProps): ReactElement => {
  if (disabled || onChange == null || onChange === false)
    return (
      <Text square={false} {...rest}>
        {value}
      </Text>
    );

  if (onChange === true) onChange = () => {};
  return (
    <Editable
      allowDoubleClick={allowDoubleClick}
      maxLength={maxLength}
      onChange={onChange}
      value={value}
      {...rest}
    />
  );
};

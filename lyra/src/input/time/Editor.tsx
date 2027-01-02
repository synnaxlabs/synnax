// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/time/Time.css";

import { state } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";

import type { Component } from "@/component";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import type { Icon } from "@/icon";
import { ItemBoundary, useItemStatus } from "@/input/Item";
import { Text } from "@/input/Text";
import { Effect } from "@/input/time/Effect";
import type { Suggestion } from "@/input/time/suggest";
import type { Variant } from "@/input/types";
import { Menu } from "@/menu";
import { Text as BaseText } from "@/text";

/** The props a time input forwards to its trigger, minus the ones it owns. */
export interface BaseProps extends Omit<
  Dialog.TriggerProps,
  "value" | "onChange" | "children" | "variant" | "hideCaret"
> {
  variant?: Variant;
}

/** A fixed value the editor offers under the readings. */
export interface Action<V> {
  key: string;
  icon: Icon.ReactElement;
  label: string;
  /** An expression that types the same value, shown when it differs from the label. */
  hint?: string;
  /** Called on render and again on a click, so a value like now stays current. */
  value: () => V;
}

export interface EditorProps<V> extends BaseProps {
  /** The value as content, shown at rest. */
  label: ReactNode;
  /** The text the editor opens on. */
  initialText: string;
  /** Lists the ways the text can be read, most likely first. */
  suggest: (text: string) => Suggestion<V>[];
  /** Called with the reading a commit takes. */
  onCommit: (value: V) => void;
  /** Called when a commit finds the field blank. */
  onClear?: () => void;
  /**
   * Moves the unit under the caret by `steps`.
   * @returns the new text, or null when the text has no units; the arrow keys then
   * walk the readings.
   */
  nudge?: (text: string, caret: number, steps: number) => string | null;
  /** Shown while the field is blank, and always when the editor is inline. */
  hint: string;
  /** Shown when the text has no reading. */
  unreadMessage: string;
  fieldPlaceholder?: string;
  actions?: Action<V>[];
  /**
   * Rendered under the options with the value the highlighted reading or the hovered
   * action would commit. Use it to say what else a commit would change, and return
   * null when nothing else would.
   */
  effect?: Component.RenderProp<{ candidate: V }>;
  /** Renders one reading on one line. */
  children: Component.RenderProp<Suggestion<V>>;
  /**
   * Whether the text is typed in place, with only the readings in the dialog. Use it
   * in forms. Defaults to false: the value reads as content, and the field opens in
   * the dialog.
   */
  inline?: boolean;
  /** Shown at the end of an inline field, where a unit sits. */
  endContent?: ReactNode;
  /** Shown after an inline field, joined to it, such as a reset button. */
  after?: ReactNode;
  /**
   * Returns why a value cannot be committed, or null when it can. The editor drops
   * readings that fail, and shows the first one's reason when none is left. An
   * action that fails is disabled, with its reason in a tooltip.
   */
  check?: (value: V) => string | null;
}

/** An open editor's state. The editor is closed while it has none. */
interface Draft {
  text: string;
  /** The index of the highlighted reading. */
  selected: number;
  /** The key of the action under the pointer or focus. */
  hoveredAction: string | null;
}

const DIALOG_CLASS = CSS.BE("time-editor", "dialog");

const openDraft = (text: string): Draft => ({ text, selected: 0, hoveredAction: null });

/**
 * A value that reads as content and edits in a connected dialog under it, the shape
 * of a select. The dialog holds a text field over the readings of its text. Enter or a
 * click outside commits the highlighted reading; Escape discards the edit; Enter on
 * text with no reading keeps the editor open. Hovering a reading highlights it. An
 * inline editor is a text field instead, and a blur also commits.
 */
export const Editor = <V,>({
  label,
  initialText,
  suggest,
  onCommit,
  onClear,
  nudge,
  hint,
  unreadMessage,
  fieldPlaceholder,
  actions,
  effect,
  children,
  variant = "outlined",
  className,
  style,
  status,
  tooltip,
  hideTooltip,
  inline = false,
  endContent,
  after,
  check,
  ...rest
}: EditorProps<V>): ReactElement => {
  const [draft, setDraftState] = useState<Draft | null>(null);
  // Escape closes the edit, then blurs the field in the same event, before React
  // renders again. The ref lets that blur see the edit is over.
  const draftRef = useRef<Draft | null>(null);
  const setDraft = (next: state.SetArg<Draft | null>): void => {
    const value = state.resolve(next, draftRef.current);
    draftRef.current = value;
    setDraftState(value);
  };
  const text = draft?.text;
  // A reading's key holds the time that suggest resolved. Without this memo, the
  // compiler reruns suggest on each hover, and each item remounts.
  // eslint-disable-next-line no-restricted-syntax
  const readings = useMemo(() => (text == null ? [] : suggest(text)), [suggest, text]);
  const suggestions =
    check == null ? readings : readings.filter((r) => check(r.value) == null);
  const [first] = readings;
  const problem =
    check != null && suggestions.length === 0 && first != null
      ? check(first.value)
      : null;
  const selected = draft?.selected ?? 0;
  const chosen = suggestions[Math.min(selected, suggestions.length - 1)];
  const blank = text == null || text.trim().length === 0;
  const unread = !blank && readings.length === 0;

  const update = (patch: Partial<Draft>): void =>
    setDraft((prev) => (prev == null ? prev : { ...prev, ...patch }));
  const setText = (next: string): void => update({ text: next, selected: 0 });
  const close = (): void => setDraft(null);

  const commit = (value: V): void => {
    onCommit(value);
    close();
  };

  const finish = (): void => {
    if (draftRef.current == null) return;
    if (blank) onClear?.();
    else if (chosen != null) onCommit(chosen.value);
    close();
  };

  const handleVisibleChange = (next: state.SetArg<boolean>): void => {
    if (state.resolve(next, draft != null)) setDraft(openDraft(initialText));
    else finish();
  };

  const open = (next: string): void => {
    if (draftRef.current == null) setDraft(openDraft(next));
    else setText(next);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>): void => {
    if (e.key === "Enter") {
      // An Enter that closes the editor must not also press the trigger it focuses.
      e.preventDefault();
      if (!unread && problem == null) finish();
    } else if (e.key === "Escape") {
      // An Escape that closes the editor ends here, so a modal around it stays open.
      if (draftRef.current != null) e.stopPropagation();
      close();
    } else if (e.key === "ArrowUp" || e.key === "ArrowDown") {
      e.preventDefault();
      const up = e.key === "ArrowUp";
      const field = e.currentTarget;
      const current = field.value;
      const caret = field.selectionStart ?? current.length;
      const nudged = nudge?.(current, caret, (up ? 1 : -1) * (e.shiftKey ? 10 : 1));
      if (nudged == null) {
        const last = suggestions.length - 1;
        const step = up ? -1 : 1;
        return setDraft(
          (prev) =>
            prev && {
              ...prev,
              selected: Math.max(0, Math.min(last, prev.selected + step)),
            },
        );
      }
      // The field re-renders with the new text before the caret moves back into it.
      flushSync(() => setText(nudged));
      field.setSelectionRange(caret, caret);
    }
  };

  const handleSuggestion = (key: string): void => {
    const hit = suggestions.find((sg) => sg.key === key);
    if (hit != null) commit(hit.value);
  };

  const handleAction = (key: string): void => {
    const hit = actions?.find((a) => a.key === key);
    if (hit == null) return;
    const value = hit.value();
    // A value like now can start to fail after the last render.
    if (check?.(value) == null) commit(value);
  };

  const itemStatus = useItemStatus(
    {
      status,
      tooltip,
      hideTooltip,
      "aria-invalid": rest["aria-invalid"],
      "aria-describedby": rest["aria-describedby"],
    },
    variant === "outlined" && rest.preview !== true,
  );

  const action = actions?.find((a) => a.key === draft?.hoveredAction);
  const actionValue = action?.value();
  const candidate =
    actionValue != null && check?.(actionValue) == null ? actionValue : chosen?.value;

  return (
    <Dialog.Frame
      variant="connected"
      visible={draft != null}
      onVisibleChange={handleVisibleChange}
      className={CSS.cls(
        CSS.B("time-editor"),
        CSS.M(variant),
        inline && CSS.M("inline"),
        className,
      )}
      style={style}
    >
      {inline ? (
        <Text
          type="text"
          variant={variant}
          value={text ?? initialText}
          onChange={open}
          selectOnFocus
          onFocus={(e) => {
            // The field takes the focus back from its open dialog with the edit kept.
            if (draftRef.current == null) open(initialText);
            e.currentTarget.select();
          }}
          onBlur={(e) => {
            const to = e.relatedTarget;
            if (to instanceof Element && to.closest(`.${DIALOG_CLASS}`) != null) return;
            finish();
          }}
          onKeyDown={handleKeyDown}
          placeholder={fieldPlaceholder}
          spellCheck={false}
          disabled={rest.disabled}
          preview={rest.preview}
          status={status}
          aria-invalid={rest["aria-invalid"]}
          aria-describedby={rest["aria-describedby"]}
          aria-label={rest["aria-label"]}
          tooltip={tooltip}
          // The open editor covers the place a tooltip shows.
          hideTooltip={draft != null ? true : hideTooltip}
          className={CSS.BE("time-editor", "field")}
          endContent={endContent}
        >
          {after}
        </Text>
      ) : (
        <Dialog.Trigger
          field
          hideCaret
          variant={variant === "outlined" ? "outlined" : "text"}
          // Below the field, the tooltip would cover the help text of its item.
          tooltipLocation={itemStatus["aria-describedby"] == null ? "bottom" : "top"}
          textVariant="numeric"
          className={CSS.BE("time-editor", "trigger")}
          {...rest}
          status={itemStatus.status}
          aria-invalid={itemStatus["aria-invalid"]}
          aria-describedby={itemStatus["aria-describedby"]}
          tooltip={itemStatus.tooltip}
          // The open editor covers the place a tooltip shows.
          hideTooltip={draft != null ? true : itemStatus.hideTooltip}
        >
          {label}
        </Dialog.Trigger>
      )}
      <Dialog.Dialog
        aria-label="Edit time"
        className={CSS.cls(DIALOG_CLASS, inline && CSS.M("inline"))}
        bordered={false}
      >
        <ItemBoundary>
          {!inline && (
            <Text
              type="text"
              flush
              autoFocus
              rounded
              full="x"
              size="medium"
              value={text ?? ""}
              onChange={setText}
              onKeyDown={handleKeyDown}
              selectOnFocus
              onFocus={(e) => e.currentTarget.select()}
              placeholder={fieldPlaceholder}
              spellCheck={false}
            />
          )}
          <Flex.Box y empty bordered borderColor={6} rounded full="x">
            <Flex.Box y gap="tiny" className={CSS.BE("time-editor", "suggestions")}>
              {problem != null && (
                <BaseText.Text
                  level="small"
                  status="error"
                  className={CSS.BE("time-editor", "note")}
                >
                  {problem}
                </BaseText.Text>
              )}
              {unread && (
                <BaseText.Text
                  level="small"
                  status="error"
                  className={CSS.BE("time-editor", "note")}
                >
                  {unreadMessage}
                </BaseText.Text>
              )}
              {suggestions.length > 0 && (
                <Menu.Menu value={chosen?.key} onChange={handleSuggestion}>
                  {suggestions.map((suggestion, i) => (
                    <Menu.Item
                      key={suggestion.key}
                      itemKey={suggestion.key}
                      textVariant="numeric"
                      className={CSS.BE("time-editor", "suggestion")}
                      onMouseEnter={() => update({ selected: i })}
                    >
                      {children(suggestion)}
                    </Menu.Item>
                  ))}
                </Menu.Menu>
              )}
              {/* An inline field opens on its value, so the hint stays. */}
              {(blank || inline) && (
                <BaseText.Text
                  level="small"
                  color={9}
                  className={CSS.BE("time-editor", "note")}
                >
                  {hint}
                </BaseText.Text>
              )}
            </Flex.Box>
            {actions != null && actions.length > 0 && (
              <Flex.Box y gap="tiny" className={CSS.BE("time-editor", "actions")}>
                <Menu.Menu onChange={handleAction}>
                  {actions.map(({ key, icon, label, hint, value }) => {
                    const refusal = check?.(value()) ?? undefined;
                    return (
                      <Menu.Item
                        key={key}
                        itemKey={key}
                        disabled={refusal != null}
                        tooltip={refusal}
                        className={CSS.BE("time-editor", "action")}
                        onMouseEnter={() => update({ hoveredAction: key })}
                        onMouseLeave={() => update({ hoveredAction: null })}
                        onFocus={() => update({ hoveredAction: key })}
                        onBlur={() => update({ hoveredAction: null })}
                      >
                        {icon}
                        {label}
                        {hint != null && (
                          <BaseText.Text
                            color={9}
                            className={CSS.BE("time-editor", "hint")}
                          >
                            {hint}
                          </BaseText.Text>
                        )}
                      </Menu.Item>
                    );
                  })}
                </Menu.Menu>
              </Flex.Box>
            )}
            {effect != null && (
              <Effect>{candidate == null ? null : effect({ candidate })}</Effect>
            )}
          </Flex.Box>
        </ItemBoundary>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

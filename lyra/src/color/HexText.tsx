// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/color/HexText.css";

import { color } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";
import { flushSync } from "react-dom";

import { CSS } from "@/css";
import { Input } from "@/input";

const HEX_WITHOUT_ALPHA = /^#?([0-9a-f]{3}|[0-9a-f]{6})$/i;
const COMPLETE_HEX = /^#?([0-9a-f]{6}|[0-9a-f]{8})$/i;

/**
 * Parses what the user typed or pasted into a hex box: a color name, or a hex, rgb(),
 * or hsl() color. A hex with no alpha digits keeps `alpha`, or is opaque when `alpha`
 * is 0, so a new color never lands invisible.
 */
export const parseHexInput = (text: string, alpha: number): color.Color | undefined => {
  const trimmed = text.trim();
  const res = color.colorZ.safeParse(trimmed);
  if (!res.success) return undefined;
  const parsed = res.data;
  if (!HEX_WITHOUT_ALPHA.test(trimmed)) return parsed;
  return color.setOpacity(parsed, alpha === 0 ? 1 : alpha);
};

export interface HexTextProps extends Omit<
  Input.TextProps,
  "value" | "onChange" | "onBlur" | "onKeyDown" | "onPaste"
> {
  /** The hex digits, or a name, to show while the user is not editing. */
  text: string;
  /**
   * If true, `text` is a name, shown in its own case until the user edits it. A commit
   * of the same name changes nothing, even when the name is also a color.
   */
  named?: boolean;
  /** The alpha a hex without alpha digits keeps. */
  alpha: number;
  onChange: (value: color.Color) => void;
  /** Called when the user commits an empty box. Without it, an empty box reverts. */
  onClear?: () => void;
}

/**
 * A text box for a hex color. A complete 6 or 8 digit hex applies as the user types,
 * a paste applies at once, and anything else applies on Enter or blur. With
 * `onlyChangeOnBlur`, everything applies on Enter or blur. Escape discards an edit that
 * has not applied yet.
 */
export const HexText = ({
  text,
  named = false,
  alpha,
  onChange,
  onClear,
  onlyChangeOnBlur = false,
  className,
  ...rest
}: HexTextProps): ReactElement => {
  const [draft, setDraft] = useState<string | null>(null);
  // A held paste commits the color it parsed to, since `alpha` can change before then.
  const [pasted, setPasted] = useState<color.Color | null>(null);
  const edit = (next: string | null): void => {
    setDraft(next);
    setPasted(null);
  };
  const commit = (raw: string): void => {
    edit(null);
    if (pasted != null) return onChange(pasted);
    if (named && raw.trim() === text) return;
    if (raw.trim() === "" && onClear != null) return onClear();
    const parsed = parseHexInput(raw, alpha);
    if (parsed != null) onChange(parsed);
  };
  return (
    <Input.Text
      className={CSS.cls(
        CSS.B("color-hex-text"),
        named && draft == null && CSS.M("named"),
        className,
      )}
      value={draft ?? text}
      onChange={(raw) => {
        edit(raw);
        // "fff" is also the start of "ffffff", so shorter forms wait for a commit.
        if (onlyChangeOnBlur || !COMPLETE_HEX.test(raw.trim())) return;
        const parsed = parseHexInput(raw, alpha);
        if (parsed != null) onChange(parsed);
      }}
      onBlur={() => {
        if (draft != null) commit(draft);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter" && draft != null) commit(draft);
        // The input blurs on Escape after this returns, so the blur must see no draft.
        if (e.key === "Escape") flushSync(() => edit(null));
      }}
      onPaste={(e) => {
        const parsed = parseHexInput(e.clipboardData.getData("text"), alpha);
        if (parsed == null) return;
        e.preventDefault();
        if (onlyChangeOnBlur) {
          setDraft(color.hex(parsed).slice(1));
          return setPasted(parsed);
        }
        edit(null);
        onChange(parsed);
      }}
      selectOnFocus
      {...rest}
    />
  );
};

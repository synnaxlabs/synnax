// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { runtime } from "@synnaxlabs/x";
import { Fragment, type ReactElement } from "react";

import type { Generic } from "@/generic";
import { Icon } from "@/icon";
import { type Binding, type Chord, isMac } from "@/shortcut/chord";
import { Keys } from "@/shortcut/Keys";
import { useContext } from "@/shortcut/Provider";
import { Text as Base } from "@/text";

/** Props for {@link Text}. */
export type TextProps<E extends Generic.ElementType = "p"> = Base.TextProps<E> & {
  /** The platform whose modifier symbols print. Defaults to the provider's. */
  os?: runtime.OS;
} & (
    | {
        /** The command whose first binding prints. */
        command: string;
        binding?: never;
      }
    | {
        /**
         * A binding to print that no command owns, such as a mouse gesture or a lone
         * modifier.
         */
        binding: Binding;
        command?: never;
      }
  );

const KEY_TEXT: Record<string, ReactElement | string> = {
  Enter: <Icon.Keyboard.Return />,
  ArrowUp: <Icon.Keyboard.Arrow.Up />,
  ArrowDown: <Icon.Keyboard.Arrow.Down />,
  ArrowLeft: <Icon.Keyboard.Arrow.Left />,
  ArrowRight: <Icon.Keyboard.Arrow.Right />,
  Escape: "Esc",
  Plus: "+",
  PageUp: "Page Up",
  PageDown: "Page Down",
  Click: <Icon.Click />,
  RightClick: "Right click",
  RightDrag: "Right drag",
  MiddleClick: "Middle click",
  MiddleDrag: "Middle drag",
};

// Apple menus show the backspace key as the delete glyph.
const MAC_KEY_TEXT: Record<string, ReactElement | string> = {
  ...KEY_TEXT,
  Backspace: "⌫",
};

const CONTROL = <Icon.Keyboard.Control />;
const OPTION = <Icon.Keyboard.Option />;
const SHIFT = <Icon.Keyboard.Shift />;
const COMMAND = <Icon.Keyboard.Command />;

// macOS prints modifiers in Apple's order, ⌃ ⌥ ⇧ ⌘. Other platforms spell them out, and
// Control is the same key as Mod there.
const symbols = (chord: Chord, mac: boolean): (ReactElement | string)[] => {
  const out: (ReactElement | string)[] = [];
  if (mac) {
    if (chord.control) out.push(CONTROL);
    if (chord.alt) out.push(OPTION);
    if (chord.shift) out.push(SHIFT);
    if (chord.mod) out.push(COMMAND);
    if (chord.key.length > 0) out.push(MAC_KEY_TEXT[chord.key] ?? chord.key);
    return out;
  }
  if (chord.mod || chord.control) out.push("Ctrl");
  if (chord.alt) out.push("Alt");
  if (chord.shift) out.push("Shift");
  if (chord.key.length > 0) out.push(KEY_TEXT[chord.key] ?? chord.key);
  return out;
};

/**
 * Renders a label followed by the first binding of a command, or by a given binding,
 * one chip of keys for each chord, with the modifier symbols of the provider's
 * platform. A command with no binding shows only its label, or nothing.
 *
 * @example <Shortcut.Text command="save">Save</Shortcut.Text>
 */
export const Text = <E extends Generic.ElementType = "p">({
  command,
  binding: given,
  children,
  level,
  os: givenOS,
  ...rest
}: TextProps<E>): ReactElement | null => {
  const { bindings, os: providerOS } = useContext();
  const os = givenOS ?? providerOS;
  let binding = given;
  if (binding == null && command != null) [binding] = bindings(command);
  if (binding == null && children == null) return null;
  const mac = isMac(os);
  return (
    <Base.Text level={level} gap="small" {...rest}>
      {children}
      {binding?.map((chord, i) => (
        <Fragment key={i}>
          {i > 0 && "then"}
          <Keys symbols={symbols(chord, mac)} level={level} />
        </Fragment>
      ))}
    </Base.Text>
  );
};

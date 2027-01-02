// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/components/keys/Keys.css";

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { text } from "@synnaxlabs/x";
import type { ComponentPropsWithoutRef, ReactElement } from "react";

import { toText } from "@/components/keys/text";

export interface KeysProps extends ComponentPropsWithoutRef<"span"> {
  /** The keys, such as "Mod+K". Mod prints as Command on macOS and Ctrl elsewhere. */
  keys: string;
  level?: text.Level;
}

/**
 * Renders a shortcut in the keys of the reader's platform, sized to fit running text.
 * The docs build to static HTML, where Shortcut.Text cannot detect the platform, so the
 * page holds both key sets and the root's data-os attribute shows one. The Markdown
 * export prints data-text in place of the keycaps.
 */
export const Keys = ({ keys, level, className, ...rest }: KeysProps): ReactElement => {
  const binding = Shortcut.parse(keys);
  return (
    <span
      className={className == null ? "docs-keys" : `docs-keys ${className}`}
      data-text={toText(keys)}
      {...rest}
    >
      <Shortcut.Text
        el="span"
        binding={binding}
        level={level}
        os="macOS"
        className="docs-keys__mac"
      />
      <Shortcut.Text
        el="span"
        binding={binding}
        level={level}
        os="Windows"
        className="docs-keys__pc"
      />
    </span>
  );
};

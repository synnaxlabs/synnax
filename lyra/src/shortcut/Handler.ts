// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useCommand } from "@/shortcut/Area";

/** Props for {@link Handler}. */
export interface HandlerProps {
  /** The command to provide. */
  command: string;
  /** Runs when the command runs. */
  onRun: () => void;
  /**
   * Runs onRun again on each repeat of a held key, as a held arrow key scrolls. It
   * suits a command that steps, such as a zoom. Defaults to false.
   */
  repeat?: boolean;
}

/**
 * Provides a command to the enclosing area while it is mounted. Render it only while
 * the command applies, so the key goes to the next area the rest of the time.
 */
export const Handler = ({ command, onRun, repeat }: HandlerProps): null => {
  useCommand(command, onRun, { repeat });
  return null;
};

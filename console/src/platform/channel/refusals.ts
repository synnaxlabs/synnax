// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, resource } from "@synnaxlabs/client";

/** @returns whether a record does not take a change as it is. */
export const isRefused = ({ changes }: channel.AffectedProgram): boolean =>
  changes.some(({ refused }) => refused);

/**
 * @returns whether the Core refuses a change because of one of the programs. A task can
 * do that, and so can the calculation of the edited channel, which the programs list
 * under the channel. Any other program only stops working.
 */
export const isChangeRefused = (
  programs: readonly channel.AffectedProgram[],
  edited?: resource.ID,
): boolean =>
  programs.some(
    (program) =>
      isRefused(program) &&
      (program.record.type === "task" ||
        (edited != null && resource.idsEqual(program.record, edited))),
  );

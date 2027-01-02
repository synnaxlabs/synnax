// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

export interface AffectedProgramsProps {
  programs: channel.AffectedProgram[];
  /** The number of other records, which the user cannot open. */
  hidden?: number;
}

const lineOf = ({ line, message }: channel.ProgramChange): string =>
  line === 0 ? message : `Line ${line}: ${message}`;

/** The records whose programs a change affects, with what changes in each. */
export const AffectedPrograms = ({
  programs,
  hidden = 0,
}: AffectedProgramsProps): ReactElement => (
  <Flex.Box y gap="medium">
    {programs.map(({ record, name, changes }) => (
      <Flex.Box key={record.key} y gap="tiny">
        <Text.Text level="small" weight={500}>
          {name}
        </Text.Text>
        {changes.map((change) => {
          const line = lineOf(change);
          return (
            <Text.Text
              key={line}
              level="small"
              color={9}
              status={change.refused || change.blocking ? "error" : undefined}
            >
              {line}
            </Text.Text>
          );
        })}
      </Flex.Box>
    ))}
    {hidden > 0 && (
      <Text.Text level="small" color={9}>
        {hidden}
        {programs.length > 0 && " more"} that you cannot open
      </Text.Text>
    )}
  </Flex.Box>
);

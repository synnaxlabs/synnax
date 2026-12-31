// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useEffect } from "react";

import { Aether } from "@/aether";
import { table } from "@/table/aether";
import type { CopyRead } from "@/table/queries";
import { poll, type UseTextsReturn } from "@/table/texts";
import { Options } from "@/vis/options";

interface GroupProps extends Pick<UseTextsReturn, "receiveReads"> {
  /** The values to read. They take their names from one enumeration or from none. */
  reads: CopyRead[];
}

const Group = ({ reads, receiveReads }: GroupProps): null => {
  const { enumeration } = reads[0];
  const { states, loading } = Options.use(enumeration);
  const names = states.map((s) => ({ value: s.value, name: Options.optionName(s) }));
  const {
    methods: { texts },
  } = Aether.useUnidirectional({
    type: table.Reads.TYPE,
    schema: table.Reads.stateZ,
    methods: table.Reads.methodsZ,
    state: {
      reads: reads.map(({ key, channel, precision, notation, units }) => ({
        key,
        channel,
        precision,
        notation,
        units,
      })),
      names: enumeration == null ? undefined : loading ? null : names,
    },
  });
  useEffect(() => {
    let all = true;
    return poll(async () => {
      const isAll = all;
      // After an answer that fails to come, the next one gives every text.
      all = true;
      const changed = await texts({ all: isAll });
      all = false;
      return changed;
    }, receiveReads);
  }, [reads, texts, receiveReads]);
  return null;
};

/**
 * CopyReads reads the selected values that a copy takes from cells that can be off the
 * page. A value costs one source in the worker, and no cell on the page.
 */
export const CopyReads = ({ reads, ...rest }: GroupProps): ReactElement => (
  <>
    {[...Map.groupBy(reads, ({ enumeration }) => enumeration)].map(([key, group]) => (
      <Group key={key ?? ""} reads={group} {...rest} />
    ))}
  </>
);

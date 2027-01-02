// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, errors } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

import { type Asker, createAsker } from "@/feature/cluster/replication/asker";
import { type Effect, effectOf } from "@/feature/cluster/replication/effect";
import { type Request, retrievePreview } from "@/feature/cluster/replication/exchange";

/** What one Core would send to another, or why it cannot. */
export interface Outcome {
  effect?: Effect;
  error?: Error;
}

type Outcomes = ReadonlyMap<string, Outcome>;

const ask = async (requests: Request[]): Promise<Map<string, Outcome>> => {
  const outcomes = new Map<string, Outcome>();
  // One after the other, as they are all for one Core.
  for (const request of requests)
    try {
      const preview = await retrievePreview(request);
      outcomes.set(request.key, { effect: effectOf(preview, request.samples) });
    } catch (e) {
      outcomes.set(request.key, { error: errors.fromUnknown(e) });
    }
  return outcomes;
};

/** What a request asks, without the clients, to tell a new one from an old one. */
const questionOf = ({ key, link, choice, samples, policy }: Request) => ({
  key,
  link,
  choice,
  samples,
  policy,
});

/**
 * @returns what each pair of Cores would send, by the key of the pair. It asks again
 * when a request changes, and keeps the last answer until the next one.
 */
export const useOutcomes = (requests: readonly Request[]): Outcomes => {
  const [outcomes, setOutcomes] = useState<Outcomes>(() => new Map());
  const askersRef = useRef(new Map<string, Asker<Request[]>>());
  const askedRef = useRef(new Map<string, unknown>());
  useEffect(() => {
    Map.groupBy(requests, ({ from }) => from.key).forEach((bySender, sender) => {
      const question = [bySender[0].client.key, ...bySender.map(questionOf)];
      if (deep.equal(askedRef.current.get(sender), question)) return;
      askedRef.current.set(sender, question);
      let asker = askersRef.current.get(sender);
      if (asker == null) {
        asker = createAsker<Request[], Outcomes>({
          ask,
          onAnswer: (next) => setOutcomes((prev) => new Map([...prev, ...next])),
          onError: console.error,
        });
        askersRef.current.set(sender, asker);
      }
      asker.ask(bySender);
    });
  }, [requests]);
  useEffect(
    () => () => {
      askersRef.current.forEach((asker) => asker.stop());
      askersRef.current.clear();
      askedRef.current.clear();
    },
    [],
  );
  return outcomes;
};

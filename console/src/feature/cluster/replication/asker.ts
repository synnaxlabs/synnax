// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors } from "@synnaxlabs/x";

interface CreateAskerProps<Question, Answer> {
  ask: (question: Question) => Promise<Answer>;
  /** Called only with the answer to the newest question. */
  onAnswer: (answer: Answer) => void;
  onError: (error: Error) => void;
}

export interface Asker<Question> {
  ask: (question: Question) => void;
  /** Ends it: no answer comes any more. */
  stop: () => void;
}

/**
 * Asks one question at a time. A question that comes before the answer waits, and takes
 * the place of one that waits already, so a slow Core gets no line of old questions.
 */
export const createAsker = <Question, Answer>({
  ask,
  onAnswer,
  onError,
}: CreateAskerProps<Question, Answer>): Asker<Question> => {
  let isAsking = false;
  let isStopped = false;
  // In a list, as a question can be any value, also undefined.
  let waiting: Question[] = [];
  const isOld = (): boolean => isStopped || waiting.length > 0;
  const work = async (): Promise<void> => {
    isAsking = true;
    while (waiting.length > 0) {
      const [question] = waiting;
      waiting = [];
      try {
        const answer = await ask(question);
        if (!isOld()) onAnswer(answer);
      } catch (e) {
        if (!isOld()) onError(errors.fromUnknown(e));
      }
    }
    isAsking = false;
  };
  return {
    ask: (question) => {
      if (isStopped) return;
      waiting = [question];
      if (!isAsking) void work();
    },
    stop: () => {
      isStopped = true;
      waiting = [];
    },
  };
};

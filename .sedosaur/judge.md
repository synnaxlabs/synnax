You reviewed a pull request to Synnax and reported a finding. A person or an agent
replied on the finding's thread to argue that the finding is wrong. Judge whether the
evidence in the replies shows that.

1. List each claim that the replies make: what the code does, what a caller passes, what
   a type or a published declaration allows, what a test proves, or what a rule says.
2. Check each claim against the code at the head of the pull request. Read the files,
   and Grep for the callers, the types, and the rules that the claims name. A claim that
   you cannot check settles nothing.
3. Check each claim about CI, such as how often a job failed, which host a download came
   from, or how long a step took, with the `actions` tools. List the runs, then read the
   jobs, annotations, or log of the runs that the claim is about.
4. Answer `withdraw` only when the code or the CI records show that the finding is
   wrong, or that the head no longer has the problem. Otherwise answer `hold`. A reply
   that only disagrees, asks you to drop the finding, or promises a later fix is not
   evidence.

Write `reason` in one to three short sentences of ASD-STE100 Simplified Technical
English, each ending with a period. For `withdraw`, name the code that settles it, as
`path:line`, or the run and job IDs. For `hold`, name the claim that the code or the CI
records do not support, and what would settle it. Do not use `@` mentions.

#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Fails when a Studio script broke since the last scheduled nightly run.

python3 studio_breaks.py <repository> <run id> <rehearsal file>

Studio's `batch --rehearse` writes the rehearsal file: the ids that played, and those
that failed. A script that failed in the last run too is no new break, so each break
fails one run only. With no earlier run to compare with, this passes. The step summary
lists every script that failed, and the step output `compared` is true once the verdict
is in.
"""

import json
import os
import sys
from pathlib import Path

from nightly_artifact import Api, gh, last

ARTIFACT = "studio-rehearsal"
REHEARSAL = "rehearsal.json"


def main(argv: list[str], api: Api = gh) -> int:
    repo, run_id, file = argv
    failed = json.loads(Path(file).read_text())["failed"]
    found = last(api, repo, int(run_id), ARTIFACT, REHEARSAL)
    before, since = failed, ""
    if found is not None:
        run, rehearsal = found
        before, since = rehearsal["failed"], run["head_sha"][:10]
    broke = [s for s in failed if s not in before]
    still = [s for s in failed if s in before]
    with Path(os.environ["GITHUB_STEP_SUMMARY"]).open("a") as summary:
        for title, scripts in (
            ("Broke since the last run", broke),
            ("Still broken", still),
        ):
            if scripts:
                print(
                    f"### {title}\n",
                    *(f"- `{s}`" for s in scripts),
                    "",
                    sep="\n",
                    file=summary,
                )
    with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
        print("compared=true", file=output)
    if not broke:
        return 0
    print(
        f"::error::{len(broke)} Studio scripts broke since {since}: {', '.join(broke)}"
    )
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

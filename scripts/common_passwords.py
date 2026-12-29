#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Writes the list of common passwords that the Core refuses.

Usage: python3 scripts/common_passwords.py

Every entry comes from Pwdb-Public (MIT), the 10 million most used passwords of one
billion leaked logins. Most of its long entries are random strings, or names and numbers
of one person. So the list keeps only an entry that at least MIN_ACCOUNTS accounts of a
second leak, RockYou, also use. Nothing else of RockYou goes into the list.

The downloads are about 150 MB. Read the diff before you commit it: it must hold no
personal data.
"""

import hashlib
import io
import re
import tarfile
import urllib.request
from collections import Counter
from collections.abc import Iterable
from pathlib import Path

PWDB = (
    "https://raw.githubusercontent.com/ignis-sec/Pwdb-Public/"
    "9b53917431ed5cd57cd6cbec8c3a19cf9a5cd8dd"
)
WORDS_URL = f"{PWDB}/wordlists/ignis-10M.txt"
WORDS_SHA256 = "18dc49ca32b62455a61e3398f4ab9f93eb700ff142fa0d4b9fd11a727f3b80e4"
LICENSE_URL = f"{PWDB}/LICENSE"
LICENSE_SHA256 = "4088d581cba171b1aa6f880ad3fb5327e2d6de415621cf8b80685ac506c0cae1"
ACCOUNTS_URL = (
    "https://raw.githubusercontent.com/danielmiessler/SecLists/"
    "d3d6b5508b08e469e2e59560e6251b9f0fbf10f3"
    "/Passwords/Leaked-Databases/rockyou-withcount.txt.tar.gz"
)
ACCOUNTS_SHA256 = "f006343ca69dbf6de1e71b93895e0571f115be0a0226bc9df4d83526e11bbe2b"
OUTPUT = Path(__file__).parents[1] / "core/pkg/service/auth/password/common.txt"

# The limits of Plaintext in schemas/synnax/password.oracle. The Core refuses any other
# password for its length.
MIN_LENGTH = 15
MAX_LENGTH = 256
MIN_ACCOUNTS = 3


def count_accounts(lines: Iterable[bytes]) -> Counter[str]:
    """Returns the accounts per lowercase password.

    :param lines: Lines of a count, a space, and a password. A line that is not UTF-8 is
        skipped.
    """
    accounts: Counter[str] = Counter()
    for line in lines:
        match = re.fullmatch(rb" *(\d+) (.*)\n?", line)
        if match is None:
            continue
        try:
            accounts[match[2].decode().lower()] += int(match[1])
        except UnicodeDecodeError:
            continue
    return accounts


def select(words: Iterable[str], accounts: Counter[str]) -> list[str]:
    """Returns the lowercase words to refuse, sorted and with no duplicates."""
    return sorted(
        {
            word
            for word in map(str.lower, words)
            if MIN_LENGTH <= len(word) <= MAX_LENGTH and accounts[word] >= MIN_ACCOUNTS
        }
    )


def render(entries: Iterable[str], license_text: str) -> str:
    """Returns the file: a comment with the source and license, an empty line, and one
    entry per line.
    """
    comment = (
        "Common passwords, from scripts/common_passwords.py. Do not edit.\n"
        f"Source: {WORDS_URL}\n\n{license_text.strip()}"
    )
    lines = [f"# {line}".rstrip() for line in comment.split("\n")]
    return "\n".join([*lines, "", *entries, ""])


def download(url: str, sha256: str) -> bytes:
    """Returns the body of url.

    :raises ValueError: if the body does not have the given SHA-256 hash.
    """
    with urllib.request.urlopen(url) as res:
        body: bytes = res.read()
    if (got := hashlib.sha256(body).hexdigest()) != sha256:
        raise ValueError(f"{url} has the SHA-256 hash {got}, not {sha256}")
    return body


def main() -> None:
    license_text = download(LICENSE_URL, LICENSE_SHA256).decode()
    words = download(WORDS_URL, WORDS_SHA256).decode().split("\n")
    archive = io.BytesIO(download(ACCOUNTS_URL, ACCOUNTS_SHA256))
    with tarfile.open(fileobj=archive) as tar:
        file = tar.extractfile("rockyou-withcount.txt")
        assert file is not None
        accounts = count_accounts(file)
    entries = select(words, accounts)
    OUTPUT.write_text(render(entries, license_text), encoding="utf-8", newline="\n")
    print(f"wrote {len(entries)} passwords to {OUTPUT}")


if __name__ == "__main__":
    main()

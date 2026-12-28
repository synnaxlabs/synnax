#!/bin/bash
Z=internal/checkpoint/testdata/zz
bash $Z/last.sh
bash $Z/brk.sh none head-lost-by-prepare head-no-wake sequence-less write-no-lastsync gone-when-kept head-not-removed prepare-keeps-failed prepare-no-sync clean-error-lost unread-part-lost | tee $HOME/factory-bench/checker-ck/last.brk

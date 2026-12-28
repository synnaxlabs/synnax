#!/bin/bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH
O=$HOME/factory-bench/checker-p9r; mkdir -p "$O"; rm -f "$O"/*
F=$(grep "^FILES=" testdata/zz/first.sh | cut -d"'" -f2)
go tool ginkgo --no-color --race --procs=5 --focus-file="$F" . > "$O/race" 2>&1
grep -h '^Ran [0-9]' "$O/race"; echo "races $(grep -c 'DATA RACE' "$O/race")"; grep -h '\[FAIL\]\|\[PANICKED\|\[TIMEDOUT\|\[INTERRUPTED' "$O/race" | sort -u | cut -c1-220 | head -20

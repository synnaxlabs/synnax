#!/bin/bash
export LC_ALL=C; root=$(pwd)
G() { go tool ginkgo --no-color --timeout 6m "$@" > "$root/out.txt" 2>&1; c=$?; r=$(grep -aE '^Ran|Failed to compile' "$root/out.txt" | tail -1 | cut -c1-60); f=$(grep -aE '\[FAIL\]|\[PANICKED|\.go:[0-9]+:[0-9]+: ' "$root/out.txt" | head -1 | cut -c1-170); }
arc() { (cd arc/go && G ./join ./stl/join; echo "__$1 arc $c $r | $f"; exit $c); }
read_() { (cd core && G --focus "Converted stamps" ./pkg/service/framer/iterator; echo "__$1 iterator $c $r | $f"; exit $c); }
pick() { (cd core && G ./pkg/service/calculation; echo "__$1 calculation $c $r | $f"; exit $c); }
arc none; read_ none; pick none
for m in $(python3 -I mutants8215.py); do
  python3 -I mutants8215.py "$m" || { echo "__$m NOT_APPLIED"; continue; }
  case $m in
    inner_*|stale_*|good_*) pick "$m";;
    *) arc "$m" && read_ "$m";;
  esac
  git checkout -q -- arc core
done
echo __end

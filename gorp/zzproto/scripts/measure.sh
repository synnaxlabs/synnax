# Usage: bash measure.sh DIR... (run from the gorp module root). Prints the -race
# compile time of each package (3 runs, dependencies cached) and its text symbols.
set -e
out=$(mktemp -d)
go build -race $(printf "./%s " "$@")
for d in "$@"; do
  for r in 1 2 3; do
    echo "// $RANDOM$RANDOM" >> $d/x.go
    s=$(python3 -c 'import time;print(time.time())')
    go build -race -o $out/x.a ./$d
    e=$(python3 -c 'import time;print(time.time())')
    echo "$d run$r $(python3 -c "print(round($e-$s,2))") s"
  done
  echo "$d funcs $(go tool nm $out/x.a | grep -c ' T ')"
done
rm -rf $out

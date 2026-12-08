set -e
cd /private/tmp/claude-501/s/632993562906/scratchpad/sy7431/gorp
go build -race ./zzproto/... 
for d in v1 p1 v10 p10; do
  for r in 1 2 3; do
    echo "// $RANDOM$RANDOM" >> zzproto/$d/x.go
    s=$(python3 -c 'import time;print(time.time())')
    go build -race -o /private/tmp/claude-501/s/632993562906/scratchpad/$d.a ./zzproto/$d
    e=$(python3 -c 'import time;print(time.time())')
    echo "$d run$r $(python3 -c "print(round($e-$s,2))") s"
  done
  echo "$d funcs $(go tool nm /private/tmp/claude-501/s/632993562906/scratchpad/$d.a | grep -c ' T ')"
done

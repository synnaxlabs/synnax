set -e
export GOCACHE=$(mktemp -d)
cd /private/tmp/claude-501/s/632993562906/scratchpad/sy7431/core
go list -deps -export -test -f '{{.ImportPath}}|{{.Export}}' ./pkg/api/config ./pkg/service ./pkg/api/label ./pkg/service/label ./pkg/service/channel ./pkg/service/schematic ./pkg/distribution/channel > $GOCACHE.list
mkdir -p /private/tmp/claude-501/s/632993562906/scratchpad/arch
i=0; while IFS='|' read p f; do [ -n "$f" ] || continue; case "$p" in *synnaxlabs/synnax*) i=$((i+1)); cp "$f" /private/tmp/claude-501/s/632993562906/scratchpad/arch/$i.a; echo "$p|/private/tmp/claude-501/s/632993562906/scratchpad/arch/$i.a";; esac; done < $GOCACHE.list > /private/tmp/claude-501/s/632993562906/scratchpad/sample.txt
rm -rf $GOCACHE $GOCACHE.list

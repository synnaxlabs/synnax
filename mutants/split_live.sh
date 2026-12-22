set -u
git rev-parse HEAD HEAD^
P=./pkg/service/framer
go tool ginkgo build $P || exit 1
cd $P
for i in 1 2 3 4 5; do echo "== round $i"; ./framer.test -ginkgo.no-color -ginkgo.v -ginkgo.focus='Check:.an.input.that.comes.in.several.series'; echo "rc $?"; done

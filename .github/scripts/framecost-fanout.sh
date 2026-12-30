#!/usr/bin/env bash
# framecost-fanout.sh BIN [WRAPPER...]
#
# Runs TestFrameCostPixels from one precompiled internal/ui/theme test binary
# across 4 balanced parallel processes (3 explicit scene buckets + 1 catch-all
# -test.skip bucket so any scene added later still runs). Optional WRAPPER
# args (e.g. xvfb-run -a) are prefixed to each process.
#
# Fails if any process fails, runs no tests, repeats a subtest, or drops any
# expected scene.
set -u
if [ $# -lt 1 ]; then
	echo "usage: framecost-fanout.sh BIN [WRAPPER...]" >&2
	exit 2
fi
bin=$1
shift
wrap=("$@")
tmp=${RUNNER_TEMP:-${TMPDIR:-/tmp}}
tmp=${tmp//\\//}
out=$(mktemp -d "$tmp/framecost.XXXXXX")

b1='light-2x-sidebar|light-1\.5x-sidebar|light-1x-inspect-1\.963|dark-1x-fraction|light-1x-sidebar'
b2='light-2x-no-sidebar|light-1\.5x-no-sidebar|light-1x-scaled-1\.37|dark-1\.5x-sidebar|light-1x-no-sidebar'
b3='light-2x-peach|dark-2x-sidebar|dark-1x-inspect-1\.963|light-1\.25x-sidebar|dark-1\.25x-sidebar|dark-1x-sidebar'
all="$b1|$b2|$b3"

runs=(
	"^TestFrameCostPixels\$/^($b1)\$"
	"^TestFrameCostPixels\$/^($b2)\$"
	"^TestFrameCostPixels\$/^($b3)\$"
	"^TestFrameCostPixels\$"
)
skips=(
	""
	""
	""
	"^TestFrameCostPixels\$/^($all)\$"
)

pids=()
i=0
while [ "$i" -lt 4 ]; do
	args=(-test.v -test.count=1 -test.paniconexit0 "-test.run=${runs[$i]}")
	[ -z "${skips[$i]}" ] || args+=("-test.skip=${skips[$i]}")
	{
		# shellcheck disable=SC2086 # FANOUT_FLAGS splits on purpose
		${wrap[@]+"${wrap[@]}"} "$bin" "${args[@]}" ${FANOUT_FLAGS:-} 2>&1
		echo "$?" >"$out/$i.rc"
	} | tee "$out/$i.log" | awk -v p="[$i] " '{ print p $0; fflush() }' &
	pids+=($!)
	echo "framecost process $i: ${wrap[*]:-} $bin ${args[*]} ${FANOUT_FLAGS:-}"
	i=$((i + 1))
done

rc=0
i=0
while [ "$i" -lt 4 ]; do
	wait "${pids[$i]}"
	st=$(cat "$out/$i.rc" 2>/dev/null || echo 1)
	log=$out/$i.log
	if [ "$st" -eq 0 ] && grep -q '^testing: warning: no tests to run' "$log"; then
		echo "::error::framecost process $i ran no tests"
		st=1
	fi
	if [ "$st" -ne 0 ]; then
		echo "== framecost process $i failed (exit $st)"
		cat "$log"
		echo "::error::framecost process $i failed (exit $st)"
		rc=1
	fi
	i=$((i + 1))
done

grep -h -o -E -- '--- (PASS|FAIL|SKIP): TestFrameCostPixels/[^ ]+ ' "$out"/*.log | awk '{print $3}' | sort >"$out/ran"
dups=$(uniq -d "$out/ran" | tr '\n' ' ')
if [ -n "$dups" ]; then
	echo "::error::framecost-fanout: duplicate subtests: $dups"
	rc=1
fi
count=$(wc -l <"$out/ran" | tr -d ' ')
if [ "$count" -lt 24 ]; then
	echo "::error::framecost-fanout: only $count TestFrameCostPixels subtests ran (want >= 24)"
	rc=1
fi
echo "framecost-fanout: $count TestFrameCostPixels subtests passed across 4 processes"
exit $rc

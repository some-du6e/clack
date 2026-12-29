#!/usr/bin/env bash
# fanout.sh BIN TEST PARENT SET...
# fanout.sh BIN TEST -- PARENT SET... [-- PARENT SET...]...
#
# Runs one test's subtests in parallel processes of one test binary (built
# once with go test -c), from the package's directory:
#   - single-parent form: one process per SET under PARENT, plus one process
#     for everything else in TEST (-test.skip of every SET).
#   - multi-parent form (--): for each PARENT block, one process per SET plus
#     one catch-all process for the remaining subtests of that PARENT.
#
# Fails if a process fails or runs no test, if a SET names a subtest that
# didn't run, or if a subtest ran twice: together the processes run every
# subtest once. Each process's output streams to the log as it comes, its
# lines marked [i], so a job its budget stops keeps what was printed.
set -u
if [ $# -lt 4 ]; then
	echo "usage: fanout.sh BIN TEST PARENT SET..." >&2
	exit 2
fi
bin=$1 test=$2
shift 2
tmp=${RUNNER_TEMP:-${TMPDIR:-/tmp}}
tmp=${tmp//\\//} # D:\a\_temp on Windows: D:/a/_temp for Git Bash's mktemp
out=$(mktemp -d "$tmp/fanout.XXXXXX")

runs=() skips=() expect=()
if [ "$1" = "--" ]; then
	shift
	while [ $# -gt 0 ]; do
		parent=$1
		shift
		sets=()
		while [ $# -gt 0 ] && [ "$1" != "--" ]; do
			sets+=("$1")
			shift
		done
		[ $# -gt 0 ] && [ "$1" = "--" ] && shift
		if [ "${#sets[@]}" -eq 0 ]; then
			echo "fanout.sh: empty group for parent $parent" >&2
			exit 2
		fi
		all=$(
			IFS='|'
			echo "${sets[*]}"
		)
		for set in "${sets[@]}"; do
			runs+=("^$test\$/^$parent\$/^($set)\$")
			skips+=("")
			IFS='|' read -r -a names <<<"$set"
			for name in "${names[@]}"; do
				expect+=("$test/$parent/$name")
			done
		done
		runs+=("^$test\$/^$parent\$")
		skips+=("^$test\$/^$parent\$/^($all)\$")
	done
else
	parent=$1
	shift
	all=$(
		IFS='|'
		echo "$*"
	)
	for set in "$@"; do
		runs+=("^$test\$/^$parent\$/^($set)\$")
		skips+=("")
		IFS='|' read -r -a names <<<"$set"
		for name in "${names[@]}"; do
			expect+=("$test/$parent/$name")
		done
	done
	runs+=("^$test\$")
	skips+=("^$test\$/^$parent\$/^($all)\$")
fi

n=${#runs[@]}
pids=()
i=0
while [ "$i" -lt "$n" ]; do
	args=(-test.v -test.count=1 -test.paniconexit0 "-test.run=${runs[$i]}")
	[ -z "${skips[$i]}" ] || args+=("-test.skip=${skips[$i]}")
	{
		# shellcheck disable=SC2086 # FANOUT_FLAGS splits on purpose
		"$bin" "${args[@]}" ${FANOUT_FLAGS:-} 2>&1
		echo "$?" >"$out/$i.rc"
	} | tee "$out/$i.log" | awk -v p="[$i] " '{ print p $0; fflush() }' &
	pids+=($!)
	echo "process $i: ${args[*]} ${FANOUT_FLAGS:-}"
	i=$((i + 1))
done
rc=0
i=0
while [ "$i" -lt "$n" ]; do
	wait "${pids[$i]}"
	st=$(cat "$out/$i.rc" 2>/dev/null || echo 1)
	log=$out/$i.log
	what="-test.run=${runs[$i]}${skips[$i]:+ -test.skip=${skips[$i]}}"
	if [ "$st" -eq 0 ] && grep -q '^testing: warning: no tests to run' "$log"; then
		echo "::error::fanout process $i ($what) ran no test"
		st=1
	fi
	if [ "$st" -eq 0 ]; then
		echo "process $i passed: $what"
	else
		echo "== process $i failed (exit $st): $what"
		cat "$log"
		echo "::error::fanout process $i ($what) failed (exit $st)"
		rc=1
	fi
	i=$((i + 1))
done
grep -h -o -E -- "--- (PASS|FAIL|SKIP): $test/[^ /]+/[^ ]+ " "$out"/*.log | awk '{print $3}' | sort >"$out/ran"
dups=$(uniq -d "$out/ran" | tr '\n' ' ')
if [ -n "$dups" ]; then
	echo "::error::fanout: subtests that ran more than once: $dups"
	rc=1
fi
for exp in "${expect[@]}"; do
	if ! grep -qx -- "$exp" "$out/ran"; then
		echo "::error::fanout: $exp didn't run (renamed or gone?)"
		rc=1
	fi
done
echo "fanout: $(wc -l <"$out/ran" | tr -d ' ') subtest results of $test from $n processes"
exit $rc

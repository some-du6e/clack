#!/usr/bin/env python3
"""ci.yml's `go test ./...`, split over parallel jobs, and the check that
the split dropped nothing.

  test-shard.py run  --heavy PKG,PKG --shard K/N [--split M] [--times FILE] --out DIR
  test-shard.py run  --heavy PKG,PKG --rest [--part K/N] --out DIR
  test-shard.py full --heavy PKG,PKG --split N [--times FILE] [--timeout D] --out DIR
  test-shard.py check [--baseline FILE.jsonl] DIR...
  test-shard.py times [--heavy PKG,PKG] DIR... > .github/test-times.json

The heavy packages' top-level tests (Test*, Fuzz*, Example*: what
`go test` runs without -bench) are split into N shards. With --times
(a JSON object of "PKG Test": seconds, from earlier runs' `go test -json`)
each package's tests are packed by their recorded times, longest first,
each into the shard with the least so far, so the shards take about as
long; a test with no recorded time counts as its package's median.
Without it they are hashed by name. Every shard computes the same split
from the same test lists and file. --rest runs every other package of
`go list ./...` whole; --part K/N runs one of N parts of them, packed by
REST_SECONDS. Each run writes DIR/shard.json (the package list,
the heavy packages' test lists, this shard's share) and DIR/*.jsonl
(`go test -json`). `times` reads shard DIRs (test-shard-* artifacts) and
prints their tests' times, averaged over the DIRs that ran each.

With --split M a shard runs as M shares of its own, shards (K-1)M+1..KM
of NM, each its own go test per heavy package, all at once, in DIR/1..NM
(check and times take a DIR of such subdirectories in place of a shard's):
a test binary gets Go's 10 min default -timeout, which internal/ui's
quarter of the suite neared (433 s at 2026-11-23's times).

full is `go test ./...` in one job, every package at once, with each
heavy package run as N go test processes of its shards' tests instead of
one: Go's -timeout counts from a test binary's start, and internal/ui's
alone neared ci full-test's 30 min (1,713 s in reply-box-2's 45128655580),
while the runner sat idle under it once the other packages were done.
The suite's load stays whole in the one job (what full-test is for), and
each process gets the timeout. It compiles every heavy package's test
binary once first (`go test -exec=true`: concurrent go commands compile
the same packages each), then starts the N shares and the rest at once,
DIR/1..N and DIR/rest laid out as `run` lays out a shard's DIR, and ends
with `check` over them.

check reads every shard's DIR and fails unless all shards saw the same
packages and test lists, every package finished in the shards that own
it, and each heavy package's tests ran (pass, fail or skip) exactly once
across the shards. With --baseline (a `go test -json ./...` of the
unsplit layout), it also diffs the two sets of test names.
"""
import argparse
import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import zlib

TOP = re.compile(r'^(Test|Fuzz|Example)\w*$')

# the slow packages outside the heavy ones, seconds in linux-test's rest
# shard (ci run 51518776200), to split --rest into even parts; a package
# not listed counts as 2 s. Only balance depends on it: every package
# lands in exactly one part whatever it says.
REST_SECONDS = {
    'internal/ui/popups': 182, 'internal/core': 173, 'internal/taut': 142,
    'internal/ui/views': 127, 'internal/ui/composer': 79, 'internal/jsrt': 74,
    'internal/imgcache': 58, 'internal/ui/canvasview': 53, 'internal/ui/huddleui': 38,
    'internal/media': 34, 'internal/huddle': 24, 'internal/ui/blockkit': 23,
    'internal/ui/inspect': 22, 'internal/ui/theme': 20, 'internal/slack': 17,
    'internal/ui/videoplayer': 15, 'internal/ui/listview': 13,
}


def rest_part(rest, part):
    """part 'K/N' of the rest packages: slowest first, each into the least
    loaded part, the same split in every job"""
    k, n = (int(x) for x in part.split('/'))
    if not 1 <= k <= n:
        raise SystemExit(f'bad --part {part}')

    def secs(p):
        return REST_SECONDS.get(p.split('/clack/', 1)[-1], 2)

    load, parts = [0] * n, [[] for _ in range(n)]
    for p in sorted(rest, key=lambda p: (-secs(p), p)):
        i = min(range(n), key=lambda i: (load[i], i))
        parts[i].append(p)
        load[i] += secs(p)
    return sorted(parts[k - 1])


def go_list_dirs():
    """returns (sorted import paths, {import path: dir}) from one `go list`."""
    out = subprocess.run(['go', 'list', '-f', '{{.ImportPath}}\t{{.Dir}}', './...'],
                         check=True, capture_output=True, text=True).stdout
    dirs = {}
    for line in out.splitlines():
        if '\t' in line:
            p, d = line.split('\t', 1)
            dirs[p] = d
    return sorted(dirs), dirs


def go_list():
    return go_list_dirs()[0]


def go_test_list(pkg, bin_path=None):
    if bin_path:
        p = subprocess.run([bin_path, '-test.list', '.*'], capture_output=True, text=True)
        if p.returncode != 0:
            sys.stdout.write(p.stdout + p.stderr)
            raise SystemExit(f'{bin_path} -test.list failed ({p.returncode})')
        return sorted(l for l in p.stdout.split() if TOP.match(l))
    p = subprocess.run(['go', 'test', '-list', '.*', pkg], capture_output=True, text=True)
    if p.returncode != 0:
        sys.stdout.write(p.stdout + p.stderr)
        raise SystemExit(f'go test -list {pkg} failed ({p.returncode})')
    return sorted(l for l in p.stdout.split() if TOP.match(l))


def compile_heavy(heavy, bindir):
    """compiles all heavy test binaries once in a single `go test -c` call.
    Returns {pkg: binary_path}."""
    os.makedirs(bindir, exist_ok=True)
    ext = '.exe' if os.name == 'nt' else ''
    bases = [p.rsplit('/', 1)[-1] for p in heavy]
    if len(set(bases)) == len(bases):
        p = subprocess.run(['go', 'test', '-c', '-o', bindir + os.sep, *heavy],
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        if p.returncode != 0:
            sys.stdout.write(p.stdout)
            raise SystemExit(f'go test -c {", ".join(heavy)} failed ({p.returncode})')
        return {pkg: os.path.join(bindir, f'{base}.test{ext}') for pkg, base in zip(heavy, bases)}
    bins = {}
    for i, pkg in enumerate(heavy):
        out = os.path.join(bindir, f'heavy-{i}.test{ext}')
        p = subprocess.run(['go', 'test', '-c', '-o', out, pkg],
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        if p.returncode != 0:
            sys.stdout.write(p.stdout)
            raise SystemExit(f'go test -c {pkg} failed ({p.returncode})')
        bins[pkg] = out
    return bins


def shard_of(pkg, name, n):
    return zlib.crc32(f'{pkg}.{name}'.encode()) % n


def pack(pkg, names, n, times):
    """{name: shard} for one package's tests: longest recorded first, each
    into the least loaded shard (the lowest on a tie); a test with no
    recorded time counts as the package's median."""
    known = sorted(times[f'{pkg} {t}'] for t in names if f'{pkg} {t}' in times)
    default = known[len(known) // 2] if known else 1.0
    load = [0.0] * n
    out = {}
    for t in sorted(names, key=lambda t: (-times.get(f'{pkg} {t}', default), t)):
        k = min(range(n), key=lambda i: (load[i], i))
        out[t] = k
        load[k] += times.get(f'{pkg} {t}', default)
    return out, load


def summarize(path):
    """Prints what plain `go test` would: each package's ok/FAIL line, and
    the output of failed tests (and of failed packages outside a test)."""
    out, failed, done = {}, set(), []
    with open(path) as f:
        for line in f:
            try:
                e = json.loads(line)
            except ValueError:
                print(line, end='')
                continue
            key = (e.get('Package', ''), e.get('Test', ''))
            if e.get('Action') == 'output':
                out.setdefault(key, []).append(e.get('Output', ''))
            elif e.get('Action') == 'fail':
                failed.add(key)
            if e.get('Action') in ('pass', 'fail', 'skip') and not e.get('Test'):
                done.append(key[0])
    for key in sorted(failed):
        if key[1]:
            print(f'::group::FAIL {key[0]} {key[1]}')
            sys.stdout.write(''.join(out.get(key, [])))
            print('::endgroup::')
    for pkg in done:
        lines = out.get((pkg, ''), [])
        if (pkg, '') in failed:
            sys.stdout.write(''.join(lines))
        else:
            sys.stdout.write(''.join(l for l in lines if l.startswith(('ok', '?', 'FAIL', 'PASS'))) or f'ok\t{pkg}\n')


def durations(path, top=15):
    rows = []
    with open(path) as f:
        for line in f:
            try:
                e = json.loads(line)
            except ValueError:
                continue
            t = e.get('Test', '')
            if t and '/' not in t and e.get('Action') in ('pass', 'fail') and e.get('Elapsed') is not None:
                rows.append((e['Elapsed'], e['Package'], t))
    rows.sort(reverse=True)
    if rows:
        print(f'::group::slowest tests in {os.path.basename(path)} (total {sum(r[0] for r in rows):.0f}s)')
        for el, pkg, t in rows[:top]:
            print(f'{el:8.2f}s  {pkg} {t}')
        print('::endgroup::')


def pack_all(heavy, lists, n, times):
    """{(pkg, name): shard} across ALL heavy packages sharing one load array,
    so shard 0 doesn't receive the slowest test from every heavy package at
    once. Each package's unknown tests use that package's median."""
    items = []
    for p in heavy:
        names = lists[p]
        known = sorted(times[f'{p} {t}'] for t in names if f'{p} {t}' in times)
        default = known[len(known) // 2] if known else 1.0
        for t in names:
            items.append((times.get(f'{p} {t}', default), p, t))
    load = [0.0] * n
    out = {}
    for dur, p, t in sorted(items, key=lambda x: (-x[0], x[1], x[2])):
        k = min(range(n), key=lambda i: (load[i], i))
        out[(p, t)] = k
        load[k] += dur
    return out, load


def plan(pkgs, heavy, lists, times, shard, extra, bins=None, dirs=None):
    """(meta, jobs) of one shard ('K/N' or 'rest'): jobs is [(name, argv, cwd)],
    one test invocation per heavy package (a -run across packages would also
    run another shard's test of the same name), or one for the rest"""
    meta = {'packages': pkgs, 'heavy': heavy}
    jobs = []
    if shard == 'rest' or shard.startswith('rest '):
        meta['shard'] = shard
        rest = [p for p in pkgs if p not in heavy]
        if shard != 'rest':
            rest = rest_part(rest, shard.split()[1])
        meta['rest'] = rest
        jobs.append(('rest', ['go', 'test', '-json', '-count=1', *extra, *rest], None))
        return meta, jobs
    k, n = (int(x) for x in shard.split('/'))
    if not 1 <= k <= n:
        raise SystemExit(f'bad --shard {shard}')
    meta.update(shard=f'{k}/{n}', k=k, n=n, lists={}, assigned={})
    if times is not None:
        meta['times'] = times[0]
        at_all, total_load = pack_all(heavy, lists, n, times[1])
    for p in heavy:
        if p not in lists:
            raise SystemExit(f'no test list for {p}')
        if times is None:
            mine = [t for t in lists[p] if shard_of(p, t, n) == k - 1]
            est = ''
        else:
            mine = [t for t in lists[p] if at_all[(p, t)] == k - 1]
            est = f' (total shard {k}/{n} recorded {total_load[k - 1]:.0f}s of {sum(total_load):.0f}s)'
        meta['lists'][p] = lists[p]
        meta['assigned'][p] = mine
        print(f'{p}: {len(mine)} of {len(lists[p])} tests in shard {k}/{n}{est}')
        if mine:
            if bins and p in bins:
                tflags = ['-test.v=test2json', '-test.count=1']
                has_timeout = False
                for fl in extra:
                    if fl.startswith('-timeout='):
                        tflags.append('-test.timeout=' + fl.split('=', 1)[1])
                        has_timeout = True
                    else:
                        tflags.append(fl)
                if not has_timeout:
                    tflags.append('-test.timeout=10m')
                argv = ['go', 'tool', 'test2json', '-p', p, '-t', bins[p], *tflags, '-test.run', '^(' + '|'.join(mine) + ')$']
                jobs.append((p.rsplit('/', 1)[-1], argv, dirs[p]))
            else:
                jobs.append((p.rsplit('/', 1)[-1], ['go', 'test', '-json', '-count=1', *extra, '-run', '^(' + '|'.join(mine) + ')$', p], None))
    return meta, jobs


def setup(args, bindir=None):
    """go list ./..., the heavy packages, their test lists (and precompiled
    binaries when bindir is given and XF_ID is unset), and the recorded times"""
    heavy = [p for p in args.heavy.split(',') if p]
    pkgs, dirs = go_list_dirs()
    missing = [p for p in heavy if p not in pkgs]
    if missing:
        raise SystemExit(f'heavy packages not in go list ./...: {missing}')
    bins = None
    if bindir and not os.environ.get('XF_ID'):
        bins = compile_heavy(heavy, bindir)
    lists = {}
    ts = [threading.Thread(target=lambda p=p: lists.__setitem__(p, go_test_list(p, bins[p] if bins else None))) for p in heavy]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    times = None
    if args.times:
        with open(args.times) as f:
            times = (args.times, json.load(f))
    return pkgs, dirs, heavy, lists, times, bins


def start(out, jobs):
    """starts each job's test command, its -json output to out/NAME.jsonl"""
    procs = []
    for name, argv, cwd in jobs:
        path = os.path.join(out, f'{name}.jsonl')
        f = open(path, 'w')
        procs.append((name, path, f, subprocess.Popen(argv, cwd=cwd, stdout=f, stderr=subprocess.STDOUT)))
    return procs


def finish(procs, label=''):
    """waits for procs, then prints each one's packages and failures as
    plain go test would, and its slowest tests; returns the first non-zero
    exit"""
    rc = 0
    for name, path, f, p in procs:
        p.wait()
        f.close()
        rc = rc or p.returncode
    for name, path, f, p in procs:
        summarize(path)
        durations(path)
        if p.returncode:
            print(f'::error::go test ({label}{name}) exited {p.returncode}')
    return rc


def write_meta(out, meta):
    os.makedirs(out, exist_ok=True)
    with open(os.path.join(out, 'shard.json'), 'w') as f:
        json.dump(meta, f, indent=1)


def run(args):
    os.makedirs(args.out, exist_ok=True)
    if args.rest:
        heavy = [p for p in args.heavy.split(',') if p]
        pkgs = go_list()
        missing = [p for p in heavy if p not in pkgs]
        if missing:
            raise SystemExit(f'heavy packages not in go list ./...: {missing}')
        meta, jobs = plan(pkgs, heavy, {}, None, f'rest {args.part}' if args.part else 'rest', [])
    else:
        with tempfile.TemporaryDirectory(prefix='clack-shard-bins-') as bindir:
            pkgs, dirs, heavy, lists, times, bins = setup(args, bindir=bindir)
            m = args.split or 1
            if m > 1:
                k, n = (int(x) for x in args.shard.split('/'))
                if not 1 <= k <= n or m < 1:
                    raise SystemExit(f'bad --shard {args.shard} --split {m}')
                shares = []
                # Stride across the N*M packed shares so the heaviest shares (1..N)
                # spread one per runner instead of all M landing on shard 1/N.
                for i in range(m):
                    j = k + i * n
                    meta, jobs = plan(pkgs, heavy, lists, times, f'{j}/{n * m}', [], bins=bins, dirs=dirs)
                    d = os.path.join(args.out, str(j))
                    write_meta(d, meta)
                    shares.append((d, f'{j}/{n * m} ', jobs))
                if not bins:
                    rc = prebuild(heavy)
                    if rc:
                        return rc
                rc = 0
                running = [(d, label, start(d, jobs)) for d, label, jobs in shares]
                for d, label, procs in running:
                    rc = finish(procs, label) or rc
                return rc
            meta, jobs = plan(pkgs, heavy, lists, times, args.shard, [], bins=bins, dirs=dirs)
            write_meta(args.out, meta)
            return finish(start(args.out, jobs))
    write_meta(args.out, meta)
    # all at once, as `go test ./...` runs packages in parallel
    return finish(start(args.out, jobs))


def prebuild(heavy):
    """compiles the heavy packages' test binaries once and runs none of
    them (true stands in for each binary, overriding GOFLAGS' expect-fail
    -exec): concurrent go commands would each compile the same packages"""
    pre = subprocess.run(['go', 'test', '-count=1', '-exec=true', '-run', '^$', *heavy],
                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if pre.returncode:
        sys.stdout.write(pre.stdout)
        print(f'::error::building {", ".join(heavy)} failed ({pre.returncode})')
    return pre.returncode


def full(args):
    n = args.split
    if n < 1:
        raise SystemExit(f'bad --split {n}')
    os.makedirs(args.out, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='clack-shard-bins-') as bindir:
        pkgs, dirs, heavy, lists, times, bins = setup(args, bindir=bindir)
        extra = [f'-timeout={args.timeout}'] if args.timeout else []
        shares = []  # (dir, label, jobs)
        for k in range(1, n + 1):
            meta, jobs = plan(pkgs, heavy, lists, times, f'{k}/{n}', extra, bins=bins, dirs=dirs)
            d = os.path.join(args.out, str(k))
            write_meta(d, meta)
            shares.append((d, f'{k}/{n} ', jobs))
        meta, jobs = plan(pkgs, heavy, lists, times, 'rest', extra)
        d = os.path.join(args.out, 'rest')
        write_meta(d, meta)
        shares.append((d, '', jobs))
        if not bins:
            rc = prebuild(heavy)
            if rc:
                return rc
        rc = 0
        running = [(d, label, start(d, jobs)) for d, label, jobs in shares]
        for d, label, procs in running:
            rc = finish(procs, label) or rc
        print('::group::every test ran in one of the shares (test-shard.py check)')
        crc = check(argparse.Namespace(dirs=[d for d, _, _ in shares], baseline=None))
        print('::endgroup::')
        if crc:
            print('::error::the split dropped or repeated tests: see test-shard.py check above')
        return rc or crc


def events(path):
    with open(path) as f:
        for line in f:
            try:
                e = json.loads(line)
            except ValueError:
                continue
            if isinstance(e, dict):
                yield e


def cached(paths):
    """the packages whose result go test replayed from its cache (an "ok
    ... (cached)" line): their tests didn't run. -count=1 keeps every one
    running; this catches a run without it."""
    out = set()
    for path in paths:
        for e in events(path):
            if e.get('Action') == 'output' and not e.get('Test') and '(cached)' in e.get('Output', ''):
                out.add(e.get('Package', '?'))
    return out


def ran(paths):
    """{(pkg, top-level test): count} of tests that finished, and the set
    of packages that finished."""
    tests, done = {}, set()
    for path in paths:
        for e in events(path):
            if e.get('Action') not in ('pass', 'fail', 'skip'):
                continue
            t = e.get('Test', '')
            if not t:
                done.add(e['Package'])
            elif '/' not in t:
                key = (e['Package'], t)
                tests[key] = tests.get(key, 0) + 1
    return tests, done


def share_dirs(dirs):
    """each DIR with a shard.json, or the subdirectories of one without
    (a --split shard's shares)"""
    out = []
    for d in dirs:
        if os.path.exists(os.path.join(d, 'shard.json')):
            out.append(d)
            continue
        subs = sorted((os.path.join(d, x) for x in os.listdir(d) if os.path.exists(os.path.join(d, x, 'shard.json'))),
                      key=lambda x: (len(x), x))
        if not subs:
            raise SystemExit(f'{d}: no shard.json in it or its subdirectories')
        out.extend(subs)
    return out


def check(args):
    errs = []
    shards = []
    for d in share_dirs(args.dirs):
        with open(os.path.join(d, 'shard.json')) as f:
            meta = json.load(f)
        paths = [os.path.join(d, x) for x in sorted(os.listdir(d)) if x.endswith('.jsonl')]
        shards.append((d, meta, *ran(paths)))
        for p in sorted(cached(paths)):
            errs.append(f'{d}: {p} was replayed from the test cache, not run')
    if not shards:
        raise SystemExit('no shards')
    pkgs, heavy = shards[0][1]['packages'], shards[0][1]['heavy']
    rest = [s for s in shards if s[1]['shard'].startswith('rest')]
    split = [s for s in shards if not s[1]['shard'].startswith('rest')]
    for d, meta, _, _ in shards:
        if meta['packages'] != pkgs or meta['heavy'] != heavy:
            errs.append(f'{d}: a different package list from {shards[0][0]}')
    parts = sorted(s[1]['shard'] for s in rest)
    want_parts = ['rest'] if len(rest) == 1 else [f'rest {k}/{len(rest)}' for k in range(1, len(rest) + 1)]
    if parts != want_parts:
        errs.append(f'rest shards {parts}, want {want_parts or "1"}')
    ns = {s[1]['n'] for s in split}
    if len(ns) != 1:
        errs.append(f'shards disagree on N: {sorted(ns)}')
    else:
        n = ns.pop()
        ks = sorted(s[1]['k'] for s in split)
        if ks != list(range(1, n + 1)):
            errs.append(f'shards {ks} of {n}')
    owned = {}  # package -> shards that ran it
    total = {}
    for d, meta, tests, done in shards:
        for p in done:
            owned.setdefault(p, []).append(meta['shard'])
        for key, c in tests.items():
            total[key] = total.get(key, 0) + c
            if not meta['shard'].startswith('rest') and key[1] not in meta['assigned'].get(key[0], []):
                errs.append(f'{meta["shard"]} ran {key[0]} {key[1]}, which is not its share')
    for p in pkgs:
        want = [s[1]['shard'] for s in split if s[1]['assigned'].get(p)] if p in heavy else [s[1]['shard'] for s in rest if p in s[1]['rest']]
        if not want or sorted(owned.get(p, [])) != sorted(want):
            errs.append(f'{p} finished in shards {sorted(owned.get(p, []))}, want {sorted(want)}')
    for p in heavy:
        lists = {json.dumps(s[1]['lists'][p]) for s in split}
        if len(lists) != 1:
            errs.append(f'shards listed different tests for {p}')
            continue
        names = split[0][1]['lists'][p]
        union = set()
        for s in split:
            union.update(s[1]['assigned'][p])
        if union != set(names):
            errs.append(f'{p}: the shares miss {sorted(set(names) - union)[:20]}')
        for t in names:
            c = total.get((p, t), 0)
            if c != 1:
                errs.append(f'{p} {t}: ran {c} times, want once')
    print(f'{len(shards)} shards, {len(pkgs)} packages, {len(total)} top-level tests ran')
    if args.baseline:
        base, base_done = ran([args.baseline])
        new = set(total)
        old = set(base)
        for key in sorted(old - new):
            errs.append(f'in the baseline only: {key[0]} {key[1]}')
        for key in sorted(new - old):
            print(f'new (not in the baseline): {key[0]} {key[1]}')
        for p in sorted(base_done - set(owned)):
            errs.append(f'package in the baseline only: {p}')
        print(f'baseline: {len(old)} top-level tests, {len(base_done)} packages; split: {len(new)}, {len(owned)}')
    for e in errs:
        print(f'::error::{e}')
    return 1 if errs else 0


def times(args):
    """every top-level test's elapsed seconds, averaged over the DIRs"""
    heavy = [p for p in (args.heavy or '').split(',') if p]
    got = {}
    for d in share_dirs(args.dirs):
        paths = [os.path.join(d, x) for x in sorted(os.listdir(d)) if x.endswith('.jsonl')]
        for path in paths:
            for e in events(path):
                t = e.get('Test', '')
                if t and '/' not in t and e.get('Action') in ('pass', 'fail', 'skip') and e.get('Elapsed') is not None:
                    if not heavy or e['Package'] in heavy:
                        got.setdefault(f"{e['Package']} {t}", []).append(e['Elapsed'])
    out = {k: round(sum(v) / len(v), 2) for k, v in sorted(got.items())}
    json.dump(out, sys.stdout, indent=0, sort_keys=True)
    sys.stdout.write('\n')
    return 0


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest='cmd', required=True)
    r = sub.add_parser('run')
    r.add_argument('--heavy', required=True)
    g = r.add_mutually_exclusive_group(required=True)
    g.add_argument('--shard')
    g.add_argument('--rest', action='store_true')
    r.add_argument('--part', help='with --rest: K/N of its packages')
    r.add_argument('--split', type=int, help='run the shard as M shares of its own (shards (K-1)M+1..KM of NM)')
    r.add_argument('--times')
    r.add_argument('--out', required=True)
    fu = sub.add_parser('full')
    fu.add_argument('--heavy', required=True)
    fu.add_argument('--split', type=int, required=True)
    fu.add_argument('--times')
    fu.add_argument('--timeout', help="go test's -timeout for every process (e.g. 30m)")
    fu.add_argument('--out', required=True)
    c = sub.add_parser('check')
    c.add_argument('--baseline')
    c.add_argument('dirs', nargs='+')
    tm = sub.add_parser('times')
    tm.add_argument('--heavy', help='only these packages (comma-separated)')
    tm.add_argument('dirs', nargs='+')
    args = ap.parse_args()
    sys.exit({'run': run, 'full': full, 'check': check, 'times': times}[args.cmd](args))


if __name__ == '__main__':
    main()

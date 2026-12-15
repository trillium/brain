#!/usr/bin/env python3
"""brain-lookup-eval.py — baseline harness for Brain lookups.

Runs the fixed eval set in docs/brain/lookup-eval/cases.json against the live
stores, through each store's normal wrapper (`brain`, `glossary`, `task`, ...),
and records per case and per lookup path:

  wall_s      wall-clock seconds for the path (all its commands)
  calls       commands an agent would spend (tool calls)
  bytes_read  stdout bytes the agent would have to read
  rows        result rows returned by the last search-like command
  hit/rank    whether a target id is in the top N, and where (recall)
  correct     hit for normal cases; "returned nothing" for expect-none cases

Paths:
  search      <store> search --json --limit N <query>
  recall      <store> recall --json --top N <query>
  chain       what agents do today: search; if it misses, recall; then show the hit
  federated   brain search --federated <query>   (brain cases flagged "federated")
  show        <store> show --json <id>           (id lookups)

The whole set is run --runs times, interleaved (run 1 of every case, then run 2,
...), so drift in the shared Dolt server spreads across cases instead of
hiding in one. Read-only: only search/recall/show verbs. No lookup behavior
changes; nothing is written to any store.

  scripts/brain-lookup-eval.py --runs 5 --out docs/brain/lookup-eval/results/NAME
  scripts/brain-lookup-eval.py --validate        # check every target id exists
  scripts/brain-lookup-eval.py --runs 1 --only glossary-infinitary
"""
import argparse, datetime, json, os, platform, re, statistics, subprocess, sys, time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
CASES = os.path.join(ROOT, "docs", "brain", "lookup-eval", "cases.json")
TIMEOUT = 120
FED_ROW = re.compile(r"^\s*(?:\S\s+)?([a-z_]+-\S+)\s+P\d\b")


def run(argv):
    """Run one wrapper command; return (seconds, exit code, stdout)."""
    t = time.perf_counter()
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=TIMEOUT)
        return time.perf_counter() - t, p.returncode, p.stdout
    except subprocess.TimeoutExpired:
        return time.perf_counter() - t, 124, ""


def ids_of(kind, out):
    if kind == "federated":
        return [m.group(1) for l in out.splitlines() if (m := FED_ROW.match(l))]
    try:
        d = json.loads(out)
    except ValueError:
        return []
    rows = d.get("hits", []) if isinstance(d, dict) else d
    return [r["id"] for r in rows if isinstance(r, dict) and "id" in r]


def lookup(case, kind, top):
    s, q = case["store"], case["query"]
    if kind == "search":
        return [s, "search", "--json", "--limit", str(top), q]
    if kind == "recall":
        return [s, "recall", "--json", "--top", str(top), q]
    if kind == "federated":
        return ["brain", "search", "--federated", q]
    raise ValueError(kind)


def score(case, ids, top):
    ids = ids[:top]
    targets = case["targets"]
    rank = next((i + 1 for i, x in enumerate(ids) if x in targets), None)
    none = "expect-none" in case.get("tags", [])
    return dict(rows=len(ids), hit=(rank is not None) if not none else None, rank=rank,
                correct=(len(ids) == 0) if none else (rank is not None))


def measure(case, path, top):
    calls, secs, nbytes, last = 0, 0.0, 0, None

    def step(argv, kind=None):
        nonlocal calls, secs, nbytes
        dt, rc, out = run(argv)
        calls += 1; secs += dt; nbytes += len(out.encode())
        return rc, out, (ids_of(kind, out) if kind else None)

    if path in ("search", "recall", "federated"):
        rc, out, ids = step(lookup(case, path, top), path)
        last = score(case, ids, top); last["rc"] = rc; hit_id = ids[0] if ids else None
    elif path == "chain":
        rc, out, ids = step(lookup(case, "search", top), "search")
        last = score(case, ids, top); steps = ["search"]
        if not last["correct"] and "expect-none" not in case.get("tags", []):
            rc, out, ids = step(lookup(case, "recall", top), "recall")
            last = score(case, ids, top); steps.append("recall")
        hit_id = next((x for x in ids[:top] if x in case["targets"]), None) if last["correct"] else None
        if hit_id:
            step([case["store"], "show", "--json", hit_id]); steps.append("show")
        last["rc"] = rc; last["steps"] = steps
    elif path == "show":
        rc, out, _ = step([case["store"], "show", "--json", case["query"]])
        last = dict(rows=1 if rc == 0 else 0, hit=rc == 0, rank=1 if rc == 0 else None, correct=rc == 0, rc=rc)
    else:
        raise ValueError(path)
    return dict(case=case["id"], store=case["store"], path=path, wall_s=round(secs, 3),
                calls=calls, bytes_read=nbytes, **last)


def paths_for(case):
    if "paths" in case:
        return case["paths"]
    p = ["search", "recall", "chain"]
    if case.get("federated"):
        p.append("federated")
    return p


PREFIX_STORE = {"agent": "robots", "project": "projects", "decision": "decisions", "idea": "ideas"}


def store_of(bead_id):
    pre = bead_id.split("-")[0]
    return PREFIX_STORE.get(pre, pre)


def validate(cases):
    bad = 0
    for c in cases:
        for t in c["targets"]:
            _, rc, _ = run([store_of(t), "show", "--json", t])
            if rc != 0:
                print(f"MISSING target {t} (case {c['id']})"); bad += 1
    print("validate: %d missing" % bad)
    return bad


def summarize(rows):
    out = {}
    for r in rows:
        out.setdefault((r["case"], r["path"]), []).append(r)
    cases = []
    for (cid, path), rs in sorted(out.items()):
        w = [r["wall_s"] for r in rs]
        cases.append(dict(case=cid, path=path, runs=len(rs),
            wall_median_s=round(statistics.median(w), 3), wall_min_s=min(w), wall_max_s=max(w),
            wall_stdev_s=round(statistics.pstdev(w), 3), calls=rs[0]["calls"],
            calls_varies=len({r["calls"] for r in rs}) > 1,
            bytes_read_median=int(statistics.median(r["bytes_read"] for r in rs)),
            rows=rs[0]["rows"], rank=rs[0]["rank"],
            correct_runs=sum(1 for r in rs if r["correct"]), correct=all(r["correct"] for r in rs)))
    paths = {}
    for c in cases:
        paths.setdefault(c["path"], []).append(c)
    totals = {}
    for p, cs in paths.items():
        totals[p] = dict(cases=len(cs), correct=sum(c["correct"] for c in cs),
            wall_median_of_medians_s=round(statistics.median(c["wall_median_s"] for c in cs), 3),
            wall_p90_s=round(sorted(c["wall_median_s"] for c in cs)[int(0.9 * (len(cs) - 1))], 3),
            wall_max_median_s=max(c["wall_median_s"] for c in cs),
            mean_run_to_run_stdev_s=round(statistics.mean(c["wall_stdev_s"] for c in cs), 3),
            calls_mean=round(statistics.mean(c["calls"] for c in cs), 2),
            bytes_read_median=int(statistics.median(c["bytes_read_median"] for c in cs)))
    return cases, totals


def markdown(meta, cases, totals):
    L = ["# Brain lookup baseline", "",
         f"Captured {meta['captured']} on {meta['host']}, {meta['runs']} interleaved runs per case, top {meta['top']}.",
         f"Binary: `{meta['bd_version']}`. Cases: {meta['case_count']} ({meta['cases_sha']}).", "",
         "## Per path", "",
         "| path | cases | correct | median s | p90 s | slowest median s | mean run-to-run stdev s | calls | bytes read (median) |",
         "|---|---|---|---|---|---|---|---|---|"]
    for p, t in sorted(totals.items()):
        L.append(f"| {p} | {t['cases']} | {t['correct']}/{t['cases']} | {t['wall_median_of_medians_s']} | {t['wall_p90_s']} | "
                 f"{t['wall_max_median_s']} | {t['mean_run_to_run_stdev_s']} | {t['calls_mean']} | {t['bytes_read_median']} |")
    L += ["", "## Slowest 15 (case, path)", "", "| case | path | median s | min–max s | calls | bytes | correct |", "|---|---|---|---|---|---|---|"]
    for c in sorted(cases, key=lambda c: -c["wall_median_s"])[:15]:
        L.append(f"| {c['case']} | {c['path']} | {c['wall_median_s']} | {c['wall_min_s']}–{c['wall_max_s']} | {c['calls']} | {c['bytes_read_median']} | {c['correct_runs']}/{c['runs']} |")
    L += ["", "## Misses (a lookup that did not return the right answer)", "", "| case | path | rows | note |", "|---|---|---|---|"]
    for c in cases:
        if not c["correct"]:
            L.append(f"| {c['case']} | {c['path']} | {c['rows']} | correct in {c['correct_runs']}/{c['runs']} runs |")
    L += ["", "## All cases", "", "| case | path | median s | min–max s | calls | bytes | rank | correct |", "|---|---|---|---|---|---|---|---|"]
    for c in cases:
        L.append(f"| {c['case']} | {c['path']} | {c['wall_median_s']} | {c['wall_min_s']}–{c['wall_max_s']} | {c['calls']} | {c['bytes_read_median']} | {c['rank'] or '-'} | {c['correct_runs']}/{c['runs']} |")
    return "\n".join(L) + "\n"


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--runs", type=int, default=5)
    ap.add_argument("--out", help="write OUT.raw.json, OUT.summary.json, OUT.md")
    ap.add_argument("--only", help="comma-separated case ids")
    ap.add_argument("--validate", action="store_true")
    a = ap.parse_args()
    doc = json.load(open(CASES))
    cases, top = doc["cases"], doc["top"]
    if a.only:
        keep = set(a.only.split(",")); cases = [c for c in cases if c["id"] in keep]
    if a.validate:
        sys.exit(1 if validate(cases) else 0)
    rows = []
    for n in range(1, a.runs + 1):
        for c in cases:
            for p in paths_for(c):
                r = measure(c, p, top); r["run"] = n; rows.append(r)
        print(f"run {n}/{a.runs} done", file=sys.stderr, flush=True)
    summ, totals = summarize(rows)
    ver = run(["brain", "version"])[2].strip().splitlines()[:1]
    sha = subprocess.run(["git", "-C", ROOT, "hash-object", CASES], capture_output=True, text=True).stdout.strip()[:12]
    meta = dict(captured=datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%MZ"),
                host=platform.node().split(".")[0], runs=a.runs, top=top, case_count=len(cases),
                cases_sha="cases.json blob " + sha, bd_version=(ver[0] if ver else "unknown"))
    if a.out:
        json.dump(dict(meta=meta, rows=rows), open(a.out + ".raw.json", "w"), indent=0)
        json.dump(dict(meta=meta, totals=totals, cases=summ), open(a.out + ".summary.json", "w"), indent=1)
        open(a.out + ".md", "w").write(markdown(meta, summ, totals))
    else:
        print(markdown(meta, summ, totals))


if __name__ == "__main__":
    main()

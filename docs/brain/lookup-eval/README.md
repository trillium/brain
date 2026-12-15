# Brain lookup eval

A fixed set of real lookups with known right answers, a harness that runs it
against today's Brain, and the baseline numbers. It exists so lookup changes
can be judged by data, and so an auto-research loop can optimize lookup speed
without getting "faster" by finding less (runbooks-3fv, Brain candidate).

Benchmarks and data only. Nothing here changes lookup behavior, and the
harness is read-only (search, recall and show verbs).

## Run it

```bash
scripts/brain-lookup-eval.py --validate                 # every target id still exists
scripts/brain-lookup-eval.py --runs 5 --out docs/brain/lookup-eval/results/NAME
scripts/brain-lookup-eval.py --runs 1 --only glossary-infinitary   # one case
```

Needs `python3` and the store wrappers (`brain`, `glossary`, `task`,
`projects`, `robots`, `runbooks`, `ideas`) on `PATH`. Each run interleaves the
whole set (run 1 of every case, then run 2, …) so server drift spreads across
cases. `--out NAME` writes `NAME.raw.json` (every sample), `NAME.summary.json`
and `NAME.md`.

## Lookup paths measured

These are the ways an agent finds something in Brain today:

| path | command | what it is |
|---|---|---|
| `search` | `<store> search --json --limit 5 Q` | substring filter over title, description and comments; the default verb |
| `recall` | `<store> recall --json --top 5 Q` | BM25 ranking over the whole bead incl. every comment (`cmd/bd/brain_recall.go`) |
| `chain` | search, then recall if it missed, then `show` the hit | the loop agents run by hand today; counts tool calls |
| `federated` | `brain search --federated Q` | one search across every registered store (`cmd/bd/brain_search_federated.go`); brain cases only |
| `show` | `<store> show --json ID` | direct id lookup |

Not measured here: `isa-by-slug`, `query`, `list` filters and
`~/.config/brain/sources.d` search sources. They are not lookups by question.

## Metrics, per case and path

- **time**: wall seconds for the path, median / min / max over the runs.
- **tool calls**: commands the path spends (`chain` = 1 to 3).
- **bytes read**: stdout bytes an agent has to read; the stand-in for reads.
- **recall**: a target id in the top 5 (`rank` says where). For `expect-none`
  cases the right answer is an empty result, and any row is a false hit.

Run-to-run noise is the per-case min–max and stdev over the runs. Treat a
difference smaller than that as noise.

## The cases (`cases.json`)

55 cases, each `{id, store, query, targets, origin, tags}`; a lookup is
correct when any target is in the top 5.

- **20 `brain-recall-NN`**: the existing `docs/brain/recall-eval.json` set
  (queries against real brain beads, where the answer sits in a title, body
  or comment).
- **14 glossary term lookups** and **6 failed or empty ones**: queries agents
  ran against the glossary in real sessions, mined from past transcripts
  (`past_uses` is how often the same query was run). Failed ones are tagged:
  `failed-empty` + `expect-none` (the glossary has no such entry, so nothing
  is the right answer) and `failed-search` / `misranked` (`fm_quota` finds its
  entry only through recall).
- **11 other-store lookups** (task, projects, brain, robots, runbooks,
  ideas) from the same transcripts, with the right bead checked by hand.
- **4 `show-*`** direct id lookups.

Targets were checked against the store on 2026-12-15 (`--validate`). If a
bead is later closed or renamed the id still resolves; if it is deleted,
`--validate` names it.

## Baselines (`results/`)

`results/baseline-2026-12-15.md` is the human summary; the `.summary.json`
and `.raw.json` beside it carry the same data. Re-run with the same command
after a lookup change and compare per-case medians against the min–max band.

## What the first baseline showed (2026-12-15, macbook, 5 runs)

- `chain` (what agents do today) is the slowest path: median 1.8 s, p90 3.2 s,
  slowest 4.4 s (`brain-recall-16`, 3 calls, 62 KB read). It is slow because
  `search` misses or buries the answer, so agents pay for a second lookup.
- `search` is fastest on short terms (0.7 s median) but missed 4 of 51
  (`brain-recall-11/16/18`, glossary `fm_quota`) and reads the most: median
  9.4 KB, up to 179 KB for one query. Brain-store searches run 2–3 s.
- `recall` finds 50/51 in 0.86 s median and reads 1.7 KB, but it returned
  something for the empty-answer case `lease-axi` (a near-miss `AXI` entry).
- `federated` got 0/6: it lists by priority with no relevance rank, so the
  right bead is not in the first 5 rows.
- Noise: two full 5-run passes differed by ~10% in the median chain time
  (2.04 s, then 1.80 s) on the same machine; per-case run-to-run stdev is
  0.04–0.14 s on average. Treat gains below ~15% as noise.

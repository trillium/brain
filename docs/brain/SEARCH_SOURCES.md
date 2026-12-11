# Search sources: more places for `brain search` to look

A search source is a small program you declare on a machine. Every
`brain search` runs it alongside the store query and prints what it finds as one
more section. Brain knows nothing about what a source reads: a source can look
up tickets, notes or a wiki, anywhere brain's stores do not reach.

Sources are modelled on [hooks](HOOKS.md): one file per source, no daemon, no
registry, the same refusal of unknown keys, the same `/bin/sh -c` contract.

## Declaring a source

One file per source, per machine:

```
~/.config/brain/sources.d/<name>.toml
```

`BRAIN_SOURCES_DIR` replaces that directory (tests use it). The file name is the
source's name and what its section is called.

```toml
# ~/.config/brain/sources.d/wiki.toml
about   = "the team wiki"          # optional; shown by brain source list
run     = '''
req=$(cat)                         # one JSON document on stdin
query=$(printf '%s' "$req" | jq -r .query)
my-wiki-cli search --json "$query"
'''
timeout = "5s"                     # default 5s
limit   = 10                       # default 10; 1..100
```

| key       | meaning                                                              |
|-----------|----------------------------------------------------------------------|
| `run`     | required. Executed with `/bin/sh -c`, request on stdin.              |
| `timeout` | the source is killed after this long. Default `5s`.                  |
| `limit`   | most rows brain keeps from it, and the `limit` it is told. Default 10. |
| `about`   | free text for `brain source list`.                                   |

An unknown key (`limt`), a bad `timeout`, a `limit` outside 1..100, a missing
`run`, a file that is not `.toml` or a directory inside `sources.d` is refused
by name. A refused file is reported on every search, as a failed source named
after the file, and never stops the other sources or the store results.

There is no flag to turn sources on and none to turn them off. A source runs on
every search while its file exists; delete the file to turn it off. With no
`sources.d`, brain searches exactly as it did before.

## What a source is told, and what it answers

Stdin is one JSON document:

```json
{"query": "dolt migration", "limit": 10, "store": "task", "command": "search"}
```

`store` is the store the search runs from; `command` is `search`, or
`search --federated` for a federated search. The source's environment has every `BEADS_*`, `BD_*`,
`BRAIN_*`, `DOLT_*` and `MYSQL_*` variable removed and it runs in an empty
temporary directory, like a hook. A source cannot write to a store.

Stdout is one JSON array of rows:

```json
[
  {"id": "ina-12", "title": "Fix connector search", "status": "in_progress",
   "type": "task", "priority": 1, "url": "https://example.test/ina-12"}
]
```

`id`, `title` and `status` are required; `type`, `priority` (0..4) and `url` are
optional. Unknown row keys are ignored. `status` uses the same icons as store
rows (`open`, `in_progress`, `blocked`, `closed`, `deferred`, `pinned`; anything
else gets the custom-status icon). Brain keeps at most `limit` rows.

## What you see

Each source prints as `=== <name> ===` after the store results, in the row
format of `--federated`:

```
=== brain ===
○ brain-4f2  P1  dolt migration notes

=== wiki ===
◐ wiki-12  P1  Dolt migration runbook
○ wiki-40  Dolt tuning
```

A source with no matches prints nothing, like a store with no matches.

| search                       | what sources add                                              |
|------------------------------|---------------------------------------------------------------|
| `brain search words`         | a text section per source after the store results             |
| `brain search --federated`   | the same, after the store sections                            |
| `brain search --json`        | nothing: stays the store's own array so existing readers work; sources are not run |
| `brain search --federated --json` | one more object per source in the array: `{"store": "<name>", "source": true, "issues": [...], "error": "..."}` (`error` only on failure). Rows use the store rows' `id`, `title`, `status`, `issue_type`, `priority`, plus `url`. |

## When a source fails

A failure is loud and never blocks. A source that exits non-zero, runs past its
timeout, cannot start, prints bad JSON or fails a row's rules gets:

- one line in its own section: `source failed: exited 4: upstream offline`;
- one line on stderr: `brain: search source "wiki": exited 4: upstream offline`;
- no effect on anything else: the store results still print and the search exits 0.

A search started from inside a source or a hook does not run sources: brain
skips them when `BD_INSIDE_HOOK` is set (every source and hook environment
carries it), so a source that itself runs `brain search` cannot start itself
again. Your own searches are unchanged.

Timeouts and output are bounded: a timeout kills the source and every program it
started, a source cannot hold a search longer than its
`timeout`, and brain reads at most 4 MiB from it. Sources run at the same time as
each other and as the store query, so the search takes about as long as the
slowest one, not the sum.

## Checking your work

```
brain source list                 # every source, and every file that cannot be loaded
brain source test wiki "dolt"     # run one source once and print its section
```

`brain source test` exits non-zero when the source fails or does not exist.
Neither command opens a store.

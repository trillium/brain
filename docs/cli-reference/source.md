---
title: "bd source"
description: "Search sources declared in sources.d"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc source`.

Search sources are programs declared in ~/.config/brain/sources.d/&lt;name&gt;.toml
(or $BRAIN_SOURCES_DIR). Every brain search runs every declared source
alongside the store query and prints each as an === &lt;name&gt; === section.

See docs/brain/SEARCH_SOURCES.md.

```
bd source [command]
```

## bd source list

List declared search sources and files that cannot be loaded

```
bd source list [flags]
```

## bd source test

Run one search source against some words and show what it answers

```
bd source test <name> <words...> [flags]
```

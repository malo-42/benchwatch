# Compiler decisions

Two common causes of a slowdown are invisible in a diff: a variable that now **escapes to the heap**, and a function that is **no longer inlined**. The compiler knows both. `internal/explain` asks it to write them down, and `bw compiler` shows which ones changed between two versions.

## The compiler log

```sh
go build -o /dev/null -gcflags=-json=0,<new directory> ./...
```

writes one subdirectory per package (named after its encoded import path, like `example.com%2Fpanier`) and one `<source file>.json` file per source file, in the [JSON Lines](https://jsonlines.org) format: a header, then one diagnostic per line.

```json
{"version":0,"package":"example.com/panier","file":"/tmp/bw-…/base/panier.go", …}
{"range":{"start":{"line":11,"character":18}, …},"code":"escape","message":"l.Qte escapes to heap", …}
```

Only four codes are kept:

| Compiler code | Kind | Example message |
| --- | --- | --- |
| `escape` | `escape` | `&Point{...} escapes to heap` (empty messages are ignored) |
| `leak` | `leak` | `parameter p leaks to {heap} with derefs=0` |
| `canInlineFunction` | `inline` | `cost: 7` (only the cost is kept) |
| `cannotInlineFunction` | `noinline` | `function too complex: cost 92 exceeds budget 80` |

The log directory must be new for every build: the directory is part of the build flags, so a reused path hits the `go build` cache, nothing is recompiled, and no log is written.

## Matching decisions across versions

Line numbers move with every edit, so each decision is attached to the **function** that contains it, found by parsing the source file with `go/parser`. Methods are named `Type.Method`, without pointer or type parameters. Closures belong to their enclosing function.

Two decisions are the same when they have the same kind, file (relative to the module) and function, plus the same message for `escape` and `leak`. Lines and inlining costs are ignored. The comparison works on multisets (`explain.DiffBy`, a generic function): if a key appears twice in base and three times in head, one decision was added.

## Example

A validation with `panic(fmt.Sprintf(…))` added to `Total`:

```console
$ bw compiler
bw: base HEAD (6c850d1), head . (working tree)
-  panier.go:7   Total  inline    cost 20
+  panier.go:9   Total  noinline  function too complex: cost 92 exceeds budget 80
+  panier.go:13  Total  escape    l.Qte escapes to heap

3 decision(s) changed
```

Not every change matters: here `l.Qte` only escapes when the function panics, while losing inlining costs time on every call. Ranking the changes by their impact is the job of the explanation engine.

## Limits

- Only the packages of the module are analysed, not their dependencies or the standard library: an allocation inside `strings.SplitN` is invisible here. Profiles cover that case.
- Inlining costs change between Go versions; compare two versions built with the same toolchain.

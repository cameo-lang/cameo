# Memory after boot

[ruby-mem-benchmark](https://github.com/peterzhu2118/ruby-mem-benchmark)
measures the memory a Ruby process holds after it boots a Rails-like app:
42 gems, 90 models, 70 controllers, 511 routes and 331 locale files. This
directory runs the same app on cameo.

## Results

On 2026-12-22, five runs of each, taking turns, on four vCPUs of an Intel
Xeon at 2.80 GHz: cameo 8c80739 built with Go 1.27.5, and the benchmark at
5a53986. Medians ± standard deviation.

| | RSS after boot (MB) | Peak RSS (MB) | Empty interpreter (MB) | Boot (s) |
|---|---:|---:|---:|---:|
| CRuby 3.3.6 | 94.0 ± 0.0 | 94.0 ± 0.0 | 16.9 ± 0.0 | 3.1 |
| cameo | 410.0 ± 22.8 | 619.5 ± 69.3 | 17.1 ± 0.2 | 8.3 |

cameo holds 4.4 times CRuby's memory after boot. 296 MB of it is the live
Go heap, of which, by a heap profile:

| Part of the live heap | MB |
|---|---:|
| the IR the script compiles to (`ir.Compile`) | 178 |
| the syntax tree it was compiled from (`syntax.Parse`), which a Program keeps | 51 |
| the classes, methods, constants and data of the booted app, and the rest | 59 |
| the script's source, which a Program keeps | 8 |

The other 114 MB of the RSS are not live objects: the empty interpreter's 17 MB,
and memory Go's runtime keeps for itself or has not returned to the system.

## Rerunning

```sh
ruby benchmarks/memory/run.rb        # 10 runs of each; run.rb 5 for five
```

It needs Linux, Go and Ruby 3.3 or later, and measures that Ruby next to
cameo. [run.rb](run.rb) clones the benchmark into `bin/memory/`, since that
repository names no licence to copy it under, and leaves the translated app
there as `app.cameo`. For the heap profile:

```sh
bin/memory/memory -heap heap.pb bin/memory/app.cameo bin/memory/ruby-mem-benchmark/bench/generated
go tool pprof -sample_index=inuse_space -top bin/memory/memory heap.pb
```

## The translation

cameo refuses 2148 of the app's 2210 Ruby files as they are, for their
accessors, instance variables and `define_method`.
[translate.rb](translate.rb) rewrites the app, by its syntax tree, into one
script of 258,000 lines, and [minirails.cameo](minirails.cameo) is the part
of its framework that boot runs. What a construct becomes:

| Ruby | cameo |
|---|---|
| `@x`, `attr_accessor :x` | a field, `string :x`, named `x_value` where a method has the name |
| `@x = v` outside `initialize` | `with(x: v)` |
| `class_attribute`, and the state a class's body builds | `attribute` |
| `define_method`, `delegate`, `mattr_accessor`, and the methods the framework evaluates from strings (attributes, associations, enums, scopes, URL helpers) | a `def` each |
| `extend Minirails::Concern` with `included do` and `ClassMethods` | `include`, `extend`, and the block's declarations in the including class |
| `class << self` | `def self.x` |
| an assignment in a block to a variable around it | a new variable |
| the schema, the routes and the initializers, which change an object | expressions that return the tables, the routes and the settings |

A boot of either prints the same counts of routes, initializers, app
constants, tables, locale files, translations and middlewares, and `run.rb`
fails when they differ.

What is not the same:

- cameo has no setters, so the 6265 methods `x=` of the original's 42552
  are missing.
- The fields of a class are typed, and boot makes no instance of most, so
  every one is a `string`.
- The original's code to serve requests is left out of the framework. Boot
  does not run it.
- CRuby reads 2210 Ruby files and evaluates the three locale files among
  them; cameo reads one script that holds them all. Both read the 328 YAML
  files while they boot.
- The bodies of the app's methods are made up, and no boot calls them. They
  measure what code costs in memory, not what it does.

# Task: run ruby-mem-benchmark on cameo

**Started:** 2026-12-22 16:38:00
**Ended:** 2026-12-22 17:10:00
**Strategy:** Feature
**Status:** Completed
**Complexity:** Simple
**Used Models:** Opus

## Objective
Boot the Rails-like app of github.com/peterzhu2118/ruby-mem-benchmark on
cameo and measure the memory it holds, next to CRuby.

## Progress
- [x] Check the unmodified app: cameo refuses nearly all of its files
- [x] Translate the app by its syntax tree (translate.rb, minirails.cameo)
- [x] Compare what both boots load: translations, routes, tables, models
- [x] Measure, and profile the live heap

## Obstacles
- **Issue:** The app is built on mutation and metaprogramming.
  **Resolution:** Class attributes hold what a class's body builds; methods
  the framework generates when it runs are written out by the translator.
- **Issue:** cameo reads every call `x.name!` of a method the script does
  not define as a mutator of Ruby's core, and refuses it.
  **Resolution:** The translator drops the `!` of those calls.
- **Issue:** cameo has no `String#delete`.
  **Resolution:** `tr` with an empty replacement. Not fixed here.

## Outcome
cameo boots the app with CRuby's counts and holds 410 MB, CRuby 3.3.6 94 MB.
The IR is 178 MB of cameo's live heap, and the syntax tree, which nothing
reads after the IR is compiled on this path, 51 MB.

The translations, tables, routes, model declarations and settings that both
boots load were compared as text once, and are the same but for the `\/`
that cameo writes in some patterns where Ruby writes `/`.

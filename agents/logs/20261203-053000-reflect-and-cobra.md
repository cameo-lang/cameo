# Task: Cameo::Reflect and require "cobra"

**Started:** 2026-12-03 05:00:00
**Ended:** 2026-12-03 06:00:00
**Strategy:** Feature (TDD)
**Status:** Completed
**Complexity:** Complex
**Used Models:** Sonnet
**Token usage (Estimated):** 400k input, 60k output

## Objective
A command line written as a class whose `cmd_` methods are the commands,
built into cameo: method reflection, and a cobra library.

## Progress
- [x] `Cameo::Reflect.on_method`
- [x] `require "cobra"`, moved from ark's cameo-cobra, with `Cobra::CLI`

## Obstacles
- **Issue:** an instance of a built-in class, a `MethodSpec` as a `Pathname`,
  is nil after a pause and resume.
  **Resolution:** fixed with `object.WireHook`, which the envelope reads.
  It also carries these values through `async` and `Marshal` (part of
  #295). A loaded message is checked: a forged one panicked at first.
- **Issue:** cameo has no `Data` and no untyped field.
  **Resolution:** `Cobra::Parsed` keeps one map per kind of flag.
- **Issue:** `f(1, **{})` passes a `{}` to a method without keywords.
  **Resolution:** fixed: an empty `**` passes nothing, as in Ruby.

## Outcome
Both delivered with tests.

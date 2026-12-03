# Agent guidance

How to work in cameo: picking a strategy, shaping an interface, logging what
you did, and finishing on a pull request.

| File | Covers |
|---|---|
| this file | how an agent works |
| [WRITING.md](WRITING.md) | how an agent writes: prose, comments, commits, pull requests |
| [golang.md](golang.md) | the Go rules: layout, conventions, tests |
| [teamwork.md](teamwork.md) | working with the human: what to decide, what to ask, how to report |
| [strategy-guide.md](strategy-guide.md) | the workflow for a bug fix, a feature, a refactoring, a performance task |
| [interface-design.md](interface-design.md) | how to shape a public API, a command or a flag |
| [stacks.md](stacks.md) | how we work with pull request stacks: their shape, CI on the top alone, a failing run, reordering |

## Before you start

**Pick a strategy.** Before starting a task, say which strategy from
[strategy-guide.md](strategy-guide.md) applies and why — Bug Fix, Feature
(TDD), Refactoring or Performance — and follow its workflow. For a mixed task,
split it and apply each strategy to its part. If it is unclear which applies,
ask.

**Design interfaces for the caller.** Whenever you add to or reshape cameo's
public surface — the `cameo` Go package, a command, a flag, a language
construct — follow [interface-design.md](interface-design.md): lean interfaces
named in the caller's terms, deep modules behind them.

## While you work

**Scripts are Ruby.** A build helper, a test runner or a one-off migration is
written in Ruby, using the standard library alone (`yaml`, `open3`,
`fileutils`, `optparse` cover most needs), so it runs on any machine with a
Ruby and no Gemfile. Reach for a gem only when the standard library cannot do
the job, and say why in the script.

**Secrets never go into the repository** — not in code, a Makefile, a
workflow `env:` block or a config file. A workflow reads a credential from a
GitHub Actions secret.

**Design documents.** When you carry out a plan that was built in plan mode,
summarise it in `doc/design/<name>.md` as part of the change: the context,
the decisions and their reasons, the final shape of the code. Not for ad-hoc
tasks.

**Keep the documentation current.** A change that a user of cameo can see
is not finished until the documents say so, in the same pull request:

| What changed | Update |
|---|---|
| what a script may write: a construct, a builtin, a library, an error message a script sees | the topics of [src/agentdocs/topics](../src/agentdocs/topics), the guide for models that write cameo (`cameo agent-docs`); `doc/cameo-vs-ruby.md`; the site's `ruby.html` and `examples.html` |
| a refusal of the checker, or what cameo leaves out on purpose | the page of its code under `doc/gh_pages/compatibility/`, whose samples a test runs, and then `go run ./src/cmd/cameodocs-pages doc/gh_pages/compatibility src/cameodocs/codes`, which writes the page as the Markdown that `cameodocs.Code` returns (a test fails until it is current); a new refusal takes a code with `c.refuse` in `src/syntax/convert.go`, one of `syntax.Codes`; one met when the script runs ends its message with `codes.Link`, or is a constant or method in `src/eval/codes.go`; a new code takes a page and an entry in `specs/compatibility.rb`'s `REASONS` |
| the `cameo` Go package, a command or a flag | the site's `go.html`, `native.html`, `pause.html` or `io.html`, and the README's commands |
| what is measured: speed, the benchmark cases that work, ruby/spec, the libraries | the numbers in the README, the site's `numbers.html`, `doc/cameo-vs-ruby.md` and `doc/coverage.md`, from a run you made; for ruby/spec, `make spec-status` rewrites `specs/status.tsv`, `COMPATIBILITY.md` and the site's `compatibility.html`, as [weekly.md](weekly.md) runs it once a week |
| an example under `examples/` that the site shows | nothing by hand: a test holds the site's block to the file, so rerun it and fix what it names |

The agent docs matter most: a model reads them (`cameo agent-docs
[topic]`, or `cameodocs.Text` in a program that embeds cameo) instead of
the rest, and writes what they say. When a rule of the language changes,
change the table of the topic `rules` and the snippets of the topics,
and run every snippet again; a new topic takes an entry in
`src/agentdocs/agentdocs.go` and a row in [agents.md](../agents.md). The site is
[doc/gh_pages](../doc/gh_pages); `go test ./tests` runs its samples, so a
sample that no longer prints what the page shows fails there.

## Writing it down

How to write — prose, comments, commit messages, pull request descriptions — is
in [WRITING.md](WRITING.md). Read it before you write anything a human will
read. Above all: **no person names in pull request titles and descriptions.** It
is not important who asked for a change, but why someone asked for it.

### Work logs

Keep a log in [agents/logs/](logs/) for each significant task, from
[logs-template.md](logs-template.md), named `YYYYMMDD-HHMMSS-short-description.md`.
Create it when you start, update it as steps finish, record every obstacle
(also those you resolved quickly), and set the outcome and the "Ended" time
when you commit.

Complexity grades the session, not the change: *Simple* when the task needed
no critical feedback from the human, *Medium* when a planning stage needed
important feedback and later feedback was cosmetic, *Complex* when the plan
was not enough and the human had to step in repeatedly.

## Finishing

### Branch, rebase, and stage

**Branch from a fresh remote:** `git fetch origin` and branch from
`origin/main`. A stale base puts other people's work into your diff.

**Rebase onto main; never merge main in.** Fetch and rebase before you touch a
branch you are picking back up. Force-push a rebased branch you own with
`--force-with-lease`.

**Stage explicit paths, not `git add -A`.** Build output and generated files
end up committed otherwise, above all after switching branches. Read
`git diff --cached --stat` before you commit and check it matches the change
you made. Format the files you edited, not every file in a directory.

**A pull request is one commit.** A review fix amends it, and the branches
above are rebased onto the amended commit ([stacks.md](stacks.md)).

### Work goes out as a stack

Split a task that is not one concern into small pull requests that each leave
`main` green, and put each new one on top of the last, whether they depend on
each other or not. [stacks.md](stacks.md) has the rules: what a pull request
of a stack is, why CI runs on the top alone and how the commits below it
skip their runs, what to do when the top's run fails, and how to put a stack
back in order.

A pull request does not wait for its run to finish, or to start, before it
is merged. What it needs before it is pushed is local evidence: unit tests
cover the change, and `make check` passed.

### Every task ends on a pull request

Always, without being asked: a pushed branch is not a deliverable. Open it to
the template in [WRITING.md](WRITING.md) (GitHub pre-fills it from
`.github/pull_request_template.md`), then **follow CI to a conclusion** on the
top of the stack: read a failure, fix it in the pull request that brought it
in, push again. Handing back a red pull request is handing back the task. An
empty list of checks means the run has not started, not that it passed.

### Verify before you claim

Run `make check` — lint, the Go tests and the integration tests — before
reporting a task complete, and say what you ran and what you did not. If a
test fails, say so with its output.

**A green run is only evidence if it could have been red.**

- Build the filesystem a test depends on in `t.TempDir()`, never the
  repository you are standing in.
- Assert that a test compared something: a suite that found no cases passes
  too.
- Never hide stderr in a command you use as evidence.
- Verify the committed tree, not the working tree: `git show --stat HEAD`.
- "It compiles" means little when part of the build is skipped. Build the
  whole module.

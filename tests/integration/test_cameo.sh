#!/usr/bin/env bash
# Integration tests for the cameo binary: they run the built command the way
# a user does and check what it prints and how it exits.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$SCRIPT_DIR/testsh.inc"

CAMEO_BIN="${CAMEO_BIN:?CAMEO_BIN names the cameo binary to test; run make integration-tests}"

test_version_prints_the_version() {
  local out
  out=$("$CAMEO_BIN" version)
  assert_match '^[0-9]+\.[0-9]+\.[0-9]+' "$out"
}

test_render_prints_what_a_template_renders_with_its_locals() {
  local dir out status
  dir=$(mktemp -d)
  printf '<h1><%%= title %%></h1>\n<%% places.each do |p| -%%>\n<li><%%= p["name"] %%> <%%= p["n"] %%></li>\n<%% end -%%>\n' > "$dir/page.ecameo"
  out=$("$CAMEO_BIN" render "$dir/page.ecameo" '{"title": "a<b", "places": [{"name": "<x>", "n": 2}]}')
  assert_eq '<h1>a&lt;b</h1>
<li>&lt;x&gt; 2</li>' "$out"
  status=0
  out=$("$CAMEO_BIN" render "$dir/page.ecameo" '[1]' 2>&1) || status=$?
  assert_eq 2 "$status"
  assert_contains "$out" "the locals are a JSON object"
  rm -rf "$dir"
}

test_agent_docs_prints_the_overview_and_a_topic() {
  local out status
  out=$("$CAMEO_BIN" agent-docs)
  assert_contains "$out" "# cameo for agents"
  assert_contains "$out" '- `async`: async and await'
  out=$("$CAMEO_BIN" agent-docs async)
  assert_contains "$out" "# async and await"
  status=0
  out=$("$CAMEO_BIN" agent-docs threads 2>&1) || status=$?
  assert_eq 2 "$status"
  assert_contains "$out" 'no topic "threads": the topics are overview, rules'
}

test_script_arguments_are_in_argv() {
  local script out
  script="$(mktemp -d)/argv.cameo"
  printf 'p ARGV\n' > "$script"
  out=$("$CAMEO_BIN" "$script" a -b -- c)
  assert_eq '["a", "-b", "--", "c"]' "$out"
  out=$("$CAMEO_BIN" "$script")
  assert_eq '[]' "$out"
}

test_io_flag_allows_the_kinds_named() {
  local script out
  script="$(mktemp -d)/io.cameo"
  printf 'p File.respond_to?(:read)\n' > "$script"
  out=$("$CAMEO_BIN" "$script")
  assert_eq 'false' "$out"
  out=$("$CAMEO_BIN" --io=file "$script")
  assert_eq 'true' "$out"
  out=$("$CAMEO_BIN" --io=network,popen "$script")
  assert_eq 'false' "$out"
  out=$("$CAMEO_BIN" --io "$script")
  assert_eq 'true' "$out"
  if "$CAMEO_BIN" --io=bogus "$script" 2>/dev/null; then fail "--io=bogus was accepted"; fi
}

test_io_file_reads_files_from_the_working_directory() {
  local dir out
  dir="$(mktemp -d)"
  printf 'hello\n' > "$dir/note.txt"
  printf 'p File.respond_to?(:read)\np File.read("note.txt") if File.respond_to?(:read)\n' > "$dir/read.cameo"
  out=$(cd "$dir" && "$CAMEO_BIN" read.cameo)
  assert_eq 'false' "$out"
  out=$(cd "$dir" && "$CAMEO_BIN" --io=file read.cameo)
  assert_eq $'true\n"hello\\n"' "$out"
  out=$(cd "$dir" && "$CAMEO_BIN" --io=network read.cameo)
  assert_eq 'false' "$out"
  out=$(cd "$dir" && printf 'File.read("note.txt")\n' | "$CAMEO_BIN" --io=file irb)
  assert_contains "$out" '=> "hello\n"'
  printf 'File.write("out.txt") { "made" }\n' > "$dir/write.cameo"
  (cd "$dir" && "$CAMEO_BIN" --io=file write.cameo)
  assert_eq 'made' "$(cat "$dir/out.txt")"
}

test_version_flag_matches_the_command() {
  local flag cmd
  flag=$("$CAMEO_BIN" --version)
  cmd=$("$CAMEO_BIN" version)
  assert_contains "$flag" "$cmd"
}

test_ir_prints_the_instructions_a_script_compiles_to() {
  local script out rc=0
  script="$(mktemp -d)/sum.cameo"
  printf 'a = 1\nputs a + 2\n' > "$script"
  out=$("$CAMEO_BIN" ir "$script")
  assert_eq $'proc #0 <main>\n  CONST 1\n  STORE a\n  DROP\n  LOAD a\n  CONST 2\n  BINARY_PLUS\n  SEND puts 1 self' "$out"
  printf 'class Point\n  def norm = 1\nend\n' > "$script"
  out=$("$CAMEO_BIN" ir "$script")
  assert_contains "$out" $'proc #1 <class:Point>\n  DEF norm #2'
  printf 'def foo(\n' > "$script"
  "$CAMEO_BIN" ir "$script" >/dev/null 2>&1 || rc=$?
  assert_eq 1 "$rc" "cameo ir on a script that does not parse"
}

test_unknown_command_fails() {
  local rc=0
  "$CAMEO_BIN" no-such-command >/dev/null 2>&1 || rc=$?
  assert_neq 0 "$rc" "an unknown command exits 0"
}

test_cgi_escapes_and_indents_html() {
  local script out
  script="$(mktemp -d)/cgi.cameo"
  cat >"$script" <<'CAMEO'
require "cgi"
puts CGI.escapeURIComponent("a b+é"), CGI.unescapeHTML("&lt;&#x41;&#66;&gt;")
puts CGI.escapeElement("<br><a href='x'>", "a"), CGI.rfc1123_date(Time.at(0))
print CGI.pretty("<p><b>x</b></p>")
CAMEO
  out=$("$CAMEO_BIN" "$script")
  assert_eq $'a%20b%2B%C3%A9\n<AB>\n<br>&lt;a href=&#39;x&#39;&gt;\nThu, 01 Jan 1970 00:00:00 GMT\n<p>\n  <b>\n    x\n  </b>\n</p>' "$out"
}

test_json_round_trips_and_reports_parse_errors() {
  local script out
  script="$(mktemp -d)/json.cameo"
  cat >"$script" <<'CAMEO'
require "json"
doc = JSON.parse('{"a": [1, 2.5, null], "b": {"c": "é"}}', symbolize_names: true)
puts JSON.generate(doc), JSON.pretty_generate(doc[:b])
JSON.parse("[1,]")
CAMEO
  local rc=0
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_eq 1 "$rc" "a ParserError does not fail the run"
  assert_eq $'{"a":[1,2.5,null],"b":{"c":"é"}}\n{\n  "c": "é"\n}\n'"$script"$':4: unexpected token at \']\' (JSON::ParserError)' "$out"
}

test_uri_parses_merges_and_refuses() {
  local script out
  script="$(mktemp -d)/uri.cameo"
  cat >"$script" <<'CAMEO'
require "uri"
u = URI("https://u:p@example.com:8443/a/b?x=1#f")
puts u.host, u.port, u.request_uri, u.merge("../c?y"), URI.encode_www_form(q: "a b", n: [1, 2])
begin
  u.path = "/z"
rescue NoMethodError => e
  puts e.message
end
URI.parse("http://exa mple.com")
CAMEO
  local rc=0
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_eq 1 "$rc" "an InvalidURIError does not fail the run"
  assert_eq $'example.com\n8443\n/a/b?x=1\nhttps://u:p@example.com:8443/c?y\nq=a+b&n=1&n=2\nundefined method \'path=\' for an instance of URI::HTTPS: a URI is parsed, joined, merged or built, not changed\n'"$script"$':9: bad URI (is not URI?): "http://exa mple.com" (URI::InvalidURIError)' "$out"
}

test_date_parses_counts_and_formats() {
  local script out
  script="$(mktemp -d)/date.cameo"
  cat >"$script" <<'CAMEO'
require "date"
d = Date.parse("Thu, 29 Feb 2024 10:00:00 GMT")
puts d, d >> 12, d.strftime("%A %-d %B %Y, week %V"), (d - Date.new(2024, 1, 1)), DateTime.new(2001, 2, 3, 4, 5, 6, "+07:00").new_offset(0)
Date.new(2024, 2, 30)
CAMEO
  local rc=0
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_eq 1 "$rc" "a Date::Error does not fail the run"
  assert_eq $'2024-02-29\n2025-02-28\nThursday 29 February 2024, week 09\n59\n2001-02-02T21:05:06+00:00\n'"$script"$':4: invalid date (Date::Error)' "$out"
}

test_exit_ends_the_run_with_its_status() {
  local dir out rc
  dir="$(mktemp -d)"
  printf 'begin\n  puts "before"\n  exit 3\nensure\n  puts "ensure"\nend\nputs "after"\n' >"$dir/exit.cameo"
  rc=0
  out=$("$CAMEO_BIN" "$dir/exit.cameo" 2>&1) || rc=$?
  assert_eq 3 "$rc" "exit 3 sets the status"
  assert_eq $'before\nensure' "$out"
  printf 'abort "gone"\n' >"$dir/abort.cameo"
  rc=0
  out=$("$CAMEO_BIN" "$dir/abort.cameo" 2>&1) || rc=$?
  assert_eq 1 "$rc" "abort exits 1"
  assert_eq "gone" "$out"
}

test_at_exit_runs_its_handlers_when_the_script_ends() {
  local script out rc
  script="$(mktemp -d)/at_exit.cameo"
  printf 'at_exit { puts "handler" }\nat_exit { raise "in handler" }\nputs "body"\n' >"$script"
  rc=0
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_eq 1 "$rc" "a handler that raises ends the run with status 1"
  assert_eq $'body\n'"$script"$':2: in handler (RuntimeError)\nhandler' "$out"
}

test_minispec_reports_a_failure_and_exits_1() {
  local script out rc
  script="$(mktemp -d)/spec.cameo"
  cat >"$script" <<'CAMEO'
require "minispec"
describe "Math" do
  it "adds" do
    assert_equal 2, 1 + 1
  end
  it "fails" do
    assert_equal 3, 1 + 1, "arithmetic"
  end
end
CAMEO
  rc=0
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_eq 1 "$rc" "a failing example ends the run with status 1"
  assert_eq $'.F\n\n  1) Failure:\nMath#fails ['"$script"$':7]:\narithmetic.\nExpected: 3\n  Actual: 2\n\n2 runs, 2 assertions, 1 failures, 0 errors, 0 skips' "$out"
}

test_benchmark_reports_the_time_inside_the_script() {
  local script out
  script="$(mktemp -d)/bench.cameo"
  cat >"$script" <<'CAMEO'
require "benchmark"
Benchmark.bm(4) { |x| x.report("sum") { (1..1000).sum } }
CAMEO
  out=$("$CAMEO_BIN" "$script" 2>&1)
  assert_match $'^ +user +system +total +real\nsum   +[0-9]+\\.[0-9]{6} +[0-9]+\\.[0-9]{6} +[0-9]+\\.[0-9]{6} \\( +[0-9]+\\.[0-9]{6}\\)$' "$out"
}

# pausing_script writes a script that busies itself for a while in one
# top-level statement, a loop, so an interrupt sent meanwhile pauses it
# inside that statement. Job control is on in the subshell that starts it: a
# background job without it ignores SIGINT.
pausing_script() {
  local script
  script="$(mktemp -d)/wait.cameo"
  cat >"$script" <<'CAMEO'
class Point
  int :x, :y
end
p = Point.new(x: 1, y: 2)
puts "before"
t = Time.now
n = 0
n += 1 while Time.now - t < 2
puts "after #{p.x + p.y}"
CAMEO
  echo "$script"
}

# interrupt_after runs the command in the background, sends SIGINT after
# the given seconds, prints its output and returns its exit status.
interrupt_after() {
  local seconds="$1"; shift
  set -m
  "$@" 2>&1 &
  local pid=$!
  set +m
  sleep "$seconds"
  kill -INT "$pid"
  wait "$pid"
}

test_interrupt_pauses_the_script_and_resume_continues_it() {
  local script out rc=0 dump
  script="$(pausing_script)"
  out=$(interrupt_after 0.5 "$CAMEO_BIN" "$script") || rc=$?
  assert_eq 3 "$rc" "a paused script exits 3; output: $out"
  assert_contains "$out" $'before
cameo: pausing; press ^C again'
  assert_contains "$out" "cameo: paused before line 8 of $script"
  dump=$(sed -n 's/^cameo: resume with: cameo resume //p' <<<"$out")
  assert_match '^/.*/cameo-wait-[^/]*\.dump$' "$dump"
  out=$("$CAMEO_BIN" inspect "$dump")
  assert_contains "$out" $'paused: before line 8
variables:
  p = Point(x: 1, y: 2)
'
  assert_contains "$out" $'constants:
  ARGV = []
classes:
  class Point
promises: none'
  out=$("$CAMEO_BIN" resume "$dump" 2>&1)
  assert_eq "after 3" "$out"
}

# A script that cannot be dumped where it pauses, inside a block that holds
# a Random, is told so and goes on to its end.
test_interrupt_of_a_script_that_cannot_be_dumped_lets_it_go_on() {
  local script out rc=0
  script="$(mktemp -d)/held.cameo"
  cat >"$script" <<'CAMEO'
dice = Random.new(2)
t = Time.now
puts "before"
loop { break if Time.now - t > 2 && dice.seed == 2 }
puts "after"
CAMEO
  out=$(interrupt_after 0.5 "$CAMEO_BIN" "$script") || rc=$?
  assert_eq 0 "$rc" "the script ends as if it had not been interrupted; output: $out"
  assert_contains "$out" "cameo: cannot dump the script:"
  assert_contains "$out" "a Random cannot be serialised"
  assert_contains "$out" $'cameo: the script goes on\nafter'
}

test_no_pause_lets_the_interrupt_end_the_script() {
  local script out rc=0
  script="$(pausing_script)"
  out=$(interrupt_after 0.5 "$CAMEO_BIN" --no-pause "$script") || rc=$?
  assert_eq 130 "$rc" "a script ended by SIGINT exits 130; output: $out"
  assert_eq "before" "$out"
}

test_irb_evaluates_lines_at_the_top_level() {
  local out
  out=$(printf 'x = 20\ndef twice(n)\n  n * 2\nend\ntwice(x) + 2\nexit\n' | "$CAMEO_BIN" irb)
  assert_contains "$out" "cameo(main):001> => 20"
  assert_contains "$out" "cameo(main):002* => :twice"
  assert_contains "$out" "cameo(main):003> => 42"
}

test_debug_stops_at_a_breakpoint_and_shows_the_frame() {
  local script out
  script="$(mktemp -d)/fib.cameo"
  cat >"$script" <<'CAMEO'
def fib(n)
  return n if n < 2
  fib(n - 1) + fib(n - 2)
end
puts fib(3)
CAMEO
  out=$(printf 'b 3\nc\nbt\np n * 10\nc\n' | "$CAMEO_BIN" debug "$script")
  assert_contains "$out" $'=>#0\tfib(n=3) at '"$script"':3'
  assert_contains "$out" $'  #1\t<main> at '"$script"':5'
  assert_contains "$out" "=> 30"
  # The console ends at the second stop, and the run goes on to print 2.
  assert_contains "$out" $'(rdbg) \n2'
}

# A call of one of Ruby's mutators raises: cameo deviates from Ruby and
# never changes or rebinds the receiver. --ignore-mutation-errors makes the
# call return Ruby's result on a copy, the receiver left as it was.
test_mutators_raise_unless_ignored() {
  local script out rc=0
  script="$(mktemp -d)/mutate.cameo"
  cat >"$script" <<'CAMEO'
a = [1, 2]
p a.pop
p a
CAMEO
  out=$("$CAMEO_BIN" "$script" 2>&1) || rc=$?
  assert_neq 0 "$rc" "a mutator ran without an error"
  assert_contains "$out" "cameo does not support mutating calls without rebinding; use last and take (see https://15b.it/mut) (CameoError)"
  out=$("$CAMEO_BIN" --ignore-mutation-errors "$script")
  assert_eq $'2\n[1, 2]' "$out"
}

test_bang_methods_are_refused_with_the_flag_too() {
  local script out rc=0
  script="$(mktemp -d)/bang.cameo"
  printf 'x = [nil, 1]\nx.compact!\n' >"$script"
  out=$("$CAMEO_BIN" --ignore-mutation-errors "$script" 2>&1) || rc=$?
  assert_neq 0 "$rc" "a bang method ran"
  assert_contains "$out" "This is not supported, use x = x.compact instead"
}

# A tail call keeps no call on the stack, so a method that ends by calling
# itself runs at any depth. With --keep-tail-frames the calls stay, 256 in
# a row, and a paused script's dump shows them.
test_tail_calls_keep_no_frame_unless_asked() {
  local script out rc=0 dump
  script="$(mktemp -d)/tail.cameo"
  cat >"$script" <<'CAMEO'
def count(n, acc)
  return acc if n == 0
  count(n - 1, acc + 1)
end
p count(1_000_000, 0)
def spin(n, t)
  return n if Time.now - t > 2
  spin(n + 1, t)
end
p spin(0, Time.now) > 0
CAMEO
  out=$(interrupt_after 0.5 "$CAMEO_BIN" "$script") || rc=$?
  assert_eq 3 "$rc" "a paused script exits 3; output: $out"
  assert_contains "$out" "1000000"
  dump=$(sed -n 's/^cameo: resume with: cameo resume //p' <<<"$out")
  assert_eq 1 "$("$CAMEO_BIN" inspect "$dump" | grep -c '^  spin, line')"
  assert_eq "true" "$("$CAMEO_BIN" resume "$dump" 2>&1)"
  rc=0
  out=$(interrupt_after 0.5 "$CAMEO_BIN" --keep-tail-frames "$script") || rc=$?
  assert_eq 3 "$rc" "a paused script exits 3; output: $out"
  dump=$(sed -n 's/^cameo: resume with: cameo resume //p' <<<"$out")
  local kept
  kept=$("$CAMEO_BIN" inspect "$dump" | grep -c '^  spin, line')
  [ "$kept" -ge 257 ] && [ "$kept" -le 321 ] || fail "expected 257 to 321 calls of spin, got $kept"
  assert_eq "true" "$("$CAMEO_BIN" --keep-tail-frames resume "$dump" 2>&1)"
}

run_tests

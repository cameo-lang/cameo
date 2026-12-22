#!/usr/bin/env ruby
# frozen_string_literal: true

# Measures the memory cameo and the ruby on PATH hold after they boot the
# app of ruby-mem-benchmark, and prints a Markdown table.
#
#   ruby benchmarks/memory/run.rb [iterations=10]
#
# It clones the benchmark at COMMIT into bin/memory/, which git ignores,
# translates its app (translate.rb) and builds the command that runs it
# (main.go). Each measurement is a process of its own with a clean
# environment, and the Rubies take turns. It needs Linux, for /proc, Go, and
# Ruby 3.3 or later.

require "fileutils"
require "open3"
require "rbconfig"

URL = "https://github.com/peterzhu2118/ruby-mem-benchmark"
COMMIT = "5a53986446b180d783321c480e1fd9624b91877d"
ROOT = File.expand_path("../..", __dir__)
DIR = File.join(ROOT, "bin", "memory")
CHECKOUT = File.join(DIR, "ruby-mem-benchmark")
SCRIPT = File.join(DIR, "app.cameo")
EMPTY = File.join(DIR, "empty.cameo")
HOST = File.join(DIR, "memory")
COUNTS = %w[routes initializers app_constants tables locale_files i18n_leaves middlewares].freeze

def sh(*command, chdir: ROOT)
  system(*command, chdir: chdir, out: :err) or abort "run.rb: #{command.join(" ")} failed"
end

def prepare
  FileUtils.mkdir_p(DIR)
  sh("git", "clone", "--quiet", URL, CHECKOUT) unless File.exist?(CHECKOUT)
  sh("git", "checkout", "--quiet", COMMIT, chdir: CHECKOUT)
  sh(RbConfig.ruby, File.join(__dir__, "translate.rb"), CHECKOUT, SCRIPT)
  File.write(EMPTY, "nil\n")
  sh("go", "build", "-o", HOST, "./benchmarks/memory")
end

# measure runs one process and returns what it printed as name=value.
def measure(command)
  env = { "PATH" => "/usr/bin:/bin", "HOME" => Dir.home, "LANG" => "C.UTF-8" }
  out, status = Open3.capture2e(env, *command, unsetenv_others: true)
  abort "run.rb: #{command.join(" ")} failed:\n#{out}" unless status.success?
  out.scan(/(\w+)=(\d+)(?=\s)/).to_h.transform_values(&:to_i)
end

def median(values)
  sorted = values.sort
  (sorted[(sorted.size - 1) / 2] + sorted[sorted.size / 2]) / 2.0
end

def deviation(values)
  mean = values.sum.fdiv(values.size)
  Math.sqrt(values.sum { |v| (v - mean)**2 } / values.size)
end

def cell(runs, name)
  values = runs.map { |r| r.fetch(name) / 1024.0 }
  format("%.1f ± %.1f", median(values), deviation(values))
end

iterations = Integer(ARGV.fetch(0, "10"))
prepare
boot = [RbConfig.ruby, "--disable-gems", File.join(CHECKOUT, "bench", "boot.rb")]
RUBIES = {
  "CRuby #{RUBY_VERSION}" => [boot, boot + ["--baseline"]],
  "cameo" => [[HOST, SCRIPT, File.join(CHECKOUT, "bench", "generated")], [HOST, EMPTY]],
}.freeze

runs = Hash.new { |h, k| h[k] = [[], []] }
iterations.times do |i|
  RUBIES.each { |name, commands| commands.each_with_index { |c, mode| runs[name][mode] << measure(c) } }
  warn "iteration #{i + 1} of #{iterations}"
end

counts = runs.transform_values { |(app, _)| app.map { |r| r.fetch_values(*COUNTS) }.uniq }
abort "run.rb: the boots differ: #{counts}" unless counts.values.uniq.size == 1 && counts.values.first.size == 1

puts "| | RSS after boot (MB) | Peak RSS (MB) | Empty interpreter (MB) | Boot (s) |"
puts "|---|---:|---:|---:|---:|"
runs.each do |name, (app, empty)|
  puts "| #{name} | #{cell(app, "rss_kb")} | #{cell(app, "hwm_kb")} | #{cell(empty, "rss_kb")} | #{format("%.1f", median(app.map { |r| r["boot_ms"] / 1000.0 }))} |"
end
puts "", "Every boot: #{COUNTS.zip(counts.values.first.first).map { |n, c| "#{n} #{c}" }.join(", ")}."

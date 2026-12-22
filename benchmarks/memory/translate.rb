#!/usr/bin/env ruby
# frozen_string_literal: true

# Translates the app of ruby-mem-benchmark into one cameo script.
#
#   ruby translate.rb CHECKOUT OUT.cameo
#
# CHECKOUT is a checkout of github.com/peterzhu2118/ruby-mem-benchmark. The
# script is minirails.cameo, the app's files in the order boot loads them, and
# boot.cameo. README.md says what each Ruby construct becomes. Every
# translation goes by the syntax tree, so a construct the generator does not
# write today stops the run instead of passing through changed.
#
# It needs Ruby 3.3 or later, for Prism.

require "prism"
require "set"

abort "usage: ruby translate.rb CHECKOUT OUT.cameo" unless ARGV.size == 2
CHECKOUT = File.expand_path(ARGV[0])
APP = File.join(CHECKOUT, "bench", "generated")
Encoding.default_external = Encoding::UTF_8

# The original framework, for what it computes from the schema, the routes
# and the inflections: the generated methods' names.
require File.join(CHECKOUT, "bench", "framework", "minirails")

# A class or module of the app: what other classes need to know about it.
Unit = Struct.new(:name, :superclass, :methods, :singletons, :ivars, :attributes, :fields, :includes, :included, :concern, :module)

UNITS = {}

# DEFINED is the bang methods the app defines. cameo reads a call of any other
# as one of Ruby's mutators and refuses it.
DEFINED = Set.new

def symbols(args)
  args.grep(Prism::SymbolNode).map(&:unescaped)
end

def arguments(call)
  call.arguments&.arguments || []
end

def full_name(node)
  node.slice.delete_prefix("::")
end

# option returns the value of a key in a call's trailing options.
def option(call, name)
  hash = arguments(call).last
  return unless hash.is_a?(Prism::KeywordHashNode) || hash.is_a?(Prism::HashNode)
  hash.elements.find { |e| e.key.unescaped == name }&.value
end

def statements(node)
  node&.body.is_a?(Prism::BeginNode) ? [node.body] : node&.body&.body || []
end

def ivar_names(node, names = Set.new)
  names << node.name.to_s.delete_prefix("@") if node.class.name.include?("InstanceVariable")
  node.compact_child_nodes.each { |c| ivar_names(c, names) unless c.is_a?(Prism::ClassNode) || c.is_a?(Prism::ModuleNode) || c.is_a?(Prism::SingletonClassNode) }
  names
end

# dsl adds to unit what the declarations of a class body, or of a concern's
# included block, define.
def dsl(unit, call)
  names = symbols(arguments(call))
  case call.name
  when :attr_reader, :attr_writer, :attr_accessor then unit.ivars.merge(names)
  when :class_attribute
    unit.attributes.merge(names)
    unit.methods.merge(names)
  when :mattr_accessor, :delegate, :alias_method then unit.methods.merge(names)
  end
end

def collect(node, namespace = [])
  case node
  when Prism::ClassNode, Prism::ModuleNode
    path = namespace + [node.constant_path.slice]
    unit = Unit.new(path.join("::"), nil, Set.new, Set.new, Set.new, Set.new, Set.new, [], [], false, node.is_a?(Prism::ModuleNode))
    unit.superclass = full_name(node.superclass) if node.is_a?(Prism::ClassNode) && node.superclass
    statements(node).each { |s| declare(unit, s) }
    UNITS[unit.name] = unit unless unit.module && UNITS.key?(unit.name)
    statements(node).each { |s| collect(s, path) }
  when Prism::ProgramNode then node.statements.body.each { |s| collect(s, namespace) }
  end
end

def declare(unit, node)
  case node
  when Prism::DefNode
    (node.receiver ? unit.singletons : unit.methods) << node.name.to_s
    unit.ivars.merge(ivar_names(node)) unless node.receiver
  when Prism::SingletonClassNode
    unit.singletons.merge(statements(node).grep(Prism::DefNode).map { |d| d.name.to_s })
  when Prism::CallNode
    return if node.receiver && node.name != :each
    case node.name
    when :extend then unit.concern ||= node.slice.include?("Minirails::Concern")
    when :include then unit.includes.concat(arguments(node).map { |a| full_name(a) })
    when :included then unit.included = statements(node.block)
    when :each
      unit.ivars.merge(ivar_names(node))
      unit.methods.merge(node.receiver.elements.map { |e| "#{e.unescaped}?" })
    when :attribute then unit.attributes.merge(symbols(arguments(node)))
    when :string, :int, :bool, :list, :map, :proc, :ref then unit.fields.merge(symbols(arguments(node)))
    else dsl(unit, node)
    end
  end
end

def ancestors(name)
  chain = []
  while (unit = UNITS[name])
    chain << unit
    name = unit.superclass
  end
  chain
end

# concerns returns the modules a class includes, each after those it
# includes itself, as the original's Concern orders them.
def concerns(names, seen = [])
  names.each do |name|
    next if seen.include?(name)
    concerns(UNITS.fetch(name).includes, seen) if UNITS.fetch(name).concern
    seen << name
  end
  seen
end

# resolve completes the units: the class attributes and fields that concerns
# add to a class, and the fields each class declares.
def resolve
  UNITS.each_value do |unit|
    next if unit.module
    concerns(unit.includes).each { |c| UNITS[c].included.each { |s| dsl(unit, s) } }
  end
  UNITS.each_value { |u| DEFINED.merge((u.methods + u.singletons).select { |m| m.end_with?("!") }) }
  families = Hash.new { |h, k| h[k] = Set.new }
  UNITS.each_value { |u| families[ancestors(u.name).last.name].merge(u.methods) unless u.module }
  UNITS.each_value do |unit|
    next if unit.module
    chain = ancestors(unit.name)
    TAKEN[unit.name] = families[chain.last.name]
  end
end

TAKEN = {}

# field returns the name of the field an instance variable becomes: its own
# name, unless a method of the class, its ancestors or subclasses has it.
def field(owner, name)
  TAKEN[owner]&.include?(name) ? "#{name}_value" : name
end

# Translator writes one file. A node's text is its source with the text of
# the nodes in it replaced, and a node that cameo writes differently has a
# method of its own.
class Translator
  def initialize(source)
    @source = source
    @owner = nil        # the class or module the node is in
    @method = nil       # the name of the def it is in
    @scopes = []        # the locals of the def and of each block in it
  end

  def program
    result = Prism.parse(@source)
    abort "translate.rb: #{result.errors.first.message}" unless result.success?
    @comments = result.comments.to_h { |c| [c.location.start_line, c.location.slice] }
    @comments.reject! { |_, c| c.include?("frozen_string_literal") }
    statements(result.value.statements.body)
  end

  def text(node)
    handler = :"on_#{node.type}"
    respond_to?(handler, true) ? send(handler, node) : plain(node)
  end

  # plain returns the source of node, its children translated. first and last
  # bound the source when it is a part of the node's.
  def plain(node, children = node.compact_child_nodes, first = node.location.start_offset, last = node.location.end_offset)
    out = +""
    children.sort_by { |c| c.location.start_offset }.each do |child|
      next if child.location.start_offset < first
      out << @source.byteslice(first...child.location.start_offset) << text(child)
      first = child.location.end_offset
    end
    out << @source.byteslice(first...last)
  end

  def statements(nodes)
    nodes.map { |n| comments_before(n) + text(n) }.reject(&:empty?).join("\n")
  end

  # comments_before returns the comment lines right above node.
  def comments_before(node)
    line = node.location.start_line
    above = []
    above.unshift(@comments[line]) while @comments.key?(line -= 1)
    above.map { |c| "#{c}\n" }.join
  end

  private

  # ------------------------------------------------- classes and modules

  def on_module_node(node)
    inside(node) { |unit| "module #{node.constant_path.slice}\n#{body(node, unit)}\nend" }
  end

  def on_class_node(node)
    inside(node) do |unit|
      head = "class #{node.constant_path.slice}#{" < #{node.superclass.slice}" if node.superclass}"
      ["#{head}", *fields(unit), body(node, unit), *generated(unit), "end"].reject(&:empty?).join("\n")
    end
  end

  def inside(node)
    outer = @owner
    @owner = [outer, node.constant_path.slice].compact.join("::")
    @singleton = false
    yield UNITS.fetch(@owner)
  ensure
    @owner = outer
  end

  def body(node, unit)
    @declared = Set.new
    nodes = node.body&.body || []
    functions = nodes.index { |n| n.is_a?(Prism::CallNode) && n.name == :module_function && !n.arguments }
    ending = functions && (functions + 1...nodes.size).find { |i| !nodes[i].is_a?(Prism::DefNode) }
    nodes.each_with_index.map do |n, i|
      @singleton = functions && i > functions && i < (ending || nodes.size)
      comments_before(n) + text(n)
    end.reject(&:empty?).join("\n")
  end

  # fields declares what the class keeps in instance variables and its
  # ancestors do not declare.
  def fields(unit)
    inherited = ancestors(unit.name).drop(1).flat_map { |a| (a.ivars.map { |i| field(a.name, i) } + a.fields.to_a) }
    names = unit.ivars.map { |i| field(unit.name, i) } - inherited
    names.empty? ? [] : ["string #{names.map { |n| ":#{n}" }.join(", ")}"]
  end

  # generated returns the methods the original's framework defines on a model
  # when it boots.
  def generated(unit)
    columns = COLUMNS[unit.name] or return []
    columns.reject { |c| unit.methods.include?(c) || unit.ivars.include?(c) }.map { |c| "def #{c}\n_read_attribute(\"#{c}\")\nend" } +
      columns.flat_map do |c|
        [["#{c}?", "query_attribute"], ["#{c}_changed?", "attribute_changed?"], ["#{c}_was", "attribute_was"]]
          .reject { |name, _| unit.methods.include?(name) }
          .map { |name, reader| "def #{name}\n#{reader}(\"#{c}\")\nend" }
      end
  end

  def on_singleton_class_node(node)
    @singleton = true
    statements(node.body.body)
  ensure
    @singleton = false
  end

  def on_def_node(node)
    @method = node.name.to_s
    @scopes = [node.locals.to_h { |l| [l.to_s, l.to_s] }]
    @bound = locals(node)
    children = [node.parameters, node.body].compact
    out = plain(node, children, node.name_loc.start_offset)
    "def #{"self." if @singleton || node.receiver}#{out}"
  ensure
    @method = nil
    @scopes = []
  end

  # locals returns every name the method binds, those of its blocks too.
  def locals(node, names = Set.new)
    names.merge(node.locals.map(&:to_s)) if node.respond_to?(:locals)
    node.compact_child_nodes.each { |c| locals(c, names) }
    names
  end

  # -------------------------------------------------------- declarations

  def on_call_node(node)
    return declaration(node) if !@method && @owner
    if node.name.end_with?("!") && node.name != :! && !DEFINED.include?(node.name.to_s)
      return "#{"#{text(node.receiver)}." if node.receiver}#{node.name.to_s.chomp("!")}#{call_rest(node)}"
    end
    # cameo reads string(:x) as the declaration of a field, in a method too.
    return "self.#{plain(node)}" if !node.receiver && node.name == :string
    # A name a block reads before the method binds it is a call in Ruby and
    # refused in cameo, unless it has parentheses.
    return "#{node.name}()" if node.variable_call? && @bound&.include?(node.name.to_s)
    plain(node)
  end

  def call_rest(node)
    plain(node, [node.arguments, node.block].compact, node.message_loc.end_offset)
  end

  def declaration(node)
    names = symbols(arguments(node))
    case node.name
    when :attr_reader, :attr_writer, :attr_accessor
      return "" unless TAKEN.key?(@owner)
      # A renamed field has no reader of the attribute's name.
      node.name == :attr_writer ? "" : names.select { |n| renamed_reader?(n) }.map { |n| "def #{n}\nself.#{field(@owner, n)}\nend" }.join("\n")
    when :private, :protected, :module_function, :included then ""
    when :extend then node.slice.include?("Minirails::Concern") ? "" : plain(node)
    when :include then including(node)
    when :class_attribute then class_attribute(names)
    when :mattr_accessor then names.map { |n| "def self.#{n}\nnil\nend\ndef #{n}\nnil\nend" }.join("\n")
    when :delegate then delegate(node, names)
    when :alias_method then "alias #{names[0]} #{names[1]}"
    when :deprecate
      name = arguments(node)[0].unescaped
      stem = name.sub(/[?!]\z/, "")
      "alias _deprecated_#{stem} #{name}\ndef #{name}(*args)\nMinirails.deprecated(\"#{name}\")\n_deprecated_#{stem}(*args)\nend"
    when :each then define_methods(node)
    when :belongs_to, :has_many, :has_one then "#{plain(node)}\n#{association(node, names[0])}"
    when :scope then "#{plain(node)}\n#{scope(names[0])}"
    when :enum then enum(node, names[0])
    else plain(node)
    end
  end

  def renamed_reader?(name)
    field(@owner, name) != name && !UNITS[@owner].methods.include?(name)
  end

  def including(node)
    unit = UNITS[@owner]
    return "include #{arguments(node).map(&:slice).join(", ")}" if unit.module
    lines = concerns(arguments(node).map { |a| full_name(a) }).flat_map do |name|
      next [] unless @declared.add?("include #{name}")
      module_unit = UNITS.fetch(name)
      out = ["include ::#{name}"]
      out << "extend ::#{name}::ClassMethods" if UNITS.key?("#{name}::ClassMethods")
      out + module_unit.included.select { |s| s.name == :class_attribute }.map { |s| class_attribute(symbols(arguments(s))) }
    end
    lines.reject(&:empty?).join("\n")
  end

  def class_attribute(names)
    unit = UNITS[@owner]
    inherited = ancestors(@owner).drop(1).flat_map { |a| a.attributes.to_a }
    names.flat_map do |n|
      next [] if unit.module || !@declared.add?("attribute #{n}")
      out = []
      out << "attribute :#{n}" unless inherited.include?(n) || ancestors(@owner).any? { |a| a.singletons.include?(n) }
      out << "def self.#{n}?\n!!self.#{n}\nend" << "def #{n}\nself.class.#{n}\nend" << "def #{n}?\n!!self.#{n}\nend"
    end.join("\n")
  end

  def delegate(node, names)
    to = option(node, "to").unescaped
    guard = " if !target.nil? || nil.respond_to?(:%s)" if option(node, "allow_nil")
    names.map { |n| "def #{n}(*args, &block)\ntarget = #{to}()\ntarget.#{n}(*args, &block)#{guard && format(guard, n)}\nend" }.join("\n")
  end

  # define_methods writes a method for each name of
  # %w(a b).each { |state| define_method("#{state}?") { @x == state } }.
  def define_methods(node)
    call = statements_of(node.block)[0]
    abort "translate.rb: unexpected #{node.slice}" unless call.name == :define_method
    read = statements_of(call.block)[0].receiver
    node.receiver.elements.map { |e| "def #{e.unescaped}?\n#{text(read)} == \"#{e.unescaped}\"\nend" }.join("\n")
  end

  def statements_of(block)
    block.body.body
  end

  # association writes the methods the original's framework evaluates from a
  # string. Its writers are left out: cameo has no setters.
  def association(node, name)
    unit = UNITS[@owner]
    methods = { name => "association(:#{name}).reader" }
    case node.name
    when :belongs_to
      methods["build_#{name}(*a, &b)"] = "association(:#{name}).build(*a, &b)"
      methods["reload_#{name}"] = "association(:#{name}).force_reload_reader"
    when :has_many
      methods["#{Minirails::Inflector.singularize(name)}_ids"] = "association(:#{name}).ids_reader"
    end
    methods.reject { |m, _| unit.methods.include?(m[/\w+/]) || !@declared.add?("def #{m}") }.map { |m, b| "def #{m}\n#{b}\nend" }.join("\n")
  end

  def scope(name)
    "def self.#{name}(*args)\ndefined_scopes[:#{name}].call(*args)\nend"
  end

  def enum(node, name)
    values = symbols(arguments(node)[1].elements)
    [ "define_enum #{node.arguments.slice}",
      "def self.#{Minirails::Inflector.pluralize(name)}\nenums[:#{name}]\nend",
      *values.each_with_index.map { |v, i| "def #{v}?\nself[:#{name}] == #{i}\nend\ndef #{v}!\nupdate(:#{name} => #{i})\nend\n#{scope(v)}" } ].join("\n")
  end

  # -------------------------------------------------- instance variables

  def ivar(node)
    field(@owner, node.name.to_s.delete_prefix("@"))
  end

  def on_instance_variable_read_node(node)
    "self.#{ivar(node)}"
  end

  # A method cannot change its object: with makes the changed copy, which
  # the original's assignment does not have to.
  def on_instance_variable_write_node(node)
    @method == "initialize" ? "self.#{ivar(node)} = #{text(node.value)}" : "with(#{ivar(node)}: #{text(node.value)})"
  end

  def on_instance_variable_or_write_node(node)
    "with(#{ivar(node)}: self.#{ivar(node)} || #{text(node.value)})"
  end

  # --------------------------------------------------- locals in a block

  # An assignment in a block to a name of the scope around it binds a new
  # name, which the rest of the block reads.
  def on_block_node(node)
    return plain(node) if @scopes.empty?
    @scopes.push(node.locals.to_h { |l| [l.to_s, l.to_s] })
    plain(node)
  ensure
    @scopes.pop unless @scopes.empty?
  end

  def local(name)
    scope = @scopes.reverse.find { |s| s.key?(name) }
    scope ? scope[name] : name
  end

  def rebind(name)
    return local(name) if @scopes.size < 2 || @scopes.last.key?(name)
    @scopes.last[name] = "#{name}_#{@scopes.size}"
  end

  def on_local_variable_read_node(node)
    local(node.name.to_s)
  end

  def on_local_variable_write_node(node)
    value = text(node.value)
    "#{rebind(node.name.to_s)} = #{value}"
  end

  def on_index_or_write_node(node)
    receiver = node.receiver
    target = text(receiver)
    key = text(node.arguments)
    in_block = @scopes.size > 1 && !(receiver.is_a?(Prism::LocalVariableReadNode) && @scopes.last.key?(receiver.name.to_s))
    in_block ? "#{target}.merge(#{key} => #{target}[#{key}] || #{text(node.value)})" : plain(node)
  end
end

# ---------------------------------------------------------- the app's files

def read(path)
  File.read(File.join(APP, path))
end

def parse(path)
  Prism.parse(read(path)).value.statements.body
end

# required returns the files of the gems in the order that requiring them
# runs them.
def required(name, order = [], seen = Set.new)
  return order unless seen.add?(name)
  path = "gems/#{name.split("/").first}/lib/#{name}.rb"
  parse(path).each do |s|
    required(arguments(s)[0].unescaped, order, seen) if s.is_a?(Prism::CallNode) && s.name == :require
  end
  order << path
end

# settings writes an assignment to a config, config.a.b = v, as one to a
# Hash.
def settings(node, root)
  names = []
  receiver = node.receiver
  while receiver.is_a?(Prism::CallNode) && receiver.name != :config
    names.unshift(receiver.name)
    receiver = receiver.receiver
  end
  value = arguments(node)[0].slice
  value = "{}" if value == "Minirails::OrderedOptions.new"
  "#{root}#{(names + [node.name.to_s.chomp("=")]).map { |n| "[:#{n}]" }.join} = #{value}"
end

def railtie(path)
  mod = parse(path)[0]
  lines = mod.body.body[0].body.body.map do |s|
    next settings(s, "settings") unless s.name == :initializer
    ["initializer #{s.arguments.slice} do |config|", *s.block.body.body.map { |a| settings(a, "config") }, "config", "end"].join("\n")
  end
  "module #{mod.constant_path.slice}\nclass Railtie < Minirails::Railtie\nsettings = {}\n#{lines.join("\n")}\nself.config = settings\nend\nend"
end

# list writes the calls of a block, which the original runs for their effect
# on receiver, as an Array of what they return.
def list(nodes, receiver)
  items = nodes.map do |s|
    call = "#{s.receiver ? s.receiver.slice : receiver}.#{s.name}(#{s.arguments&.slice})"
    call += " { |#{s.block.parameters ? s.block.parameters.parameters.slice : "r"}| #{list(s.block.body.body, "r")} }" if s.block
    call
  end
  "[\n#{items.join(",\n")}\n]"
end

def middleware(source)
  source
    .gsub(/^  class (\w+)$/, "  class \\1 < ::Minirails::RackApp\n    ref :app, ::Minirails::RackApp\n    map :options, key: :string, value: :string\n    list :args, of: :string\n")
    .gsub("@options = args.last.is_a?(Hash) ? args.pop : {}", "self.options = args.last.is_a?(Hash) ? args.last : {}")
    .gsub("@args = args", "self.args = args.reject { |a| a.is_a?(Hash) }")
    .gsub("@app = app", "self.app = app")
    .gsub("@", "")
end

manifest = read("MANIFEST")
gems = manifest[/^gems=(.*)$/, 1].split(",")
MIDDLEWARES = "gems/rack/lib/rack/middlewares.rb"
gem_files = gems.each_with_object([[], Set.new]) { |g, (order, seen)| required(g, order, seen) }.first
railties = gem_files.select { |f| f.end_with?("/railtie.rb") }
app_files = %w[models controllers helpers jobs mailers services].flat_map { |d| Dir.glob("app/#{d}/*.rb", base: APP).sort }
# The original autoloads a class's superclass when it loads the class.
app_files = app_files.partition { |f| f =~ /application_(record|controller)/ }.flatten
initializers = Dir.glob("config/initializers/*.rb", base: APP).sort

# What the original computes when it boots.
Minirails.application = Minirails::Application.new(APP)
%w[config/initializers/inflections.rb db/schema.rb config/routes.rb].each { |f| require File.join(APP, f) }
COLUMNS = app_files.grep(/models/).to_h do |f|
  name = Minirails::Inflector.camelize(File.basename(f, ".rb"))
  [name, Minirails::Model::Base.schema_cache.columns_hash["#{Minirails::Inflector.underscore(name)}s"]&.keys]
end.compact

framework = File.read(File.join(__dir__, "minirails.cameo"))
collect(Prism.parse(framework).value)
classes = gem_files - railties
(classes + app_files).each { |f| collect(Prism.parse(read(f)).value) }
resolve

translated = lambda do |path|
  source = read(path)
  source = source.gsub(/^require .*\n/, "")
  "# #{path}\n#{Translator.new(source).program}"
end

out = [framework]
out << "INFLECTIONS = Minirails::Inflector.rules([\n" + parse("config/initializers/inflections.rb")[0].block.body.body.map { |s| "[:#{s.name}, #{s.arguments.slice}]" }.join(",\n") + "\n])"
gem_files.each { |f| out << (railties.include?(f) ? "# #{f}\n#{railtie(f)}" : translated.(f)) }
out << "# #{MIDDLEWARES}\n#{middleware(read(MIDDLEWARES))}"
out << "RAILTIES = [#{railties.map { |f| "#{parse(f)[0].constant_path.slice}::Railtie" }.join(", ")}]"

application = parse("config/application.rb")
settings_of = ->(nodes) { nodes.map { |s| settings(s, "config") } }
used, configured = application.drop(2).partition { |s| s.name == :use }
out << "config = {}" << settings_of.(configured)
out << "middleware = [\n#{used.map { |s| "[#{s.arguments.slice}]" }.join(",\n")}\n]"
initializers.each do |f|
  case File.basename(f)
  when "inflections.rb" then next
  when "mime_types.rb" then out << "MIME_TYPES = [\n#{parse(f).map(&:slice).join(",\n")}\n]"
  else out << settings_of.(parse(f))
  end
end
out << "TABLES = #{list(parse("db/schema.rb")[0].block.body.body, "Minirails::Schema")}"

urls = Minirails.application.routes.named_routes.map do |name, route|
  keys = route.segment_keys.map(&:to_s)
  path = route.path.sub("(.:format)", "").gsub(/:(\w+)/) { "\#{#{$1}.to_param}" }
  "def #{name}_path(#{(keys + ["options = nil"]).join(", ")})\n\"#{path}\"\nend\n" \
    "def #{name}_url(*args)\n\"http://example.com\" + #{name}_path(*args)\nend"
end
out << "module UrlHelpers\n#{urls.join("\n")}\nend"
app_files.each { |f| out << translated.(f) }
out << "AUTOLOADERS = {\n#{app_files.map { |f| "#{f.inspect} => #{Minirails::Inflector.camelize(File.basename(f, ".rb"))}" }.join(",\n")}\n}"
out << "mapper = Minirails::Routing::Mapper.new(singularize: lambda { |word| Minirails::Inflector.singularize(INFLECTIONS, word) })"
out << "routes = #{list(parse("config/routes.rb")[0].block.body.body, "mapper")}.flatten(1)"

locales = gems.flat_map { |g| Dir.glob("gems/#{g}/lib/#{g}/locale/*.yml", base: APP).sort } + Dir.glob("config/locales/**/*.{rb,yml}", base: APP).sort
out << "locales = [\n#{locales.map { |f| "[#{f.inspect}, #{f.end_with?(".rb") ? read(f).strip : "nil"}]" }.join(",\n")}\n]"
out << File.read(File.join(__dir__, "boot.cameo"))

File.write(ARGV[1], out.flatten.join("\n") + "\n")

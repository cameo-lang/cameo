package tests

import (
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
)

func TestReflectOnMethodNamesTheParametersAsRubyDoes(t *testing.T) {
	assert.Equals(t, runScript(t, `
LIMIT = 20

class Items
  def list(id, from = 1, *rest, state: "open", limit: LIMIT.to_s, tags: [], full: false, title:, **more, &block) = nil
end

spec = Cameo::Reflect.on_method(Items, :list)
p spec.name, spec.owner
p spec.parameters
p spec.arg_names
p spec.kw_names
p spec.defaults
`), `:list
Items
[[:req, :id], [:opt, :from], [:rest, :rest], [:key, :state], [:key, :limit], [:key, :tags], [:key, :full], [:keyreq, :title], [:keyrest, :more], [:block, :block]]
[:id, :from, :rest]
[:state, :limit, :tags, :full, :title]
{from: 1, state: "open", limit: "20", tags: [], full: false}
`)
}

func TestReflectLeavesOutADefaultThatReadsAParameter(t *testing.T) {
	assert.Equals(t, runScript(t, `
class Range2
  def span(from, to = from + 1, step: 1) = nil
end
p Cameo::Reflect.on_method(Range2, "span").defaults
`), "{step: 1}\n")
}

func TestReflectLeavesOutADefaultThatCallsAMethodOfTheReceiver(t *testing.T) {
	assert.Equals(t, runScript(t, `
class Todo
  def default_state = "open"
  def list(state: default_state, limit: 10) = nil
end
p Cameo::Reflect.on_method(Todo, :list).defaults
`), "{limit: 10}\n")
}

func TestReflectSeesInheritedMethodsAndRefusesTheOthers(t *testing.T) {
	assert.Equals(t, runScript(t, `
class Base
  def run(n: 1) = n
end
class Child < Base
end
p Cameo::Reflect.on_method(Child, :run).owner
[:missing, :to_s].each do |name|
  Cameo::Reflect.on_method(Child, name)
rescue NameError, ArgumentError => e
  puts "#{e.class}: #{e.message}"
end
`), `Base
NameError: undefined method 'missing' for class 'Child'
ArgumentError: Child#to_s is not a method a script defined
`)
}

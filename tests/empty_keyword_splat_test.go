package tests

import (
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
)

// An empty Hash splatted as keywords passes nothing, in every form of
// call, as in Ruby.
func TestAnEmptyKeywordSplatPassesNoArgument(t *testing.T) {
	assert.Equals(t, runScript(t, `
class P
  def none(a, b = "d") = [a, b]
  def splat(*a) = a
  def rest(a, **k) = [a, k]
end

class Q
  def initialize(*a)
    p a
  end
end

def y = yield(1, **{})

o = P.new
e = {}
p o.none(1, **e)
p o.none(1, **{})
p o.none(*[1], **e)
p o.splat(**e)
p o.rest(1, **e)
p o.send(:none, 1, **e)
l = ->(a, b = "d") { [a, b] }
p l.call(1, **e)
p(y { |*a| a })
Q.new(**e)
p o.none(1, e)
p o.splat(**{x: 2})
`), `[1, "d"]
[1, "d"]
[1, "d"]
[]
[1, {}]
[1, "d"]
[1, "d"]
[1]
[]
[1, {}]
[{x: 2}]
`)
}

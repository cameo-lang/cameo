package erb

import (
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
)

// Compile writes each line of the template on a line of its own, so that
// an error names the template's line.
func TestCompileKeepsTheTemplatesLines(t *testing.T) {
	template := "<ul>\n  <% list.each do |x| -%>\n  <li><%= x %></li>\n  <%- end %>\n</ul> #{no} <%% <%# c\nc %>"
	code, err := Compile(template)
	assert.NoError(t, err)
	assert.Equals(t, strings.Count(code, "\n"), strings.Count(template, "\n"))
	assert.Equals(t, code, `begin __erb = HTML::Buffer.new; __erb.text("<ul>\n")`+"\n"+
		`__erb.text("  "); list.each do |x|; `+"\n"+
		`__erb.text("  <li>"); __erb.value((x)); __erb.text("</li>\n")`+"\n"+
		`end; __erb.text("\n")`+"\n"+
		`__erb.text("</ul> \#{no} <%"); __erb.text(" "); `+"\n"+
		`__erb.result end`)
}

// Script prints what an .ecameo file renders, its locals declared on the
// first line.
func TestScriptDeclaresTheLocals(t *testing.T) {
	code, err := Script("<%= a %>", []string{"a", "b"})
	assert.NoError(t, err)
	assert.Equals(t, code, `a = nil if false; b = nil if false; __erb = HTML::Buffer.new; __erb.value((a)); print(__erb.result)`)
	_, err = Script("", []string{"A"})
	assert.True(t, err != nil, "a constant name is no local")
	_, err = Compile("<%= x")
	assert.True(t, err != nil && strings.Contains(err.Error(), "no %> that ends it"), "error = %v", err)
}

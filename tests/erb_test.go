package tests

import (
	"bytes"
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

// ERB.new(template).result_with_hash renders the template with the locals
// its caller names; <%= %> escapes every value but an HTML.safe one, and a
// template's result is safe, so a method that returns one makes a part.
func TestERBEscapesEveryValueButASafeOne(t *testing.T) {
	out := runScript(t, `require "erb"
def row(p)
  ERB.new("<li><%= p['name'] %></li>\n").result_with_hash(p: p)
end
input = {"title" => "Tom & <Jerry>", "places" => [{"name" => "<img onerror='x'>"}, {"name" => "Bob's \"bar\""}]}
page = ERB.new(<<~HTML).result_with_hash(title: input["title"], places: input["places"])
  <h1><%= title %></h1>
  <%# a comment %>
  <ul>
  <% places.each do |p| -%>
    <%= row(p) -%>
  <% end -%>
  </ul>
  <% if places.size > 1 %>many<% else %>one<% end %> <%= places.size %> <%= nil %><%= :sym %> <%= 1.5 %>
  <p><%= HTML.safe("<b>bold</b>") %> <%= HTML.escape("<i>") %> <%%= x %></p>
  <script>const data = <%= HTML.json(places) %>;</script>
HTML
puts page
p page.class, page.to_s.class, page == HTML.safe(page.to_s)
puts page + "<x>" == HTML.safe(page.to_s + "&lt;x&gt;")
puts ERB::Util.html_escape("<a href='x'>")
`)
	assert.Equals(t, out, `<h1>Tom &amp; &lt;Jerry&gt;</h1>

<ul>
  <li>&lt;img onerror=&#39;x&#39;&gt;</li>
  <li>Bob&#39;s &quot;bar&quot;</li>
</ul>
many 2 sym 1.5
<p><b>bold</b> &lt;i&gt; <%= x %></p>
<script>const data = [{"name":"\u003cimg onerror='x'\u003e"},{"name":"Bob's \"bar\""}];</script>
HTML::SafeString
String
true
true
&lt;a href=&#39;x&#39;&gt;
`)
}

// A template sees only the locals it was given, not its caller's
// variables, and a value whose to_s is no text for a page raises a
// TypeError.
func TestERBSeesOnlyItsLocalsAndRefusesAnArray(t *testing.T) {
	out := runScript(t, `require "erb"
secret = "s"
begin
  ERB.new("<%= secret %>").result
rescue NameError => e
  puts e.message
end
begin
  ERB.new("<p><%= [1, 2] %></p>").result
rescue TypeError => e
  puts e.message
end
begin
  HTML.safe(1)
rescue TypeError => e
  puts e.message
end
puts ERB.new("<%= a %>").result_with_hash({"a" => 1})
puts ERB.new("a <%= 1 %>").src
`)
	assert.Equals(t, out, `undefined local variable or method 'secret' for main
<%= %> takes a String, a Symbol, a number, true, false, nil or HTML.safe(text), not Array
HTML.safe takes a String, not Integer
1
begin __erb = HTML::Buffer.new; __erb.text("a "); __erb.value((1)); __erb.result end
`)
}

// An .ecameo file is a template: LoadTemplateFromString runs it with the
// host's locals, and an error names the template's line.
func TestATemplateRendersWithTheHostsLocals(t *testing.T) {
	var out bytes.Buffer
	src := "<h1><%= title %></h1>\n<% places.each do |p| -%>\n<li><%= p[\"name\"] %></li>\n<% end -%>\n"
	locals := map[string]any{"title": "a<b", "places": []any{map[string]any{"name": "<x>"}}}
	p, err := cameo.LoadTemplateFromString("page.ecameo", src, locals, cameoio.Streams(&out, &out))
	assert.NoError(t, err)
	assert.NoError(t, p.Run())
	assert.Equals(t, out.String(), "<h1>a&lt;b</h1>\n<li>&lt;x&gt;</li>\n")

	p, err = cameo.LoadTemplateFromString("page.ecameo", "<h1>\n<%= title %>\n<%= nope %>\n", map[string]any{"title": "t"}, cameoio.Streams(&out, &out))
	assert.NoError(t, err)
	err = p.Run()
	assert.True(t, err != nil && strings.Contains(err.Error(), "page.ecameo:3: undefined local variable or method 'nope'"), "error = %v", err)

	_, err = cameo.LoadTemplateFromString("page.ecameo", "<%= 1", nil, cameoio.Streams(&out, &out))
	assert.True(t, err != nil && strings.Contains(err.Error(), "no %> that ends it"), "error = %v", err)
	_, err = cameo.LoadTemplateFromString("page.ecameo", "", map[string]any{"Title": 1}, cameoio.Streams(&out, &out))
	assert.True(t, err != nil && strings.Contains(err.Error(), `"Title" is not the name of a local variable`), "error = %v", err)
}

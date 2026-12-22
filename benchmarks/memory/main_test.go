package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

// miniApp is what translate.rb writes for an app of one model, one
// controller and one resource, without boot.cameo.
const miniApp = `
INFLECTIONS = Minirails::Inflector.rules([
  [:plural, /$/, "s"], [:singular, /s$/i, ""], [:irregular, "person", "people"], [:uncountable, "sheep"],
])

class Post < Minirails::Model::Base
  belongs_to :author, :optional => true
  has_many :comments, :dependent => :destroy
  validates :title, :presence => true, :length => { :maximum => 80 }
  after_save :notify
  define_enum :state, [:draft, :live]
end

class PostsController < Minirails::Controller::Base
  before_action :set_post, :only => [:show]
end

p Minirails::Inflector.singularize(INFLECTIONS, "people"), Minirails::Inflector.pluralize(INFLECTIONS, "sheep")
puts Post._reflections.values.map { |r| "#{r.macro} #{r.class_name} #{r.foreign_key}" }
puts Post._validators.map { |v| "#{v.kind} #{v.attributes} #{v.options}" }
p Post._callbacks.transform_values(&:size), Post.defined_scopes.keys, Post.enums
p PostsController._callbacks.map(&:filter), Minirails::Model::Base._reflections

mapper = Minirails::Routing::Mapper.new(singularize: lambda { |word| Minirails::Inflector.singularize(INFLECTIONS, word) })
routes = [
  mapper.namespace(:admin) { |r| [r.resources(:posts, :only => [:show])] },
  mapper.resources(:posts, :only => [:index]) { |r| [r.resources(:comments, :only => [:index])] },
].flatten(1)
puts routes.map { |(route, path)| "#{route.name} #{route.path} #{route.controller} #{path.match?("/admin/posts/7.json")}" }
`

const yaml = `# a comment
en:
  "null": ~
  yes_text: 'it''s'   
  count: 1_000
  names: [Sun, ~, "a, b"]
  list:
  - :year
  - "tab\tx"
  plain: a b   # a comment
  body: |-
    one

    two
  empty: {}
`

func TestMinirailsBootsAnApp(t *testing.T) {
	assert.Equals(t, runWithMinirails(t, miniApp), `"person"
"sheep"
belongs_to Author author_id
has_many Comment post_id
presence ["title"] {}
length ["title"] {"maximum" => 80}
{destroy: 1, validation: 1, save: 1}
[:draft, :live]
{state: {"draft" => 0, "live" => 1}}
["set_post"]
{}
admin_post /admin/posts/:id(.:format) admin/posts true
posts /posts(.:format) posts false
post_comments /posts/:post_id/comments(.:format) comments false
`)
}

func TestMinirailsReadsLocaleYAML(t *testing.T) {
	script := "SOURCE = <<'YAML'\n" + yaml + "YAML\np Minirails::I18n.symbolize(Minirails::YAML.parse(SOURCE))\n" +
		"begin\n  Minirails::YAML.parse(\"a:\\n  b: 1\\n    c: 2\", \"x.yml\")\nrescue Minirails::YAML::ParseError => e\n  puts e.message\nend\n"
	assert.Equals(t, runWithMinirails(t, script),
		`{en: {null: nil, yes_text: "it's", count: 1000, names: ["Sun", nil, "a, b"], list: [:year, "tab\tx"], plain: "a b", body: "one\n\ntwo", empty: {}}}`+
			"\nx.yml:3: bad indentation\n")
}

func runWithMinirails(t *testing.T, script string) string {
	t.Helper()
	framework, err := os.ReadFile("minirails.cameo")
	assert.NoError(t, err)
	var out bytes.Buffer
	prog, err := cameo.LoadFromString("app.cameo", string(framework)+script, cameoio.Streams(&out, &out))
	assert.NoError(t, err)
	assert.NoError(t, prog.Run())
	return out.String()
}

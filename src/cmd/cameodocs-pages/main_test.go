package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
)

// The pages that package cameodocs embeds are what this command writes
// from the site's pages, one for each. After a change to a page of
// doc/gh_pages/compatibility, run
//
//	go run ./src/cmd/cameodocs-pages doc/gh_pages/compatibility src/cameodocs/codes
func TestTheEmbeddedPagesAreCurrent(t *testing.T) {
	const site, embedded = "../../../doc/gh_pages/compatibility", "../../cameodocs/codes"
	to := t.TempDir()
	assert.NoError(t, write(site, to))
	written, err := filepath.Glob(filepath.Join(to, "*.md"))
	assert.NoError(t, err)
	assert.True(t, len(written) > 20, "the command wrote %d pages", len(written))
	for _, file := range written {
		want, err := os.ReadFile(file)
		assert.NoError(t, err)
		got, err := os.ReadFile(filepath.Join(embedded, filepath.Base(file)))
		assert.NoError(t, err, "run cameodocs-pages: %s is not embedded", filepath.Base(file))
		assert.True(t, string(got) == string(want), "run cameodocs-pages: %s differs from the site's page", filepath.Base(file))
	}
	committed, err := filepath.Glob(filepath.Join(embedded, "*.md"))
	assert.NoError(t, err)
	assert.Equals(t, len(committed), len(written), "src/cameodocs/codes holds a page the site does not have")
}

func TestMarkdownOfAPage(t *testing.T) {
	text, err := Markdown(`<main>
<p class="crumbs"><a href="../compatibility.html">Compatibility</a> › x</p>
<h1>x — an example</h1>
<p class="lead">A <a href="y.html">link</a> and
  <code>a &lt;&lt; 1</code>.</p>
<h2 id="refused">What cameo refuses</h2>
<pre class="cameo rejected"><code>a &lt;&lt; 1</code></pre>
<pre class="output error"><code>no</code></pre>
<pre class="cameo"><code>p 1</code></pre>
<pre class="output"><code>1</code></pre>
<p class="more">More.</p>
</main>`)
	assert.NoError(t, err)
	assert.Equals(t, text, strings.Join([]string{
		"# x — an example", "A link and `a << 1`.", "## What cameo refuses",
		"cameo refuses:\n\n```ruby\na << 1\n```", "It fails with:\n\n```text\nno\n```",
		"```ruby\np 1\n```", "It prints:\n\n```text\n1\n```",
	}, "\n\n")+"\n")

	_, err = Markdown("<p>no main</p>")
	assert.True(t, err != nil, "a page without <main> is no error")
}

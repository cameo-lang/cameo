package cameodocs

import (
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/syntax"
)

func TestTextReturnsATopicOrThePageOfACode(t *testing.T) {
	rules, err := Text("rules")
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(rules, "# What to leave out of Ruby"), "the topic rules starts with %q", rules[:40])

	mut, err := Code("mut")
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(mut, "# mut — mutation\n"), "the page of mut starts with %q", mut[:20])
	for _, want := range []string{"## What cameo refuses", "## Why", "## What to write instead", "```ruby\nnames = [\"carol\", \"alice\", \"bob\"]\nnames.sort!\n```"} {
		assert.Contains(t, mut, want)
	}

	_, err = Text("mut")
	assert.True(t, err != nil && strings.Contains(err.Error(), "the topics are overview, rules, "), "the error of an unknown topic is %v", err)
	_, err = Code("rules")
	assert.True(t, err != nil && strings.Contains(err.Error(), "the codes are attr, bin, "), "the error of an unknown code is %v", err)

	// io is a topic and a code: each function returns its own text.
	topic, _ := Text("io")
	page, _ := Code("io")
	assert.True(t, topic != page && strings.HasPrefix(page, "# io — I/O\n"), "Text and Code return the same text for io")
}

// The overview names every topic and every code, and tells the reader to
// ask this documentation for them: a host has no cameo command.
func TestTheOverviewListsTheTopicsAndTheCodes(t *testing.T) {
	overview, err := Text("")
	assert.NoError(t, err)
	for _, topic := range Topics()[1:] {
		assert.Contains(t, overview, "- `"+topic.Name+"`: "+topic.Summary)
	}
	for _, code := range Codes() {
		assert.True(t, code.Summary != "", "the code %s has no summary", code.Name)
		assert.Contains(t, overview, "- `"+code.Name+"`: "+code.Summary)
	}
	assert.Contains(t, overview, "ask for\na topic by its name and for a page by its code")
	assert.False(t, strings.Contains(overview, "agent-docs"), "the overview names the cameo command")
}

// Every code the checker refuses with has a page, and no page is HTML.
func TestEveryCodeOfTheCheckerHasAPage(t *testing.T) {
	for _, code := range syntax.Codes {
		text, err := Code(code)
		assert.NoError(t, err, "the code %s has no page", code)
		assert.False(t, strings.Contains(text, "</"), "the page of %s holds HTML", code)
	}
}

// Package cameodocs is cameo's documentation for a program that embeds
// cameo and has models write scripts for it. The program reads everything
// from this package, which the cameo module carries: it needs neither the
// cameo command nor the network.
//
// The documentation has two parts. The topics are the guide for models
// that write cameo (package agentdocs): the rules, classes, collections
// and so on. The pages of the codes say, for each thing cameo leaves out
// of Ruby on purpose, what it refuses, why, and what to write instead; an
// error that ends with "(see https://15b.it/<code>)" names its code.
//
//	text, err := cameodocs.Text("")         // the overview, the topics and the codes
//	text, err = cameodocs.Text("rules")     // a topic
//	text, err = cameodocs.Code("mut")       // the page of a code
//
// A topic and a code can have the same name, as io has, so each has its own
// function.
//
//	for _, t := range cameodocs.Topics() { fmt.Println(t.Name, t.Summary) }
//	for _, c := range cameodocs.Codes() { fmt.Println(c.Name, c.Summary) }
package cameodocs

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/cameo-lang/cameo/src/agentdocs"
)

// codes holds the page of each code as Markdown, codes/<code>.md. The
// command cameodocs-pages writes them from the pages of the site,
// doc/gh_pages/compatibility/<code>.html.
//
//go:embed codes/*.md
var codes embed.FS

// An Entry is a topic or the page of a code: Name is what Text or Code
// takes, and Summary what the entry is about, in a line.
type Entry struct {
	Name, Summary string
}

// Topics lists the topics of the guide for models, the overview first.
func Topics() []Entry {
	topics := agentdocs.Topics()
	entries := make([]Entry, len(topics))
	for i, t := range topics {
		entries[i] = Entry{Name: t.Name, Summary: t.Summary}
	}
	return entries
}

// Codes lists the codes that have a page, sorted by name. The summary of a
// code is the title of its page, such as "mutation" for mut.
func Codes() []Entry {
	files, err := fs.Glob(codes, "codes/*.md")
	if err != nil {
		panic("cameodocs: " + err.Error())
	}
	entries := make([]Entry, len(files))
	for i, file := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(file, "codes/"), ".md")
		title, _, _ := strings.Cut(page(name), "\n")
		_, summary, _ := strings.Cut(title, " — ")
		entries[i] = Entry{Name: name, Summary: summary}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries
}

// Text returns the Markdown of the topic name. For "" it returns the
// overview, followed by the list of the topics and the list of the codes.
// A name that is no topic is an error that lists the topics.
func Text(name string) (string, error) {
	if name == "" {
		return overview(), nil
	}
	for _, t := range Topics() {
		if t.Name == name {
			return agentdocs.Text(name)
		}
	}
	return "", fmt.Errorf("no topic %q: the topics are %s", name, names(Topics()))
}

// Code returns the Markdown of the page of code: what cameo refuses, why,
// and what to write instead. A code without a page is an error that lists
// the codes.
func Code(code string) (string, error) {
	for _, c := range Codes() {
		if c.Name == code {
			return page(code), nil
		}
	}
	return "", fmt.Errorf("no code %q: the codes are %s", code, names(Codes()))
}

// overview is the overview with the lists of the topics and of the codes.
func overview() string {
	var b strings.Builder
	b.WriteString(agentdocs.Overview())
	b.WriteString("\n## Codes\n\n")
	b.WriteString("An error about something cameo leaves out of Ruby ends with its code, as in\n")
	b.WriteString("`(see https://15b.it/mut)`. The page of a code says what cameo refuses, why,\n")
	b.WriteString("and what to write instead.\n\n")
	for _, c := range Codes() {
		fmt.Fprintf(&b, "- `%s`: %s\n", c.Name, c.Summary)
	}
	b.WriteString("\nThis documentation holds every topic and the page of every code: ask for\na topic by its name and for a page by its code.\n")
	return b.String()
}

// page returns the page of code; Codes lists the codes that have one.
func page(code string) string {
	data, err := codes.ReadFile("codes/" + code + ".md")
	if err != nil {
		panic(fmt.Sprintf("cameodocs: the code %s has no page: %v", code, err))
	}
	return string(data)
}

// names returns the names of entries, separated by commas.
func names(entries []Entry) string {
	list := make([]string, len(entries))
	for i, e := range entries {
		list[i] = e.Name
	}
	return strings.Join(list, ", ")
}

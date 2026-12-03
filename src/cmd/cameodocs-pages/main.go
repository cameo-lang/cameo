// Command cameodocs-pages writes the pages of the compatibility codes as
// Markdown, for package cameodocs to embed:
//
//	cameodocs-pages doc/gh_pages/compatibility src/cameodocs/codes
//
// It reads each <code>.html of the first directory and writes <code>.md
// into the second. The site's pages are the source: a test fails when a
// committed .md is not what this command writes.
package main

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: cameodocs-pages <directory of the .html pages> <directory for the .md pages>")
		os.Exit(2)
	}
	if err := write(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "cameodocs-pages:", err)
		os.Exit(1)
	}
}

// write writes <code>.md into to for each <code>.html of from.
func write(from, to string) error {
	pages, err := filepath.Glob(filepath.Join(from, "*.html"))
	if err != nil {
		return err
	}
	if len(pages) == 0 {
		return fmt.Errorf("%s has no .html pages", from)
	}
	for _, page := range pages {
		source, err := os.ReadFile(page)
		if err != nil {
			return err
		}
		text, err := Markdown(string(source))
		if err != nil {
			return fmt.Errorf("%s: %w", page, err)
		}
		name := strings.TrimSuffix(filepath.Base(page), ".html") + ".md"
		if err := os.WriteFile(filepath.Join(to, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

var (
	mainPart = regexp.MustCompile(`(?s)<main>(.*)</main>`)
	// block matches the elements a page is made of: a heading, a paragraph
	// or a sample. Go's regexp has no backreference, so the closing tag is
	// any of the four; the pages do not nest them.
	block  = regexp.MustCompile(`(?s)<(h1|h2|pre|p)(\s[^>]*)?>(.*?)</(?:h1|h2|pre|p)>`)
	code   = regexp.MustCompile(`(?s)<code>(.*?)</code>`)
	tag    = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces = regexp.MustCompile(`\s+`)
)

// Markdown returns the page of a compatibility code, the site's HTML, as
// Markdown: the title, the paragraphs and the samples. It leaves out the
// breadcrumbs and the closing paragraph, which only link other pages, and
// writes a link as its text, so a reader without the site lacks nothing.
// A sample that cameo refuses is introduced by "cameo refuses:", and what a
// sample prints by "It prints:" or "It fails with:".
func Markdown(page string) (string, error) {
	m := mainPart.FindStringSubmatch(page)
	if m == nil {
		return "", fmt.Errorf("the page has no <main>")
	}
	var parts []string
	for _, b := range block.FindAllStringSubmatch(m[1], -1) {
		name, attrs, body := b[1], b[2], b[3]
		switch {
		case name == "h1":
			parts = append(parts, "# "+inline(body))
		case name == "h2":
			parts = append(parts, "## "+inline(body))
		case name == "p" && (strings.Contains(attrs, `"crumbs"`) || strings.Contains(attrs, `"more"`)):
		case name == "p":
			parts = append(parts, inline(body))
		case strings.Contains(attrs, "output error"):
			parts = append(parts, "It fails with:\n\n"+fenced("text", body))
		case strings.Contains(attrs, "output"):
			parts = append(parts, "It prints:\n\n"+fenced("text", body))
		case strings.Contains(attrs, "rejected"):
			parts = append(parts, "cameo refuses:\n\n"+fenced("ruby", body))
		default:
			parts = append(parts, fenced("ruby", body))
		}
	}
	if len(parts) == 0 || !strings.HasPrefix(parts[0], "# ") {
		return "", fmt.Errorf("the page does not start with a title")
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}

// inline returns the text of a heading or a paragraph: its code in
// backticks, its other tags removed, and its white space as single spaces.
func inline(body string) string {
	body = code.ReplaceAllStringFunc(body, func(c string) string {
		text := html.UnescapeString(code.FindStringSubmatch(c)[1])
		if strings.Contains(text, "`") {
			return "`` " + html.EscapeString(text) + " ``"
		}
		return "`" + html.EscapeString(text) + "`"
	})
	return strings.TrimSpace(spaces.ReplaceAllString(html.UnescapeString(tag.ReplaceAllString(body, "")), " "))
}

// fenced returns the text of a sample as a fenced block of the language.
func fenced(language, body string) string {
	text := strings.Trim(html.UnescapeString(tag.ReplaceAllString(body, "")), "\n")
	return "```" + language + "\n" + text + "\n```"
}

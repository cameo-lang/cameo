// Package erb is cameo's ERB: templates whose <%= %> escapes for HTML.
//
// A template is compiled into cameo before it runs, and the same code runs
// on CRuby with a small runtime (HTML::Buffer):
//
//	page = ERB.new(<<~HTML).result_with_hash(title: input["title"], places: input["places"])
//	  <h1><%= title %></h1>
//	  <% places.each do |p| %>
//	    <li><%= p["name"] %></li>
//	  <% end %>
//	HTML
//
// <%= value %> writes value HTML-escaped, unless it is an HTML::SafeString:
// HTML.safe(text), HTML.escape(value), HTML.json(data), or a template's
// own result. <% code %> runs code, <%# ... %> is a comment, <%% writes
// <%, <%- drops the blanks before it on its line, and -%> the newline
// after it. A template is ERB only: #{...} in it is text.
//
// A template is a whole String. ERB.new(template).result_with_hash(locals)
// renders it with the locals its caller gives it: the caller takes its
// values apart, and the template reads them by name. An .ecameo file is a
// template too (Script), whose locals the host binds. Each line of a
// template compiles to one line, so an error names the line it is on.
//
// Where Ruby's ERB writes <%= %> as it is, this one escapes it: the code
// that writes a page has to mark markup as safe, not remember to escape.
package erb

import (
	"fmt"
	"regexp"
	"strings"
)

// compile returns code that writes template to the HTML::Buffer in the
// variable v, a line of code for each line of the template.
func compile(template, v string) (string, error) {
	var out strings.Builder
	text := func(s string) {
		for s != "" {
			seg, nl := s, ""
			if k := strings.IndexByte(s, '\n'); k >= 0 {
				seg, nl, s = s[:k+1], "\n", s[k+1:]
			} else {
				s = ""
			}
			out.WriteString(v + ".text(" + rubyString(seg) + ")" + nl)
			if nl == "" {
				out.WriteString("; ")
			}
		}
	}
	for template != "" {
		at := strings.Index(template, "<%")
		if at < 0 {
			text(template)
			break
		}
		if strings.HasPrefix(template[at:], "<%%") {
			text(template[:at] + "<%")
			template = template[at+3:]
			continue
		}
		before := template[:at]
		tag := template[at+2:]
		trimLeft := strings.HasPrefix(tag, "-")
		if trimLeft {
			tag = tag[1:]
			// <%- drops the blanks before it on its line.
			if k := strings.LastIndexByte(before, '\n'); strings.TrimLeft(before[k+1:], " \t") == "" {
				before = before[:k+1]
			}
		}
		text(before)
		end := strings.Index(tag, "%>")
		if end < 0 {
			return "", fmt.Errorf("the ERB template has a <%% with no %%> that ends it")
		}
		body, after := tag[:end], tag[end+2:]
		trimRight := strings.HasSuffix(body, "-")
		if trimRight {
			body = body[:len(body)-1]
		}
		switch {
		case strings.HasPrefix(body, "#"):
			out.WriteString(strings.Repeat("\n", strings.Count(body, "\n")))
		case strings.HasPrefix(body, "="):
			out.WriteString(v + ".value((" + strings.TrimSpace(body[1:]) + ")); ")
			out.WriteString(strings.Repeat("\n", strings.Count(body, "\n")))
		default:
			out.WriteString(strings.TrimSpace(body) + "; ")
			out.WriteString(strings.Repeat("\n", strings.Count(body, "\n")))
		}
		// -%> drops the newline after it; the line of Ruby stays.
		if trimRight && strings.HasPrefix(after, "\n") {
			after = after[1:]
			out.WriteString("\n")
		}
		template = after
	}
	return out.String(), nil
}

// rubyString returns s as a String literal in double quotes, with no
// interpolation. It scans bytes against rubyEscaped and copies the runs
// between them, which is about twice as fast as a loop over runes on a
// line of HTML, and as fast as a strings.Replacer.
func rubyString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/8 + 2)
	b.WriteByte('"')
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !rubyEscaped[c] {
			continue
		}
		b.WriteString(s[start:i])
		switch c {
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
		start = i + 1
	}
	b.WriteString(s[start:])
	b.WriteByte('"')
	return b.String()
}

// rubyEscaped holds the bytes rubyString escapes: " \ # and the control
// characters newline, carriage return and tab. Each is ASCII, so a byte
// of a multibyte character is never one of them.
var rubyEscaped = [256]bool{'"': true, '\\': true, '#': true, '\n': true, '\r': true, '\t': true}

// Compile returns template as an expression that renders it to an
// HTML::SafeString, each line of template on a line of its own.
func Compile(template string) (string, error) {
	code, err := compile(template, "__erb")
	if err != nil {
		return "", err
	}
	sep := ""
	if code != "" && !strings.HasSuffix(code, "\n") && !strings.HasSuffix(code, "; ") {
		sep = "; "
	}
	return "begin __erb = HTML::Buffer.new; " + code + sep + "__erb.result end", nil
}

// Script returns the source of an .ecameo file, a template, as a script
// that prints what it renders, on the template's lines: locals are the
// names the host binds before it runs, which the template reads as
// variables.
func Script(template string, locals []string) (string, error) {
	code, err := compile(template, "__erb")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, name := range locals {
		if !LocalName(name) {
			return "", fmt.Errorf("%q is not the name of a local variable", name)
		}
		b.WriteString(name + " = nil if false; ")
	}
	sep := ""
	if code != "" && !strings.HasSuffix(code, "\n") && !strings.HasSuffix(code, "; ") {
		sep = "; "
	}
	return b.String() + "__erb = HTML::Buffer.new; " + code + sep + "print(__erb.result)", nil
}

// LocalName returns whether name is the name of a local variable.
func LocalName(name string) bool { return localName.MatchString(name) }

var localName = regexp.MustCompile(`^[a-z_][A-Za-z0-9_]*$`)

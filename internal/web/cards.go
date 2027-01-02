package web

import (
	"bytes"
	"strconv"
	"strings"
)

// labelTables writes in each cell the title of its column, so that the style
// sheet can show a row as a card on a phone. Done on the finished page: every
// table gets it, those of the extensions too, and no template repeats its
// titles. Tables of figures and of logs keep their own layout.
//
// page comes from html/template: a "<" or ">" of the data is always escaped,
// so each one here belongs to a tag.
func labelTables(page []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(page) + len(page)/8)
	for {
		start := bytes.Index(page, []byte("<table "))
		if start < 0 {
			break
		}
		length := bytes.Index(page[start:], []byte("</table>"))
		if length < 0 {
			break
		}
		out.Write(page[:start])
		labelTable(&out, page[start:start+length])
		page = page[start+length:]
	}
	out.Write(page)
	return out.Bytes()
}

func labelTable(out *bytes.Buffer, table []byte) {
	const plain = `<table class="table`
	head, body, ok := bytes.Cut(table, []byte("</thead>"))
	open, _, _ := bytes.Cut(table, []byte(">"))
	if !bytes.HasPrefix(table, []byte(plain)) || bytes.Contains(open, []byte("table-num")) || bytes.Contains(open, []byte("log-table")) || bytes.Contains(open, []byte("table-cards")) {
		out.Write(table)
		return
	}
	if !ok { // no titles: the cells follow each other
		out.WriteString(plain + " table-cards")
		out.Write(table[len(plain):])
		return
	}
	titles := columnTitles(head)
	first := 1 // the first cell is the title of the card
	if bytes.Contains(open, []byte("table-form")) {
		first = 0 // there, it is a field like the others
	}
	out.WriteString(plain + " table-cards")
	out.Write(head[len(plain):])
	out.WriteString("</thead>")
	column := 0
	for len(body) > 0 {
		at := bytes.IndexByte(body, '<')
		if at < 0 {
			break
		}
		end := bytes.IndexByte(body[at:], '>')
		if end < 0 {
			break
		}
		out.Write(body[:at])
		tag := body[at : at+end]
		body = body[at+end:] // starts with the ">"
		out.Write(tag)
		switch name := tagName(tag); name {
		case "tr":
			column = 0
		case "td", "th":
			span := spanOf(tag)
			if name == "td" && span == 1 && column >= first && column < len(titles) && titles[column] != "" && !bytes.Contains(tag, []byte("data-label")) {
				out.WriteString(` data-label="` + titles[column] + `"`)
			}
			column += span
		}
	}
	out.Write(body)
}

// columnTitles reads the last row of a head. A title only for screen readers
// counts as none: the cell speaks for itself.
func columnTitles(head []byte) (titles []string) {
	if i := bytes.LastIndex(head, []byte("<tr")); i >= 0 {
		head = head[i:]
	}
	for _, cell := range bytes.Split(head, []byte("<th"))[1:] {
		tag, rest, _ := bytes.Cut(cell, []byte(">"))
		rest, _, _ = bytes.Cut(rest, []byte("</th>"))
		title := ""
		if !bytes.Contains(rest, []byte("sr-only")) {
			title = textOf(rest)
		}
		for range spanOf(tag) {
			titles = append(titles, title)
		}
	}
	return titles
}

// textOf drops the tags. What is left is already escaped, but for quotes
// written in a template.
func textOf(b []byte) string {
	var text strings.Builder
	for len(b) > 0 {
		before, after, found := bytes.Cut(b, []byte("<"))
		text.Write(before)
		if !found {
			break
		}
		_, b, _ = bytes.Cut(after, []byte(">"))
	}
	return strings.ReplaceAll(strings.Join(strings.Fields(text.String()), " "), `"`, "&#34;")
}

func tagName(tag []byte) string {
	name := tag[1:]
	if i := bytes.IndexAny(name, " \t\r\n"); i >= 0 {
		name = name[:i]
	}
	return string(name)
}

func spanOf(tag []byte) int {
	_, after, ok := bytes.Cut(tag, []byte(`colspan="`))
	if !ok {
		return 1
	}
	value, _, _ := bytes.Cut(after, []byte(`"`))
	n, err := strconv.Atoi(string(value))
	if err != nil || n < 1 || n > 100 {
		return 1
	}
	return n
}

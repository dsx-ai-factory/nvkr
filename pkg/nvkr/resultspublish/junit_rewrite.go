// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// maxSummaryBytes bounds a failure's message attribute. TestGrid keeps 140 bytes
// of a failure message, so a summary is shorter than that.
const maxSummaryBytes = 139

// summaryEllipsis ends a summary that was cut short.
const summaryEllipsis = "..."

// rewriteJUnitReport makes one deterministic rewrite of a well-formed JUnit report
// for TestGrid (ADR-35 section 6). In each test case whose failure or error says
// more than one short line, the element's message attribute becomes a one-line
// summary shorter than 140 bytes, its body is emptied, and its full text moves to
// the test case's system-err, after the failure texts of the same case and before
// any system-err the case already had, which it replaces. Every other test case,
// and everything outside test cases, keeps its tokens, and a report with nothing
// to rewrite is returned as its own bytes. The report must already
// have been read with the junit-xml/v1 rules: a document the decoder refuses is
// an error, never a partial rewrite.
func rewriteJUnitReport(raw []byte) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))))
	var out bytes.Buffer
	var testcase []xml.Token
	// open holds the names of the elements not yet closed. RawToken keeps prefixes
	// as written but does not check that an end matches its start, so this does.
	var open []xml.Name
	depth, changed := 0, false
	for {
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		token = xml.CopyToken(token)
		switch t := token.(type) {
		case xml.StartElement:
			open = append(open, t.Name)
		case xml.EndElement:
			if len(open) == 0 || open[len(open)-1] != t.Name {
				return nil, errors.New("an end element does not match its start")
			}
			open = open[:len(open)-1]
		}
		switch t := token.(type) {
		case xml.StartElement:
			if testcase == nil && t.Name.Space == "" && t.Name.Local == "testcase" {
				testcase, depth = []xml.Token{t}, 1
				continue
			}
			if testcase != nil {
				depth++
			}
		case xml.EndElement:
			if testcase != nil {
				depth--
				if depth == 0 {
					testcase = append(testcase, t)
					rewritten, caseChanged := rewriteTestcase(testcase)
					changed = changed || caseChanged
					if err := writeTokens(&out, rewritten); err != nil {
						return nil, err
					}
					testcase = nil
					continue
				}
			}
		}
		if testcase != nil {
			testcase = append(testcase, token)
			continue
		}
		if err := writeTokens(&out, []xml.Token{token}); err != nil {
			return nil, err
		}
	}
	if len(open) != 0 {
		return nil, errors.New("an element is not closed")
	}
	if !changed {
		return raw, nil
	}
	return out.Bytes(), nil
}

// rewriteTestcase takes a test case's tokens, its start and end elements
// included, and returns them rewritten and whether anything changed. A case whose
// failures and errors already fit in their summaries is returned unchanged.
func rewriteTestcase(tokens []xml.Token) (rewritten []xml.Token, changed bool) {
	type child struct{ start, end int }
	var failures, systemErrs []child
	for i, depth := 1, 0; i < len(tokens)-1; i++ {
		switch t := tokens[i].(type) {
		case xml.StartElement:
			if depth == 0 {
				end := matchingEnd(tokens, i)
				switch {
				case t.Name.Space == "" && (t.Name.Local == "failure" || t.Name.Local == "error"):
					failures = append(failures, child{i, end})
				case t.Name.Space == "" && t.Name.Local == "system-err":
					systemErrs = append(systemErrs, child{i, end})
				}
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	var moved []string
	replaced := map[int]xml.StartElement{}
	for _, f := range failures {
		start := tokens[f.start].(xml.StartElement)
		message, _ := attrValue(start, "message")
		body := innerText(tokens[f.start+1 : f.end])
		full := failureText(message, body)
		// The message is the author's own short line, so it leads the summary.
		summary := summarize(message)
		if summary == "" {
			summary = summarize(body)
		}
		// A failure whose message holds its whole text in one short line is left as it
		// is, judged on that text after trimming and with a body that only repeats it.
		shortMessage := len(message) <= maxSummaryBytes && !strings.ContainsAny(message, "\r\n")
		switch {
		case full == "" && shortMessage:
			continue
		case full == "":
			// A message of only whitespace that is long or spans lines says nothing, so it is cleared.
			replaced[f.start] = withAttr(start, "message", "")
			continue
		case shortMessage && full == strings.TrimSpace(message):
			// The message holds the whole text: the body is empty or only repeats it.
			continue
		}
		replaced[f.start] = withAttr(start, "message", summary)
		moved = append(moved, full)
	}
	if len(replaced) == 0 {
		return tokens, false
	}
	if len(moved) == 0 {
		for i, start := range replaced {
			tokens[i] = start
		}
		return tokens, true
	}
	for _, s := range systemErrs {
		if text := innerText(tokens[s.start+1 : s.end]); text != "" {
			moved = append(moved, text)
		}
	}
	// skip marks the tokens dropped: the bodies of rewritten failures and every
	// existing system-err, which the merged one replaces.
	skip := map[int]bool{}
	for _, f := range failures {
		if _, ok := replaced[f.start]; ok {
			for i := f.start + 1; i < f.end; i++ {
				skip[i] = true
			}
		}
	}
	for _, s := range systemErrs {
		for i := s.start; i <= s.end; i++ {
			skip[i] = true
		}
	}
	var out []xml.Token
	for i, token := range tokens[:len(tokens)-1] {
		if skip[i] {
			continue
		}
		if start, ok := replaced[i]; ok {
			token = start
		}
		out = append(out, token)
	}
	systemErr := xml.Name{Local: "system-err"}
	out = append(out, xml.StartElement{Name: systemErr}, xml.CharData(strings.Join(moved, "\n\n")), xml.EndElement{Name: systemErr})
	return append(out, tokens[len(tokens)-1]), true
}

// matchingEnd returns the index of the end element that closes the start element at i.
func matchingEnd(tokens []xml.Token, i int) int {
	depth := 0
	for j := i; j < len(tokens); j++ {
		switch tokens[j].(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(tokens) - 1
}

// innerText is the character data within tokens, nested elements' included,
// trimmed of the whitespace that indents it.
func innerText(tokens []xml.Token) string {
	var text strings.Builder
	for _, token := range tokens {
		if data, ok := token.(xml.CharData); ok {
			text.Write(data)
		}
	}
	return strings.TrimSpace(text.String())
}

// failureText is a failure's full text: its message and its body, the message
// left out when the body already holds it.
func failureText(message, body string) string {
	message = strings.TrimSpace(message)
	switch {
	case message == "":
		return body
	case body == "":
		return message
	case strings.Contains(body, message):
		return body
	}
	return message + "\n" + body
}

// lineEnds turns a carriage return, alone or before a line break, into a line
// break, since it ends a line as one does.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// summarize returns the first line of text that holds more than spaces, with its
// runs of whitespace collapsed, cut at a character boundary to maxSummaryBytes.
func summarize(text string) string {
	var line string
	text = lineEnds.Replace(text)
	for _, candidate := range strings.Split(text, "\n") {
		if line = strings.Join(strings.Fields(candidate), " "); line != "" {
			break
		}
	}
	if len(line) <= maxSummaryBytes {
		return line
	}
	cut := maxSummaryBytes - len(summaryEllipsis)
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + summaryEllipsis
}

func attrValue(element xml.StartElement, name string) (string, bool) {
	for _, a := range element.Attr {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value, true
		}
	}
	return "", false
}

// withAttr returns element with the named attribute set, in its place when it is
// present and last otherwise.
func withAttr(element xml.StartElement, name, value string) xml.StartElement {
	var attrs []xml.Attr
	found := false
	for _, a := range element.Attr {
		if a.Name.Space == "" && a.Name.Local == name {
			a.Value, found = value, true
		}
		attrs = append(attrs, a)
	}
	if !found {
		attrs = append(attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
	}
	element.Attr = attrs
	return element
}

// writeTokens serializes raw tokens. Names keep the prefix they were written
// with. Text keeps its line breaks, and attribute values escape theirs, so the
// bytes read back to the same tokens.
func writeTokens(out *bytes.Buffer, tokens []xml.Token) error {
	for _, token := range tokens {
		switch t := token.(type) {
		case xml.StartElement:
			out.WriteString("<" + qualifiedName(t.Name))
			for _, a := range t.Attr {
				out.WriteString(" " + qualifiedName(a.Name) + `="` + escapeAttr(a.Value) + `"`)
			}
			out.WriteString(">")
		case xml.EndElement:
			out.WriteString("</" + qualifiedName(t.Name) + ">")
		case xml.CharData:
			out.WriteString(escapeText(string(t)))
		case xml.Comment:
			out.WriteString("<!--" + string(t) + "-->")
		case xml.ProcInst:
			out.WriteString("<?" + t.Target)
			if len(t.Inst) > 0 {
				out.WriteString(" " + string(t.Inst))
			}
			out.WriteString("?>")
		default:
			return errors.New("a report holds a token a JUnit report does not")
		}
	}
	return nil
}

func qualifiedName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}
	return name.Space + ":" + name.Local
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#xD;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;",
		"\t", "&#x9;", "\n", "&#xA;", "\r", "&#xD;")
)

func escapeText(s string) string { return textEscaper.Replace(s) }
func escapeAttr(s string) string { return attrEscaper.Replace(s) }

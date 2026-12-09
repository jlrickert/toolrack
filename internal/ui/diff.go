package ui

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// A line-by-line diff, as the "diff" component shows it. It compares a
// tool's definition as its owner accepted it with what the server says now.

// diffLine is one row of a diff.
type diffLine struct {
	// Class is "add", "del", or empty for a line both sides share.
	Class, Old, New, Mark, Text string
}

// diffTable is the argument of the "diff" component.
type diffTable struct {
	// Label names the table for a screen reader.
	Label string
	Lines []diffLine
}

// maxDiffLines bounds the lines of each side that are compared line by
// line. Past it, the diff is everything out and everything in.
const maxDiffLines = 400

// definitionText lays a tool's definition out as lines, to compare two.
func definitionText(title, description string, schema json.RawMessage) []string {
	var lines []string
	if title != "" {
		lines = append(lines, "Title: "+title, "")
	}
	lines = append(lines, strings.Split(strings.TrimRight(description, "\n"), "\n")...)
	var pretty bytes.Buffer
	if json.Indent(&pretty, schema, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(schema)
	}
	lines = append(lines, "", "Arguments:")
	return append(lines, strings.Split(pretty.String(), "\n")...)
}

// diffLines compares two texts line by line.
func diffLines(old, new []string) []diffLine {
	var out []diffLine
	i, j := 0, 0
	del := func() {
		out = append(out, diffLine{Class: "del", Old: strconv.Itoa(i + 1), Mark: "-", Text: old[i]})
		i++
	}
	add := func() {
		out = append(out, diffLine{Class: "add", New: strconv.Itoa(j + 1), Mark: "+", Text: new[j]})
		j++
	}
	if len(old) <= maxDiffLines && len(new) <= maxDiffLines {
		// common[a][b] is the length of the longest run of lines that
		// old[a:] and new[b:] share, in order.
		common := make([][]int, len(old)+1)
		for a := range common {
			common[a] = make([]int, len(new)+1)
		}
		for a := len(old) - 1; a >= 0; a-- {
			for b := len(new) - 1; b >= 0; b-- {
				if old[a] == new[b] {
					common[a][b] = common[a+1][b+1] + 1
				} else {
					common[a][b] = max(common[a+1][b], common[a][b+1])
				}
			}
		}
		for i < len(old) && j < len(new) {
			switch {
			case old[i] == new[j]:
				out = append(out, diffLine{Old: strconv.Itoa(i + 1), New: strconv.Itoa(j + 1), Mark: " ", Text: old[i]})
				i++
				j++
			case common[i+1][j] >= common[i][j+1]:
				del()
			default:
				add()
			}
		}
	}
	for i < len(old) {
		del()
	}
	for j < len(new) {
		add()
	}
	return out
}

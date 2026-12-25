package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
)

type editTargetKey struct{}

func revisionEditSchema() map[string]any {
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer", "minimum": 1}
	edit := map[string]any{"type": "object", "properties": map[string]any{
		"type":       map[string]any{"type": "string", "enum": []string{"replace_lines", "delete_lines", "insert_before", "insert_after", "replace_text"}},
		"start_line": integer, "end_line": integer, "line": integer,
		"oldText": str, "newText": str, "new_text": str,
	}}
	return map[string]any{"type": "object", "required": []string{"path"}, "properties": map[string]any{
		"path": str, "revision": str, "oldText": str, "newText": str,
		"edits": map[string]any{"type": "array", "minItems": 1, "items": edit},
	}}
}

func fileRevision(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

type editRegion struct {
	Start     int    `json:"start_line"`
	End       int    `json:"end_line"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}

type editResult struct {
	Status           string       `json:"status"`
	Path             string       `json:"path,omitempty"`
	Revision         string       `json:"revision,omitempty"`
	Previous         string       `json:"previous_revision,omitempty"`
	Applied          int          `json:"applied"`
	Message          string       `json:"message,omitempty"`
	Added            *int         `json:"lines_added,omitempty"`
	Removed          *int         `json:"lines_removed,omitempty"`
	Diff             string       `json:"diff,omitempty"`
	DiffOmitted      bool         `json:"diff_omitted,omitempty"`
	Candidates       []editRegion `json:"candidates,omitempty"`
	Updated          []editRegion `json:"updated_regions,omitempty"`
	RegionsOmitted   bool         `json:"updated_regions_omitted,omitempty"`
	FirstChangedLine *int         `json:"firstChangedLine,omitempty"`
	Patch            string       `json:"patch,omitempty"`
}

func (r editResult) output() (chat.ToolOutput, error) {
	data, _ := json.Marshal(r)
	out := chat.ToolOutput{Text: string(data), Details: data}
	switch r.Status {
	case "success", "no_op", "already_applied":
		return out, nil
	default:
		out.StructuredError = true
		return out, fmt.Errorf("%s: %s", r.Status, r.Message)
	}
}

func (r editResult) failIO(status string, err error) (chat.ToolOutput, error) {
	if errors.Is(err, errEditRace) {
		status = "concurrent_modification"
	} else if errors.Is(err, os.ErrPermission) {
		status = "permission_denied"
	} else if status == "read_failed" && errors.Is(err, os.ErrNotExist) {
		status = "file_not_found"
	}
	r.Status, r.Message = status, err.Error()
	return r.output()
}

type editSnapshot struct {
	text    string
	offsets []int
	lines   []int // Line starts plus a final sentinel.
}

func snapshotEdit(content string) editSnapshot {
	s := editSnapshot{offsets: []int{0}, lines: []int{0}}
	var b strings.Builder
	for i := 0; i < len(content); {
		c := content[i]
		i++
		if c == '\r' && i < len(content) && content[i] == '\n' {
			c = '\n'
			i++
		}
		b.WriteByte(c)
		s.offsets = append(s.offsets, i)
		if c == '\n' {
			s.lines = append(s.lines, b.Len())
		}
	}
	s.text = b.String()
	if s.lines[len(s.lines)-1] != len(s.text) {
		s.lines = append(s.lines, len(s.text))
	}
	return s
}

func (s editSnapshot) lineAt(offset int) int {
	return min(len(s.lines)-1, sort.Search(len(s.lines), func(i int) bool { return s.lines[i] > offset }))
}

func (s editSnapshot) excerpt(original string, first, last int) []editRegion {
	total := len(s.lines) - 1
	if first < 1 || first > total {
		return nil
	}
	last = min(total, max(first, min(last, first+8)))
	text := original[s.offsets[s.lines[first-1]]:s.offsets[s.lines[last]]]
	region := editRegion{Start: first, End: last, Content: text}
	if len(text) > 1200 {
		end := 1200
		for !utf8.RuneStart(text[end]) {
			end--
		}
		region.Content = text[:end]
		region.Truncated = true
	}
	return []editRegion{region}
}

type editIssue struct {
	status, message string
	lines           []int
}

func (s editSnapshot) locate(edit map[string]json.RawMessage, hasRevision bool) (editReplacement, *editIssue) {
	bad := func(status, message string, lines ...int) (editReplacement, *editIssue) {
		return editReplacement{}, &editIssue{status, message, lines}
	}
	num := func(key string) int {
		var n int
		_ = json.Unmarshal(edit[key], &n)
		return n
	}
	typ := "replace_text"
	if edit["type"] != nil {
		for key := range edit {
			switch key {
			case "type", "line", "start_line", "end_line", "oldText", "newText", "new_text":
			default:
				return bad("invalid_arguments", "Unknown edit field: "+key)
			}
		}
		var err error
		typ, err = fullToolString(edit, "type")
		if err != nil {
			return bad("invalid_arguments", err.Error())
		}
	}
	start, end := num("start_line"), num("end_line")
	n := len(s.lines) - 1
	hasRange := edit["start_line"] != nil || edit["end_line"] != nil
	if hasRange && (start < 1 || end < start || end > n) {
		return bad("invalid_range", "Use an inclusive 1-based range within the file.", start)
	}
	if (typ != "replace_text" || hasRange || edit["type"] != nil) && !hasRevision {
		return bad("invalid_arguments", "Use revision from the latest read or edit.")
	}
	key := "new_text"
	if edit["newText"] != nil {
		if edit["new_text"] != nil {
			return bad("invalid_arguments", "Provide one replacement text field.")
		}
		key = "newText"
	}
	var newText string
	if typ != "delete_lines" || edit[key] != nil {
		var err error
		newText, err = fullToolString(edit, key)
		if err != nil || strings.ContainsRune(newText, 0) {
			return bad("invalid_arguments", "Replacement text must be a string without NUL bytes.")
		}
		newText = strings.ReplaceAll(newText, "\r\n", "\n")
	}
	if typ == "replace_text" {
		if edit["line"] != nil {
			return bad("invalid_arguments", "replace_text accepts start_line and end_line together.")
		}
		old, err := fullToolString(edit, "oldText")
		if err != nil || old == "" {
			return bad("invalid_arguments", "oldText must be a nonempty string.")
		}
		old = strings.ReplaceAll(old, "\r\n", "\n")
		lo, hi := 0, len(s.text)
		if hasRange {
			lo, hi = s.lines[start-1], s.lines[end]
		}
		var matches []int
		for pos := lo; pos < hi && len(matches) < 3; {
			i := strings.Index(s.text[pos:hi], old)
			if i < 0 {
				break
			}
			match := pos + i
			matches = append(matches, s.lineAt(match))
			if len(matches) == 1 {
				lo = match
			}
			pos = match + 1
		}
		switch len(matches) {
		case 0:
			hints := []int{start}
			if !hasRange {
				hints = s.textHints(old)
			}
			return bad("text_not_found", "Could not find the exact text. Use the current code to regenerate the edit, or read the target region.", hints...)
		case 1:
			return editReplacement{start: lo, end: lo + len(old), text: newText}, nil
		default:
			return bad("ambiguous_match", "Found multiple occurrences. Specify the intended current line range or include more exact context.", matches...)
		}
	}
	if edit["oldText"] != nil {
		return bad("invalid_arguments", "Use replace_text with a line range to require both text and location.")
	}
	switch typ {
	case "replace_lines", "delete_lines":
		if !hasRange || edit["line"] != nil {
			return bad("invalid_range", "Provide start_line and end_line for a line range.")
		}
		if typ == "delete_lines" && edit[key] != nil {
			return bad("invalid_arguments", "delete_lines does not accept replacement text.")
		}
		if newText != "" && strings.HasSuffix(s.text[:s.lines[end]], "\n") && !strings.HasSuffix(newText, "\n") {
			newText += "\n"
		}
		return editReplacement{start: s.lines[start-1], end: s.lines[end], text: newText}, nil
	case "insert_before", "insert_after":
		line := num("line")
		if hasRange || line < 1 || line > max(1, n) {
			return bad("invalid_range", "Use an existing line, or line 1 in an empty file.", line)
		}
		if n == 0 {
			return editReplacement{text: newText}, nil
		}
		at := s.lines[line-1]
		if typ == "insert_after" {
			at = s.lines[line]
		}
		if newText != "" {
			if at == len(s.text) && !strings.HasSuffix(s.text, "\n") {
				newText = "\n" + newText
			} else if !strings.HasSuffix(newText, "\n") {
				newText += "\n"
			}
		}
		return editReplacement{start: at, end: at, text: newText}, nil
	default:
		return bad("invalid_arguments", "Unknown edit type.")
	}
}

func (s editSnapshot) textHints(old string) []int {
	// A unique unchanged line is a recovery hint, never a write target.
	for _, line := range strings.Split(old, "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 8 {
			continue
		}
		pos := strings.Index(s.text, line)
		if pos >= 0 && !strings.Contains(s.text[pos+1:], line) {
			return []int{s.lineAt(pos)}
		}
	}
	return nil
}

func (s editSnapshot) originalRange(original string, change editReplacement) editReplacement {
	start, end := s.offsets[change.start], s.offsets[change.end]
	line := s.lineAt(change.start)
	if line > 0 {
		lineEnd := s.offsets[s.lines[line]]
		usesCRLF := strings.HasSuffix(original[:lineEnd], "\r\n")
		if !strings.HasSuffix(original[:lineEnd], "\n") && line > 1 {
			usesCRLF = strings.HasSuffix(original[:s.offsets[s.lines[line-1]]], "\r\n")
		}
		if usesCRLF {
			change.text = strings.ReplaceAll(change.text, "\n", "\r\n")
		}
	}
	change.start, change.end = start, end
	return change
}

// Full tool dispatch serializes tool rounds with shell. This lock also protects
// direct callers and bounds the retry cache shared across tool rounds.
type editAttempt struct{ revision, status string }

var editAttempts = map[[32]byte]editAttempt{}

func runEditTool(ctx context.Context, raw string) (chat.ToolOutput, error) {
	r := editResult{Status: "invalid_arguments"}
	obj, err := fullToolObject(raw)
	if err != nil {
		r.Message = err.Error()
		return r.output()
	}
	path, err := fullToolPathContext(ctx, obj)
	if err != nil {
		r.Message = err.Error()
		return r.output()
	}
	r.Path, _ = fullToolString(obj, "path")
	edits, err := parsePiEditArguments(obj)
	if err != nil || len(edits) == 0 {
		r.Message = "Provide at least one edit."
		return r.output()
	}
	var expected string
	if obj["revision"] != nil {
		expected, err = fullToolString(obj, "revision")
		if _, decodeErr := hex.DecodeString(expected); err != nil || decodeErr != nil || len(expected) != 64 {
			r.Message = "revision must be the 64-character SHA-256 from read or edit."
			return r.output()
		}
		expected = strings.ToLower(expected)
	}
	fullMutationMu.Lock()
	defer fullMutationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return r.failIO("read_failed", err)
	}
	if approved, ok := ctx.Value(editTargetKey{}).(string); ok && approved != target {
		r.Status, r.Message = "concurrent_modification", "Path changed after authorization. Retry from a fresh read."
		return r.output()
	}
	data, st, err := readEditFile(target)
	if err != nil {
		return r.failIO("read_failed", err)
	}
	r.Revision = fileRevision(data)
	if !utf8.ValidString(data) || strings.ContainsRune(data, 0) {
		r.Message = "edit requires a UTF-8 text file."
		return r.output()
	}
	bom := ""
	original := data
	if strings.HasPrefix(original, "\ufeff") {
		bom, original = "\ufeff", original[len("\ufeff"):]
	}
	s := snapshotEdit(original)
	identity, _ := json.Marshal(edits)
	key := sha256.Sum256([]byte(target + "\x00" + expected + "\x00" + string(identity)))
	last := editAttempts[key]
	finish := func() (chat.ToolOutput, error) {
		if last.revision == r.Revision && last.status == r.Status && r.Status != "success" && r.Status != "already_applied" {
			r.Message += " This request already made no progress on this revision. Change the edit or read the relevant lines."
		}
		if len(editAttempts) >= 128 {
			clear(editAttempts)
		}
		if r.Status != "already_applied" {
			editAttempts[key] = editAttempt{r.Revision, r.Status}
		}
		return r.output()
	}
	if expected != "" && expected != r.Revision {
		if last.status == "success" && last.revision == r.Revision {
			r.Status, r.Message = "already_applied", "The current bytes match the recorded result of this exact edit."
		} else {
			r.Status, r.Message = "revision_mismatch", "File changed. Regenerate edits using this revision and current lines."
		}
		for _, edit := range edits[:min(3, len(edits))] {
			var line int
			for _, key := range []string{"start_line", "line"} {
				if json.Unmarshal(edit[key], &line) == nil && line > 0 {
					break
				}
			}
			if line < 1 {
				old, _ := fullToolString(edit, "oldText")
				if hints := s.textHints(old); len(hints) > 0 {
					line = hints[0]
				}
			}
			if line > 0 {
				r.Candidates = append(r.Candidates, s.excerpt(original, max(1, line-2), line+3)...)
			}
		}
		return finish()
	}
	var changes []editReplacement
	for i, edit := range edits {
		change, issue := s.locate(edit, expected != "")
		if issue != nil {
			r.Status, r.Message = issue.status, fmt.Sprintf("edits[%d]: %s", i, issue.message)
			for _, line := range issue.lines {
				if line > 0 {
					r.Candidates = append(r.Candidates, s.excerpt(original, max(1, line-2), line+3)...)
				}
			}
			return finish()
		}
		change.index = i
		changes = append(changes, s.originalRange(original, change))
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].start != changes[j].start {
			return changes[i].start < changes[j].start
		}
		return changes[i].end < changes[j].end
	})
	for i := 1; i < len(changes); i++ {
		left, right := changes[i-1], changes[i]
		if left.end > right.start || left.start == right.start && left.end == right.end {
			r.Status, r.Message = "overlapping_edits", fmt.Sprintf("edits[%d] and edits[%d] overlap or insert at the same position.", left.index, right.index)
			return finish()
		}
	}
	actual := changes[:0]
	for _, c := range changes {
		if original[c.start:c.end] != c.text {
			actual = append(actual, c)
		}
	}
	updated := bom + applyEditReplacements(original, actual)
	if updated == data {
		r.Status, r.Message = "no_op", "No changes made. The resulting bytes are identical."
		return finish()
	}
	if err := commitEdit(ctx, path, target, st, data, updated); err != nil {
		if errors.Is(err, errEditRace) {
			r.Status, r.Message = "concurrent_modification", err.Error()
			r.Revision = ""
			if now, _, readErr := readEditFile(target); readErr == nil {
				r.Revision = fileRevision(now)
			}
			return finish()
		}
		if ctx.Err() != nil {
			return chat.ToolOutput{}, ctx.Err()
		}
		return r.failIO("write_failed", err)
	}
	r.Status, r.Previous, r.Revision = "success", r.Revision, fileRevision(updated)
	r.Applied = len(actual)
	details := editDiff(r.Path, data, updated, editDiffAnchors(original, actual)...)
	r.FirstChangedLine = details.FirstChangedLine
	if len(details.Patch) <= 8<<10 {
		r.Diff = details.Patch
	}
	r.DiffOmitted = r.Diff == ""
	r.Added, r.Removed = details.Added, details.Removed
	newSnapshot := snapshotEdit(strings.TrimPrefix(updated, bom))
	shift := 0
	for i, c := range actual {
		if i >= 4 {
			r.RegionsOmitted = true
			break
		}
		start := newSnapshot.lineAt(sort.SearchInts(newSnapshot.offsets, c.start+shift))
		end := newSnapshot.lineAt(sort.SearchInts(newSnapshot.offsets, c.start+shift+max(0, len(c.text)-1)))
		r.Updated = append(r.Updated, newSnapshot.excerpt(strings.TrimPrefix(updated, bom), max(1, start-1), end+1)...)
		shift += len(c.text) - (c.end - c.start)
	}
	out, err := finish()
	out.Preview = details.Diff
	out.Delta = &chat.FileDelta{Before: data, After: updated, LinesAdded: r.Added, LinesRemoved: r.Removed}
	// Retain Pi's compact display detail separately from the model's unified diff.
	r.Diff, r.Patch = details.Diff, details.Patch
	out.Details, _ = json.Marshal(r)
	return out, err
}

// Anchor alignment between disjoint edits at unchanged, complete line
// boundaries. A small edit on either side of a long file then stays cheap.
func editDiffAnchors(original string, changes []editReplacement) []diffAnchor {
	var anchors []diffAnchor
	lastOffset, oldLine, lineShift := 0, 0, 0
	for i, change := range changes {
		lineShift += strings.Count(change.text, "\n") - strings.Count(original[change.start:change.end], "\n")
		if i+1 == len(changes) {
			break
		}
		gap := original[change.end:changes[i+1].start]
		if newline := strings.LastIndexByte(gap, '\n'); newline >= 0 {
			offset := change.end + newline + 1
			oldLine += strings.Count(original[lastOffset:offset], "\n")
			anchors = append(anchors, diffAnchor{oldLine, oldLine + lineShift})
			lastOffset = offset
		}
	}
	return anchors
}

var errEditRace = errors.New("File changed before commit. Read its current lines and regenerate the edit.")

func readEditFile(path string) (string, os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", nil, err
	}
	if !st.Mode().IsRegular() {
		return "", nil, errors.New("edit requires a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return "", nil, err
	}
	if !os.SameFile(st, opened) {
		return "", nil, errEditRace
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return "", nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return "", nil, err
	}
	if after.Size() != opened.Size() || !after.ModTime().Equal(opened.ModTime()) {
		return "", nil, errEditRace
	}
	return string(data), opened, nil
}

func commitEdit(ctx context.Context, path, target string, before os.FileInfo, original, updated string) error {
	// Open without truncation so atomic replacement cannot bypass a read-only file.
	writable, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	st, statErr := writable.Stat()
	linked, linkErr := editHasHardLinks(writable, st)
	closeErr := writable.Close()
	if statErr != nil {
		return statErr
	}
	if closeErr != nil {
		return closeErr
	}
	if linkErr != nil {
		return linkErr
	}
	if linked {
		return errors.New("atomic edit does not support multiply linked files")
	}
	if !os.SameFile(before, st) {
		return errEditRace
	}
	dir := filepath.Dir(target)
	file, err := os.CreateTemp(dir, ".hoshi-edit-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.WriteString(updated); err != nil {
		return err
	}
	if err := file.Chmod(before.Mode().Perm()); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	current, st, err := readEditFile(target)
	resolved, resolveErr := filepath.EvalSymlinks(path)
	if err != nil || resolveErr != nil || resolved != target || !os.SameFile(before, st) || st.Mode() != before.Mode() || current != original {
		return errEditRace
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

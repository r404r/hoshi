package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/subprocess"
)

const (
	shellMaxBytes       = 50 * 1024
	shellMaxLines       = 2000
	shellMaxTimeout     = 2147483.647
	shellDefaultTimeout = 5 * time.Minute
	shellMaxSpoolBytes  = 10 << 20
	shellMaxSpoolFiles  = 32
)

type editReplacement struct {
	start, end int
	text       string
	index      int
}

// fullTools are opt-in: callers must only advertise and dispatch these in full mode.
var fullTools = []chat.ToolDefinition{
	{Name: "write", Sequential: true, Description: "Create or overwrite a UTF-8 file, creating parent directories. Paths may be relative, absolute, or start with ~/.", Parameters: map[string]any{
		"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "required": []string{"path", "content"},
	}},
	{Name: "edit", Sequential: true, Description: "Edit a UTF-8 file atomically. Prefer numbered line edits with the latest revision from read or edit. Batch disjoint edits against that snapshot. Legacy oldText/newText must match uniquely.", Parameters: revisionEditSchema()},
	{Name: "shell", Sequential: true, Description: "Execute a shell command in the current directory. Returns stdout/stderr and reports the exit status on failure. Output is limited to the last 2000 lines or 50 KiB. Full truncated output (up to 10 MiB) is saved to a temporary file. Optional timeout in seconds; defaults to 300 seconds.", Parameters: map[string]any{
		"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}, "timeout": map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": shellMaxTimeout}}, "required": []string{"command"},
	}},
}

func fullToolHandler(ctx context.Context, call chat.ToolCall) (chat.ToolOutput, error) {
	return fullToolHandlerWithApproval(ctx, call, nil)
}

func fullToolHandlerWithApproval(ctx context.Context, call chat.ToolCall, approve func(context.Context, chat.ToolCall) error) (chat.ToolOutput, error) {
	return fullToolHandlerWithProgress(ctx, call, approve, nil)
}

func fullToolHandlerWithProgress(ctx context.Context, call chat.ToolCall, approve func(context.Context, chat.ToolCall) error, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
	return fullToolHandlerWithLimits(ctx, call, approve, update, shellMaxBytes, shellMaxLines)
}

func fullToolHandlerWithLimits(ctx context.Context, call chat.ToolCall, approve func(context.Context, chat.ToolCall) error, update func(chat.ToolOutput), outputBytes, outputLines int) (chat.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	if call.Name == "edit" {
		obj, err := fullToolObject(call.Arguments)
		if err != nil {
			return editResult{Status: "invalid_arguments", Message: err.Error()}.output()
		}
		path, err := fullToolPathContext(ctx, obj)
		if err != nil {
			return editResult{Status: "invalid_arguments", Message: err.Error()}.output()
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return editResult{Path: path}.failIO("read_failed", err)
		}
		// Authorize and edit the same resolved destination.
		ctx = context.WithValue(ctx, editTargetKey{}, target)
		approvedCall := call
		obj["path"], _ = json.Marshal(target)
		raw, _ := json.Marshal(obj)
		approvedCall.Arguments = string(raw)
		if approve != nil {
			if err := approve(ctx, approvedCall); err != nil {
				return editResult{Path: path, Status: "permission_denied", Message: err.Error()}.output()
			}
		}
		return runEditTool(ctx, call.Arguments)
	}
	if call.Name == "write" {
		obj, err := fullToolObject(call.Arguments)
		if err != nil {
			return chat.ToolOutput{}, err
		}
		path, err := fullToolPathContext(ctx, obj)
		if err != nil {
			return chat.ToolOutput{}, err
		}
		target, err := resolveAuthorizationPath(path)
		if err != nil {
			return chat.ToolOutput{}, err
		}
		ctx = context.WithValue(ctx, editTargetKey{}, target)
		if approve != nil {
			if err := approve(ctx, call); err != nil {
				return chat.ToolOutput{}, err
			}
		}
		if err := ctx.Err(); err != nil {
			return chat.ToolOutput{}, err
		}
		return runWriteTool(ctx, call.Arguments)
	}
	if approve != nil {
		if err := approve(ctx, call); err != nil {
			return chat.ToolOutput{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	switch call.Name {
	case "write":
		return runWriteTool(ctx, call.Arguments)
	case "shell":
		text, err := runShellToolWithOutputLimits(ctx, call.Arguments, func(text string) {
			if update != nil {
				update(chat.ToolOutput{Text: text})
			}
		}, outputBytes, outputLines)
		return chat.ToolOutput{Text: text}, err
	default:
		return chat.ToolOutput{}, fmt.Errorf("unsupported full tool: %s", call.Name)
	}
}

// Decode required values explicitly: a missing/null string is different from "".
func fullToolObject(raw string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := decodeToolArgs(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	return obj, nil
}

func fullToolString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	var value string
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &value) != nil {
		return "", fmt.Errorf("%s must be a string", key)
	}
	if !utf8.ValidString(value) {
		return "", fmt.Errorf("%s must be UTF-8", key)
	}
	return value, nil
}

func fullToolPath(obj map[string]json.RawMessage) (string, error) {
	return fullToolPathContext(context.Background(), obj)
}

func fullToolPathContext(ctx context.Context, obj map[string]json.RawMessage) (string, error) {
	path, err := fullToolString(obj, "path")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return "", errors.New("path must be non-empty and contain no NUL bytes")
	}
	return resolveToolAbs(ctx, path)
}

// Serialize mutations, including calls through different symlink aliases. Keep
// the lock until synchronous filesystem operations have finished after an abort.
var fullMutationMu sync.Mutex

func runWriteTool(ctx context.Context, raw string) (chat.ToolOutput, error) {
	obj, err := fullToolObject(raw)
	if err != nil {
		return chat.ToolOutput{}, err
	}
	path, err := fullToolPathContext(ctx, obj)
	if err != nil {
		return chat.ToolOutput{}, err
	}
	content, err := fullToolString(obj, "content")
	if err != nil {
		return chat.ToolOutput{}, err
	}
	if strings.ContainsRune(content, 0) {
		return chat.ToolOutput{}, errors.New("content must not contain NUL bytes")
	}
	fullMutationMu.Lock()
	defer fullMutationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	target, err := resolveAuthorizationPath(path)
	if err != nil {
		return chat.ToolOutput{}, err
	}
	if approved, ok := ctx.Value(editTargetKey{}).(string); ok && approved != target {
		return chat.ToolOutput{}, errEditRace
	}
	var before []byte
	var beforeInfo os.FileInfo
	existed, oversized := false, false
	mode := os.FileMode(0644)
	if st, err := os.Stat(target); err == nil {
		if !st.Mode().IsRegular() {
			return chat.ToolOutput{}, errors.New("write requires a regular file")
		}
		beforeInfo = st
		existed = true
		mode = st.Mode().Perm()
		oversized = st.Size() > 2<<20
		if !oversized {
			before, err = os.ReadFile(target)
			if err != nil {
				return chat.ToolOutput{}, err
			}
			oversized = len(before) > 2<<20
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return chat.ToolOutput{}, err
	}
	displayPath, _ := fullToolString(obj, "path")
	rev := fileRevision(content)
	if existed && !oversized && string(before) == content {
		return chat.ToolOutput{Text: fmt.Sprintf("No content changes in %s (revision: %s)", displayPath, rev)}, nil
	}
	if existed {
		// Verify write permission so atomic rename cannot bypass a read-only file.
		writable, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return chat.ToolOutput{}, err
		}
		_ = writable.Close()
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return chat.ToolOutput{}, err
	}
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	tmp, err := os.CreateTemp(dir, ".hoshi-write-*")
	if err != nil {
		return chat.ToolOutput{}, err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		_ = tmp.Close()
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		return chat.ToolOutput{}, err
	}
	if err := tmp.Chmod(mode); err != nil {
		return chat.ToolOutput{}, err
	}
	if err := tmp.Sync(); err != nil {
		return chat.ToolOutput{}, err
	}
	if err := tmp.Close(); err != nil {
		return chat.ToolOutput{}, err
	}
	if err := ctx.Err(); err != nil {
		return chat.ToolOutput{}, err
	}
	if rechecked, err := resolveAuthorizationPath(path); err != nil || rechecked != target {
		return chat.ToolOutput{}, errEditRace
	}
	if !writeTargetUnchanged(target, existed, beforeInfo, before, oversized) {
		return chat.ToolOutput{}, errEditRace
	}
	if err := os.Rename(tmpName, target); err != nil {
		return chat.ToolOutput{}, err
	}
	committed = true
	preview := "(diff omitted: previous file exceeds 2 MiB)"
	if !oversized {
		preview = fileChangeDiff(string(before), content, existed)
	}
	return chat.ToolOutput{Text: fmt.Sprintf("Successfully wrote to %s (revision: %s)", displayPath, rev), Preview: preview, Delta: &chat.FileDelta{Before: string(before), After: content, Created: !existed, Omitted: oversized}}, nil
}

func writeTargetUnchanged(target string, existed bool, beforeInfo os.FileInfo, before []byte, oversized bool) bool {
	current, err := os.Stat(target)
	if !existed {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil || beforeInfo == nil || !os.SameFile(beforeInfo, current) || beforeInfo.Mode() != current.Mode() {
		return false
	}
	if oversized {
		return beforeInfo.Size() == current.Size() && beforeInfo.ModTime().Equal(current.ModTime())
	}
	data, err := os.ReadFile(target)
	return err == nil && string(data) == string(before)
}

func applyEditReplacements(content string, replacements []editReplacement) string {
	var out strings.Builder
	position := 0
	for _, r := range replacements {
		if r.start < position {
			return content
		}
		out.WriteString(content[position:r.start])
		out.WriteString(r.text)
		position = r.end
	}
	out.WriteString(content[position:])
	return out.String()
}

func parsePiEditArguments(obj map[string]json.RawMessage) ([]map[string]json.RawMessage, error) {
	var edits []map[string]json.RawMessage
	raw := obj["edits"]
	if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &edits); err == nil && len(edits) > 0 {
			return edits, nil
		}
		var single map[string]json.RawMessage
		if err := json.Unmarshal(raw, &single); err == nil && single != nil {
			edits = []map[string]json.RawMessage{single}
		} else {
			var encoded string
			if json.Unmarshal(raw, &encoded) != nil || json.Unmarshal([]byte(encoded), &edits) != nil {
				if json.Unmarshal([]byte(encoded), &single) != nil || single == nil {
					return nil, errors.New("invalid edits argument")
				}
				edits = []map[string]json.RawMessage{single}
			}
		}
	}
	if legacyOld, ok := obj["oldText"]; ok {
		if _, hasNew := obj["newText"]; hasNew {
			edits = append(edits, map[string]json.RawMessage{"oldText": legacyOld, "newText": obj["newText"]})
		}
	}
	if len(edits) == 0 {
		return nil, errors.New("no edits supplied")
	}
	return edits, nil
}

var (
	shellSpoolMu    sync.Mutex
	shellSpoolFiles []string
)

func recordShellSpoolFile(path string) {
	shellSpoolMu.Lock()
	defer shellSpoolMu.Unlock()
	shellSpoolFiles = append(shellSpoolFiles, path)
	for len(shellSpoolFiles) > shellMaxSpoolFiles {
		_ = os.Remove(shellSpoolFiles[0])
		shellSpoolFiles = shellSpoolFiles[1:]
	}
}

// shellCapture retains bounded memory while spooling output to disk up to shellMaxSpoolBytes.
// exec serializes writes because stdout and stderr share this writer.
type shellCapture struct {
	mu             sync.Mutex
	file           *os.File
	tail           []byte
	truncated      bool
	spooled        int64
	spoolTruncated bool
	maxBytes       int
	maxLines       int
}

func (c *shellCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file != nil && !c.spoolTruncated {
		remaining := int64(shellMaxSpoolBytes) - c.spooled
		if remaining <= 0 {
			c.spoolTruncated = true
		} else {
			chunk := p
			if int64(len(chunk)) > remaining {
				chunk = chunk[:remaining]
				c.spoolTruncated = true
			}
			if _, err := c.file.Write(chunk); err != nil {
				return 0, err
			}
			c.spooled += int64(len(chunk))
		}
	}
	maxBytes := c.maxBytes
	if maxBytes <= 0 {
		maxBytes = shellMaxBytes
	}
	c.tail = append(c.tail, p...)
	// Compact in place only when the buffer exceeds 2x maxBytes to avoid
	// repeated allocations and line rescans on every small write.
	if len(c.tail) > 2*maxBytes {
		keep := maxBytes
		copy(c.tail, c.tail[len(c.tail)-keep:])
		c.tail = c.tail[:keep]
		c.truncated = true
	}
	return len(p), nil
}

func trimShellTail(data []byte, maxBytes, maxLines int) ([]byte, bool) {
	if maxBytes <= 0 {
		maxBytes = shellMaxBytes
	}
	if maxLines <= 0 {
		maxLines = shellMaxLines
	}
	truncated := false
	if len(data) > maxBytes {
		data = data[len(data)-maxBytes:]
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data = data[1:]
		}
		truncated = true
	}
	// A final newline terminates a line, it does not create another output line.
	end := len(data)
	if end > 0 && data[end-1] == '\n' {
		end--
	}
	lines := 1
	for i := end - 1; i >= 0; i-- {
		if data[i] == '\n' {
			lines++
			if lines > maxLines {
				data = data[i+1:]
				truncated = true
				break
			}
		}
	}
	return data, truncated
}

func (c *shellCapture) snapshotWithLimit(maxBytes, maxLines int) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	trimmed, cut := trimShellTail(c.tail, maxBytes, maxLines)
	if cut {
		c.truncated = true
	}
	return strings.ToValidUTF8(string(trimmed), "\uFFFD"), c.truncated
}

func (c *shellCapture) snapshot() string {
	text, _ := c.snapshotWithLimit(c.maxBytes, c.maxLines)
	return text
}

func countCapturedLines(text string) int {
	if text == "" {
		return 0
	}
	count := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		count++
	}
	return count
}

func runShellToolWithUpdates(ctx context.Context, raw string, update func(string)) (string, error) {
	return runShellToolWithOutputLimits(ctx, raw, update, shellMaxBytes, shellMaxLines)
}

func runShellToolWithOutputLimits(ctx context.Context, raw string, update func(string), outputBytes, outputLines int) (string, error) {
	obj, err := fullToolObject(raw)
	if err != nil {
		return "", err
	}
	command, err := fullToolString(obj, "command")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(command) == "" || strings.ContainsRune(command, 0) {
		return "", errors.New("command must be non-empty and contain no NUL bytes")
	}
	timeout := shellDefaultTimeout
	if rawTimeout, ok := obj["timeout"]; ok {
		var seconds float64
		if bytes.Equal(bytes.TrimSpace(rawTimeout), []byte("null")) || json.Unmarshal(rawTimeout, &seconds) != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > shellMaxTimeout {
			return "", errors.New("timeout must be a positive number of seconds, at most 2147483.647")
		}
		timeout = max(time.Nanosecond, time.Duration(seconds*float64(time.Second)))
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	shell, argv := "bash", []string{"-c", command}
	if runtime.GOOS == "windows" {
		shell, argv = "cmd", []string{"/C", command}
	}
	cmd := exec.CommandContext(ctx, shell, argv...)
	if dir, err := toolWorkDir(ctx); err == nil && dir != "" {
		cmd.Dir = dir
	}
	subprocess.Isolate(cmd)
	configureShellCommand(cmd)
	cmd.WaitDelay = time.Second
	file, err := os.CreateTemp("", "hoshi-shell-*.log")
	if err != nil {
		return "", err
	}
	capture := &shellCapture{file: file, maxBytes: outputBytes, maxLines: outputLines}
	keepFile := false
	defer func() {
		file.Close()
		if !keepFile {
			os.Remove(file.Name())
		} else {
			recordShellSpoolFile(file.Name())
		}
	}()
	stdout := &shellCapture{maxBytes: outputBytes, maxLines: outputLines}
	stderr := &shellCapture{maxBytes: outputBytes, maxLines: outputLines}
	cmd.Stdout = io.MultiWriter(capture, stdout)
	cmd.Stderr = io.MultiWriter(capture, stderr)
	stopUpdates := make(chan struct{})
	updatesDone := make(chan struct{})
	if update != nil {
		go func() {
			defer close(updatesDone)
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopUpdates:
					return
				case <-ticker.C:
					if snapshot := capture.snapshot(); snapshot != "" {
						update(snapshot)
					}
				}
			}
		}()
	}
	runErr := cmd.Run()
	if update != nil {
		close(stopUpdates)
		<-updatesDone
	}
	closeErr := file.Close()
	text, truncated := capture.snapshotWithLimit(outputBytes, outputLines)
	if runErr != nil {
		outFull, outCut := stdout.snapshotWithLimit(outputBytes, outputLines)
		errFull, errCut := stderr.snapshotWithLimit(outputBytes, outputLines)
		outBudget, errBudget := outputBytes, outputBytes
		if len(outFull)+len(errFull) > outputBytes {
			// Give stderr priority up to half the budget, then allocate any leftover to stdout.
			errBudget = min(len(errFull), max(1, outputBytes/2))
			outBudget = max(1, outputBytes-errBudget)
			if len(outFull) < outBudget {
				errBudget = max(errBudget, outputBytes-len(outFull))
			}
			outFull, outCut = stdout.snapshotWithLimit(outBudget, outputLines)
			errFull, errCut = stderr.snapshotWithLimit(errBudget, outputLines)
		}
		outLines, errLines := countCapturedLines(outFull), countCapturedLines(errFull)
		if outLines+errLines > max(1, outputLines-8) {
			lineBudget := max(1, outputLines-8)
			stderrLines := min(errLines, max(1, lineBudget/2))
			stdoutLines := max(1, lineBudget-stderrLines)
			if outLines < stdoutLines {
				stderrLines = max(stderrLines, lineBudget-outLines)
			}
			outFull, outCut = stdout.snapshotWithLimit(outBudget, stdoutLines)
			errFull, errCut = stderr.snapshotWithLimit(errBudget, stderrLines)
		}
		formatStream := func(result string, cut bool) string {
			if result == "" {
				return "(no output)"
			}
			if cut {
				return "[tail]\n" + result
			}
			return result
		}
		if outCut || errCut {
			truncated = true
		}
		text = "stdout:\n" + formatStream(outFull, outCut) + "\nstderr:\n" + formatStream(errFull, errCut)
	} else if text == "" {
		text = "(no output)"
	}
	if truncated {
		keepFile = true
		if capture.spoolTruncated {
			text += "\n[output truncated; Full output (capped at 10 MiB): " + file.Name() + "]"
		} else {
			text += "\n[output truncated; Full output: " + file.Name() + "]"
		}
	}
	if closeErr != nil {
		return text, fmt.Errorf("saving shell output: %w", closeErr)
	}
	if err := ctx.Err(); err != nil {
		return text, fmt.Errorf("command canceled or timed out: %w", err)
	}
	if runErr != nil {
		return text, fmt.Errorf("command failed: %w", runErr)
	}
	return text, nil
}

// Keep the writer contract explicit for exec's shared stdout/stderr copy loop.
var _ io.Writer = (*shellCapture)(nil)

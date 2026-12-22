// Package specguard checks edits to Spec Kit documents before they land. It
// backs a Claude Code PreToolUse hook: it asks the human before a rule or
// witness changes, or before work is marked done without recorded evidence.
// It uses no network and no model.
package specguard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxFileBytes bounds the documents the guard compares.
const maxFileBytes = 1 << 20

// Result holds what the guard found in one edit.
type Result struct {
	Ask  []string // needs the human's decision
	Warn []string // worth showing, not worth stopping for
}

type hookInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		FilePath   string  `json:"file_path"`
		Content    *string `json:"content"`
		OldString  *string `json:"old_string"`
		NewString  *string `json:"new_string"`
		ReplaceAll bool    `json:"replace_all"`
	} `json:"tool_input"`
}

// Evaluate inspects one PreToolUse payload. An error means the payload itself
// wasn't understood; callers must treat that as a failure, not as approval.
func Evaluate(payload []byte) (Result, error) {
	var in hookInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return Result{}, fmt.Errorf("parse hook input: %w", err)
	}
	ti := in.ToolInput
	switch {
	case in.ToolName != "Write" && in.ToolName != "Edit":
		return Result{}, fmt.Errorf("unexpected tool %q", in.ToolName)
	case ti.FilePath == "":
		return Result{}, fmt.Errorf("%s input has no file_path", in.ToolName)
	case in.ToolName == "Write" && ti.Content == nil:
		return Result{}, errors.New("Write input has no content")
	case in.ToolName == "Edit" && (ti.OldString == nil || ti.NewString == nil):
		return Result{}, errors.New("Edit input has no old_string or new_string")
	}

	kind := classify(ti.FilePath)
	if kind == kindOther {
		return Result{}, nil
	}

	before, err := readDocument(ti.FilePath)
	if err != nil {
		return cannotEvaluate(ti.FilePath, err), nil
	}
	var after string
	if in.ToolName == "Write" {
		after = normalizeNewlines(*ti.Content)
	} else {
		after, err = applyEdit(before, normalizeNewlines(*ti.OldString), normalizeNewlines(*ti.NewString), ti.ReplaceAll)
		if err != nil {
			return cannotEvaluate(ti.FilePath, err), nil
		}
	}

	res, err := compare(kind, before, after)
	if err != nil {
		return cannotEvaluate(ti.FilePath, err), nil
	}
	if kind != kindConstitution {
		res.Warn = append(res.Warn, checkCitations(ti.FilePath, before, after, diskDocs(ti.FilePath))...)
	}
	return res, nil
}

// diskDocs reads a feature document's siblings and constitution from disk.
// A missing or unreadable document reports ok=false; it never asks.
func diskDocs(path string) docSource {
	dir, constitution := featureDocs(path)
	return func(role string) (string, bool) {
		target := constitution
		if role != "constitution" {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return "", false
			}
			target = ""
			for _, e := range entries {
				if strings.EqualFold(e.Name(), role) {
					target = filepath.Join(dir, e.Name())
					break
				}
			}
			if target == "" {
				return "", false
			}
		}
		if _, err := os.Stat(target); err != nil {
			return "", false
		}
		text, err := readDocument(target)
		if err != nil {
			return "", false
		}
		return text, true
	}
}

func cannotEvaluate(path string, err error) Result {
	return Result{Ask: []string{fmt.Sprintf("can't evaluate this change to %s: %v", filepath.Base(path), err)}}
}

func normalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// readDocument returns the file's text, or "" if it doesn't exist yet.
func readDocument(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	if info.Size() > maxFileBytes {
		return "", fmt.Errorf("file is larger than %d bytes", maxFileBytes)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- the path is the file being edited
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", errors.New("file is not valid UTF-8")
	}
	return normalizeNewlines(string(b)), nil
}

func applyEdit(text, oldStr, newStr string, all bool) (string, error) {
	if oldStr == "" {
		if text == "" {
			return newStr, nil
		}
		return "", errors.New("old_string is empty")
	}
	// The Edit tool may match more loosely than this, for example on quotes,
	// so a miss here doesn't prove the edit will fail.
	if !strings.Contains(text, oldStr) {
		return "", errors.New("old_string wasn't found in the file")
	}
	n := 1
	if all {
		n = -1
	}
	return strings.Replace(text, oldStr, newStr, n), nil
}

// HookOutput renders the result as PreToolUse JSON. It returns nothing when
// there are no findings: printing "allow" would skip the normal permission
// prompt.
func (r Result) HookOutput() ([]byte, error) {
	if len(r.Ask) == 0 && len(r.Warn) == 0 {
		return nil, nil
	}
	type specific struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision,omitempty"`
		PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
		AdditionalContext        string `json:"additionalContext,omitempty"`
	}
	out := struct {
		SystemMessage      string   `json:"systemMessage,omitempty"`
		HookSpecificOutput specific `json:"hookSpecificOutput"`
	}{HookSpecificOutput: specific{HookEventName: "PreToolUse"}}

	if len(r.Warn) > 0 {
		msg := "spec-guard: " + strings.Join(r.Warn, "\n")
		out.SystemMessage = msg
		out.HookSpecificOutput.AdditionalContext = msg
	}
	if len(r.Ask) > 0 {
		out.HookSpecificOutput.PermissionDecision = "ask"
		out.HookSpecificOutput.PermissionDecisionReason = "spec-guard: " + strings.Join(r.Ask, "\n")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type definition struct {
	Name       string               `json:"name"`
	Extends    string               `json:"extends"`
	Highlights map[string]highlight `json:"highlights"`
	Overrides  map[string]highlight `json:"overrides"`
}

const maxThemeSize = 256 << 10

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func readThemeJSON(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxThemeSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxThemeSize {
		return errors.New("theme exceeds 256 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func readDefinition(path, name string) (definition, error) {
	var d definition
	if err := readThemeJSON(path, &d); err != nil {
		return d, err
	}
	if d.Name != name {
		return d, errors.New("name must match filename")
	}
	if d.Extends == "" {
		d.Extends = "default"
	}
	return d, nil
}

// LoadDir publishes a complete catalog only after resolving all dependencies.
// A malformed file cannot prevent unrelated themes from loading.
func LoadDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return publish(dir, entries, false)
}

func publish(dir string, entries []os.DirEntry, reload bool) error {
	defs := map[string]definition{}
	failed := map[string]bool{}
	next := maps.Clone(builtins)
	var problems []error
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		if _, reserved := builtins[name]; reserved || !validName.MatchString(name) {
			problems = append(problems, fmt.Errorf("invalid or reserved theme filename %q", entry.Name()))
			continue
		}
		d, err := readDefinition(filepath.Join(dir, entry.Name()), name)
		if err != nil {
			failed[name] = true
			problems = append(problems, fmt.Errorf("%s: %w", name, err))
			continue
		}
		defs[name] = d
	}
	visiting := map[string]bool{}
	var build func(string) (Theme, error)
	build = func(name string) (Theme, error) {
		if t, ok := next[name]; ok {
			return t, nil
		}
		d, ok := defs[name]
		if !ok || visiting[name] {
			return Theme{}, fmt.Errorf("missing or cyclic parent %q", name)
		}
		visiting[name] = true
		parent, err := build(d.Extends)
		delete(visiting, name)
		if err != nil {
			return Theme{}, err
		}
		t, err := d.apply(parent)
		if err == nil {
			next[name] = t
		}
		return t, err
	}
	for name := range defs {
		if _, err := build(name); err != nil {
			failed[name] = true
			problems = append(problems, fmt.Errorf("%s: %w", name, err))
		}
	}
	mu.Lock()
	if reload {
		// Keep the last valid palette while a file or one of its parents is broken.
		for name := range failed {
			if old, ok := catalog[name]; ok {
				next[name] = old
			}
		}
		// Imported palettes are independent of the JSON directory.
		if Source(current.Name) != "nvim" {
			if t, ok := next[current.Name]; ok {
				current = t
			} else {
				current = Default()
			}
		}
	}
	catalog = next
	mu.Unlock()
	return errors.Join(problems...)
}

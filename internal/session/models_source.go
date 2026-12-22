package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	ModelsSourcePi    = "pi"
	ModelsSourceHoshi = "hoshi"
)

const starterModelsConfig = `{
  "$schema": "https://pi.dev/schemas/models.schema.json",
  "providers": {},
  "hoshi": {}
}
`

// ModelsConfigSource returns the selected model registry source. An explicit
// Hoshi setting wins; without one, an existing Hoshi registry is preferred,
// then Pi's registry is used for Pi compatibility.
func ModelsConfigSource() string {
	if source := configuredModelsSource(); source != "" {
		return source
	}
	hoshiPath := filepath.Join(HoshiConfigDir(), "models.json")
	if info, err := os.Lstat(hoshiPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, targetErr := filepath.EvalSymlinks(hoshiPath); targetErr == nil {
			if piTarget, piErr := filepath.EvalSymlinks(filepath.Join(AgentDir(), "models.json")); piErr == nil && target == piTarget {
				return ModelsSourcePi
			}
		}
	}
	if regularOrSymlink(hoshiPath) {
		return ModelsSourceHoshi
	}
	if regularOrSymlink(filepath.Join(AgentDir(), "models.json")) {
		return ModelsSourcePi
	}
	return ModelsSourceHoshi
}

// ModelsConfigPath returns the active Pi-compatible model registry path.
func ModelsConfigPath() string {
	if ModelsConfigSource() == ModelsSourcePi {
		return filepath.Join(AgentDir(), "models.json")
	}
	return filepath.Join(HoshiConfigDir(), "models.json")
}

// SetModelsConfigSource persists the choice and creates the selected registry
// when it does not exist. Switching to Hoshi from a symlink makes an independent
// copy, so editing Hoshi's registry cannot modify Pi's file.
func SetModelsConfigSource(source string) error {
	source = strings.ToLower(strings.TrimSpace(source))
	if source != ModelsSourcePi && source != ModelsSourceHoshi {
		return errors.New("model configuration source must be pi or hoshi")
	}

	var target string
	switch source {
	case ModelsSourcePi:
		target = filepath.Join(AgentDir(), "models.json")
		if err := ensureModelsFile(target, nil); err != nil {
			return err
		}
	case ModelsSourceHoshi:
		target = filepath.Join(HoshiConfigDir(), "models.json")
		info, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) || err == nil && info.Mode()&os.ModeSymlink != 0 {
			seed, readErr := os.ReadFile(filepath.Join(AgentDir(), "models.json"))
			if readErr != nil {
				seed = []byte(starterModelsConfig)
			}
			if err := atomicWriteConfig(target, seed); err != nil {
				return err
			}
		} else if err != nil || !info.Mode().IsRegular() {
			return errors.New("Hoshi model configuration is not a regular file")
		}
	}
	return writeConfiguredModelsSource(source)
}

func configuredModelsSource() string {
	path := filepath.Join(HoshiConfigDir(), "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var root struct {
		Hoshi struct {
			ConfigSource string `json:"configSource"`
		} `json:"hoshi"`
	}
	if json.Unmarshal(data, &root) != nil {
		return ""
	}
	source := strings.ToLower(strings.TrimSpace(root.Hoshi.ConfigSource))
	if source == ModelsSourcePi || source == ModelsSourceHoshi {
		return source
	}
	return ""
}

func writeConfiguredModelsSource(source string) error {
	dir := HoshiConfigDir()
	if dir == "" {
		return errors.New("cannot determine Hoshi configuration directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("cannot create Hoshi configuration directory")
	}
	path := filepath.Join(dir, "settings.json")
	root := make(map[string]json.RawMessage)
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &root) != nil || root == nil {
			return errors.New("cannot update Hoshi settings.json")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot read Hoshi settings.json")
	}
	var hoshi map[string]json.RawMessage
	if raw := root["hoshi"]; len(raw) != 0 {
		if json.Unmarshal(raw, &hoshi) != nil || hoshi == nil {
			return errors.New("cannot update Hoshi settings.json")
		}
	} else {
		hoshi = make(map[string]json.RawMessage)
	}
	value, _ := json.Marshal(source)
	hoshi["configSource"] = value
	merged, err := json.Marshal(hoshi)
	if err != nil {
		return errors.New("cannot update Hoshi settings.json")
	}
	root["hoshi"] = merged
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return errors.New("cannot update Hoshi settings.json")
	}
	data = append(data, '\n')
	return atomicWriteConfig(path, data)
}

func ensureModelsFile(path string, seed []byte) error {
	if path == "" {
		return errors.New("cannot determine model configuration path")
	}
	if info, err := os.Stat(path); err == nil {
		if info.Mode().IsRegular() {
			return nil
		}
		return errors.New("model configuration is not a regular file")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot inspect model configuration")
	}
	if len(seed) == 0 {
		seed = []byte(starterModelsConfig)
	}
	return atomicWriteConfig(path, seed)
}

func atomicWriteConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func regularOrSymlink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0
}

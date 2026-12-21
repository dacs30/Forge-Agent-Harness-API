package sdk

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

// Limits applied by PackSkill. They bound what a single tool call can carry; the
// server enforces its own archive limit (HAAS_MAX_SKILL_MB) independently.
const (
	MaxSkillFiles      = 256
	MaxSkillBytes      = 5 << 20 // total size of all file contents
	maxSkillPathLength = 255
)

const skillManifest = "SKILL.md"

// PackSkill builds the gzip-compressed tar expected by RegisterSkill and
// InstallSkillToEnvironment from a map of relative file paths to text contents.
// A top-level SKILL.md is required. Files starting with "#!" are marked executable.
//
// Contents always come from the map: nothing is read from the local filesystem.
// The server validates the resulting archive again and has the final say.
func PackSkill(files map[string]string) ([]byte, error) {
	if len(files) > MaxSkillFiles {
		return nil, fmt.Errorf("too many skill files: %d (max %d)", len(files), MaxSkillFiles)
	}

	total := 0
	contents := make(map[string]string, len(files))
	names := make([]string, 0, len(files))
	for raw, content := range files {
		name := strings.TrimPrefix(raw, "./")
		if err := validateSkillPath(name); err != nil {
			return nil, fmt.Errorf("invalid skill file path %q: %w", raw, err)
		}
		if _, dup := contents[name]; dup {
			return nil, fmt.Errorf("duplicate skill file path %q", name)
		}
		contents[name] = content
		names = append(names, name)
		total += len(content)
	}
	if _, ok := contents[skillManifest]; !ok {
		return nil, fmt.Errorf("files must include a top-level %q", skillManifest)
	}
	if total > MaxSkillBytes {
		return nil, fmt.Errorf("skill files too large: %d bytes in total (max %d)", total, MaxSkillBytes)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	now := time.Now()
	for _, name := range names {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, ok := contents[dir]; ok {
				return nil, fmt.Errorf("skill path %q is both a file and a directory", dir)
			}
		}
		content := contents[name]
		mode := int64(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(content)), ModTime: now}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, fmt.Errorf("pack %q: %w", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			return nil, fmt.Errorf("pack %q: %w", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("pack skill: %w", err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("pack skill: %w", err)
	}
	return buf.Bytes(), nil
}

func validateSkillPath(name string) error {
	switch {
	case len(name) > maxSkillPathLength:
		return fmt.Errorf("longer than %d bytes", maxSkillPathLength)
	case strings.ContainsFunc(name, func(r rune) bool { return r == '\\' || r < 0x20 || r == 0x7f }):
		return fmt.Errorf("must use '/' separators and no control characters")
	case name == "." || !fs.ValidPath(name): // rejects absolute paths, "..", empty elements
		return fmt.Errorf("must be a relative file path inside the skill, without '..'")
	}
	return nil
}

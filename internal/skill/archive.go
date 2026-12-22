package skill

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"haas/internal/platform/boundedio"
)

const manifestName = "SKILL.md"

// maxDecompressRatio bounds the uncompressed size of a skill archive
// relative to its compressed size, guarding against decompression bombs.
const maxDecompressRatio = 20

// namePattern restricts skill names to a safe set so they can be used
// directly as an install directory name without path-escape risk.
var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// decompressAndValidate reads a gzip-compressed tar, enforces the size limits,
// verifies a top-level SKILL.md and safe entry paths, and returns the
// uncompressed tar bytes ready for extraction.
func (s *Service) decompressAndValidate(r io.Reader) ([]byte, error) {
	gzData, err := boundedio.ReadAll(r, s.maxArchiveBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTooLarge, err)
	}

	gz, err := gzip.NewReader(bytes.NewReader(gzData))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
	}
	defer gz.Close()

	maxUncompressed := s.maxArchiveBytes * maxDecompressRatio
	tarBytes, err := boundedio.ReadAll(gz, maxUncompressed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTooLarge, err)
	}

	if err := validateTar(tarBytes); err != nil {
		return nil, err
	}
	return tarBytes, nil
}

// validateTar walks the tar to confirm a top-level SKILL.md exists and that
// no entry escapes the destination directory.
func validateTar(tarBytes []byte) error {
	tr := tar.NewReader(bytes.NewReader(tarBytes))
	hasManifest := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}

		clean := path.Clean(hdr.Name)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%w: unsafe entry path %q", ErrInvalidArchive, hdr.Name)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("%w: links are not allowed (%q)", ErrInvalidArchive, hdr.Name)
		}
		if clean == manifestName {
			hasManifest = true
		}
	}
	if !hasManifest {
		return ErrMissingManifest
	}
	return nil
}

// parseFrontmatter extracts the name and description from a SKILL.md YAML
// frontmatter block (the leading `---` … `---` section). It handles only simple
// single-line `key: value` pairs, which is all the Agent Skills format requires
// for discovery.
func parseFrontmatter(data []byte) (name, description string) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", ""
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return "", ""
	}
	block := text[4 : 4+end]

	for _, line := range strings.Split(block, "\n") {
		key, val, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			name = val
		case "description":
			description = val
		}
	}
	return name, description
}

func validateName(name string) error {
	if name == "" {
		return ErrNameRequired
	}
	if !namePattern.MatchString(name) {
		return ErrInvalidName
	}
	return nil
}

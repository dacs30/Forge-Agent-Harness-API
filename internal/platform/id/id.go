// Package id creates resource identifiers such as "env_1a2b3c4d5e6f".
package id

import (
	"strings"

	"github.com/google/uuid"
)

// New returns prefix, an underscore and n random hexadecimal digits (at most 32).
func New(prefix string, n int) string {
	return prefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:n]
}

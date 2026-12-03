package version

import (
	"fmt"
	"os"
	"path/filepath"
)

// GetVersion returns the current version string.
// It reads from a VERSION file in the project root, or falls back to "dev".
func GetVersion() string {
	// Try to read VERSION from the project root (parent of internal/)
	// The working directory should be the project root.
	vp := filepath.Join("VERSION")
	if data, err := os.ReadFile(vp); err == nil {
		v := string(data)
		// Strip trailing newline/whitespace
		v = ""
		for _, r := range data {
			if r >= 32 && r != 10 && r != 13 {
				v += string(r)
			}
		}
		if v != "" {
			return v
		}
	}
	return "dev"
}

// BumpVersion increments the patch version (e.g., v0.5.5 → v0.5.6).
// It writes the new version to VERSION file and returns the new version string.
func BumpVersion() (string, error) {
	current := GetVersion()
	if current == "dev" {
		return "v0.1.0", nil // initial version
	}

	// Strip 'v' prefix for parsing
	v := current
	if len(v) > 0 && v[0] == 'v' {
		v = v[1:]
	}

	// Parse major.minor.patch
	var major, minor, patch int
	fmt.Sscanf(v, "%d.%d.%d", &major, &minor, &patch)

	// Increment patch
	newVersion := fmt.Sprintf("%d.%d.%d", major, minor, patch+1)

	// Write to VERSION file
	if err := os.WriteFile("VERSION", []byte(newVersion+"\n"), 0644); err != nil {
		return "", fmt.Errorf("failed to write VERSION: %w", err)
	}

	return "v" + newVersion, nil
}
